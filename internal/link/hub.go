package link

import (
	"crypto/rand"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

// Peer is one live connection as the hub sees it: a queue of frames to send and a way to close it. The
// HTTP layer owns the WebSocket and moves frames between it and the peer.
type Peer struct {
	out    chan Frame
	quit   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	reason string
}

// NewPeer makes a peer with a bounded send queue.
func NewPeer() *Peer {
	return &Peer{out: make(chan Frame, 512), quit: make(chan struct{})}
}

// Out is the queue of frames waiting to be written.
func (p *Peer) Out() <-chan Frame { return p.out }

// Done is closed when the peer has been closed.
func (p *Peer) Done() <-chan struct{} { return p.quit }

// Reason is why the peer was closed ("" while it is open).
func (p *Peer) Reason() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reason
}

// Close ends the peer. Closing twice keeps the first reason.
func (p *Peer) Close(reason string) {
	p.once.Do(func() {
		p.mu.Lock()
		p.reason = reason
		p.mu.Unlock()
		close(p.quit)
	})
}

// Send queues a frame and says whether it was queued. A peer whose queue is full cannot keep up and is
// closed rather than made to wait, so one slow connection never stalls the hub.
func (p *Peer) Send(f Frame) bool {
	select {
	case <-p.quit:
		return false
	default:
	}
	select {
	case p.out <- f:
		return true
	default:
		p.Close("too slow")
		return false
	}
}

// Hooks lets the HTTP layer record sessions without the hub knowing about the database.
type Hooks struct {
	Started func(id, workerID, personID string)
	Ended   func(id, workerID, personID, reason string, toWorker, toController int64)
}

// Error is a refusal with a code a peer can act on.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func refuse(code, message string) *Error { return &Error{Code: code, Message: message} }

type entry struct {
	f  Frame
	at time.Time
}

// ring keeps the frames the other side has not acknowledged, up to ReplayFrames and ReplayAge, so a side
// that reconnects can be sent what it missed.
type ring struct{ e []entry }

func (r *ring) push(f Frame, now time.Time) {
	r.e = append(r.e, entry{f, now})
	r.trim(now)
}

func (r *ring) trim(now time.Time) {
	drop := 0
	for drop < len(r.e) && (len(r.e)-drop > ReplayFrames || now.Sub(r.e[drop].at) > ReplayAge) {
		drop++
	}
	if drop > 0 {
		r.e = append(r.e[:0:0], r.e[drop:]...)
	}
}

// ack forgets the frames numbered up to and including a.
func (r *ring) ack(a uint64) {
	drop := 0
	for drop < len(r.e) && r.e[drop].f.N <= a {
		drop++
	}
	if drop > 0 {
		r.e = append(r.e[:0:0], r.e[drop:]...)
	}
}

// after returns the frames numbered above a, oldest first.
func (r *ring) after(a uint64) []Frame {
	var out []Frame
	for _, e := range r.e {
		if e.f.N > a {
			out = append(out, e.f)
		}
	}
	return out
}

// lost says whether frames above a were dropped from the ring before the receiver saw them.
func (r *ring) lost(a uint64) bool {
	return len(r.e) > 0 && r.e[0].f.N > a+1
}

type session struct {
	id, worker, person string
	// terms is the Codex policy the worker was told at `open`, as JSON: a session whose person's policy has
	// changed since ends (CloseSessionsNotUnder).
	terms             string
	ctl               *Peer
	ctlGone, wkGone   time.Time
	toWorker, toCtl   ring
	fromCtl, fromWk   uint64
	nToWorker, nToCtl int64
	recent            []time.Time // controller requests in the last minute
}

// Hub is the registry of live workers and open sessions.
type Hub struct {
	mu       sync.Mutex
	workers  map[string]*Peer
	sessions map[string]*session
	hooks    Hooks
	now      func() time.Time
}

// NewHub makes an empty hub.
func NewHub(h Hooks) *Hub {
	return &Hub{workers: map[string]*Peer{}, sessions: map[string]*session{}, hooks: h, now: time.Now}
}

func newSessionID() string { return "ses_" + strings.ToLower(rand.Text())[:16] }

// Online says whether a worker is connected.
func (h *Hub) Online(workerID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.workers[workerID] != nil
}

// OnlineWorkers lists the workers that are connected.
func (h *Hub) OnlineWorkers() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]bool, len(h.workers))
	for id := range h.workers {
		out[id] = true
	}
	return out
}

// SessionCount is the number of open sessions on a worker.
func (h *Hub) SessionCount(workerID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, s := range h.sessions {
		if s.worker == workerID {
			n++
		}
	}
	return n
}

// AttachWorker registers a worker's connection. A connection the worker still had is closed. `resume`
// names the sessions the worker remembers; the others it lost (it restarted) and end. `welcome` builds
// the first frame the worker gets, from the highest frame queen has from the worker for each resumed
// session (so the worker resends the rest); the frames the worker missed follow it.
func (h *Hub) AttachWorker(id string, p *Peer, resume []Resume, welcome func(received map[string]uint64) Frame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.workers[id]; old != nil && old != p {
		old.Close("replaced by a newer connection")
	}
	h.workers[id] = p
	known := make(map[string]uint64, len(resume))
	for _, r := range resume {
		known[r.S] = r.A
	}
	received := map[string]uint64{}
	for _, s := range h.sessions {
		if s.worker != id {
			continue
		}
		a, ok := known[s.id]
		if !ok {
			h.end(s, "worker restarted")
			continue
		}
		s.wkGone = time.Time{}
		s.toWorker.ack(a)
		received[s.id] = s.fromWk
	}
	p.Send(welcome(received))
	for _, s := range h.sessions {
		if s.worker != id {
			continue
		}
		for _, f := range s.toWorker.after(known[s.id]) {
			p.Send(f)
		}
	}
}

// DetachWorker removes a worker's connection if it is still the current one. Its sessions wait for it.
func (h *Hub) DetachWorker(id string, p *Peer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.workers[id] != p {
		return
	}
	delete(h.workers, id)
	now := h.now()
	for _, s := range h.sessions {
		if s.worker != id {
			continue
		}
		s.wkGone = now
		if s.ctl != nil {
			s.ctl.Send(workerOffline(s.id))
		}
	}
}

func workerOffline(session string) Frame {
	return Frame{V: Version, T: TypeEvent, S: session, Body: json.RawMessage(`{"method":"worker/offline","params":{}}`)}
}

// DisconnectWorker closes a worker's connection and ends its sessions (the worker was revoked).
func (h *Hub) DisconnectWorker(id, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.workers[id]; p != nil {
		p.Close(reason)
		delete(h.workers, id)
	}
	for _, s := range h.sessions {
		if s.worker == id {
			h.end(s, reason)
		}
	}
}

// OpenSession starts a session for a person on a worker and sends the worker the `open` frame. Frames
// the controller sends afterwards are numbered from 1.
func (h *Hub) OpenSession(workerID, personID, terms string, ctl *Peer, openID string, body json.RawMessage, welcome func(sid string) Frame) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	wp := h.workers[workerID]
	if wp == nil {
		return "", refuse(CodeOffline, "the worker is not connected")
	}
	n := 0
	for _, s := range h.sessions {
		if s.worker == workerID {
			n++
		}
	}
	if n >= MaxSessionsPerWork {
		return "", refuse(CodeBusy, "the worker has too many open sessions")
	}
	s := &session{id: newSessionID(), worker: workerID, person: personID, terms: terms, ctl: ctl}
	h.sessions[s.id] = s
	ctl.Send(welcome(s.id))
	if !wp.Send(Frame{V: Version, T: TypeOpen, S: s.id, ID: openID, Body: body}) {
		delete(h.sessions, s.id)
		return "", refuse(CodeOffline, "the worker is not connected")
	}
	if h.hooks.Started != nil {
		h.hooks.Started(s.id, workerID, personID)
	}
	return s.id, nil
}

// Resumed says how one session came back.
type Resumed struct {
	// Received is the highest frame queen has from the controller; the controller resends the rest.
	Received uint64 `json:"received"`
	// Lost is true when frames the controller missed were already dropped: reload the chat.
	Lost bool `json:"lost,omitempty"`
	// Gone is true when the session no longer exists (or is not this person's).
	Gone bool `json:"gone,omitempty"`
}

// ResumeController gives a person's sessions a new controller connection after the old one dropped. For
// each session in `resume`, `a` is the highest frame the controller received from the worker. `welcome`
// builds the first frame the controller gets; the frames it missed follow it. It returns the sessions
// that were attached, so the connection can detach them when it ends.
func (h *Hub) ResumeController(personID string, ctl *Peer, resume []Resume, welcome func(map[string]Resumed) Frame) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]Resumed{}
	var attached []string
	var replay []Frame
	for _, r := range resume {
		s := h.sessions[r.S]
		if s == nil || s.person != personID {
			out[r.S] = Resumed{Gone: true}
			continue
		}
		if s.ctl != nil && s.ctl != ctl {
			s.ctl.Close("replaced by a newer connection")
		}
		s.ctl, s.ctlGone = ctl, time.Time{}
		s.toCtl.ack(r.A)
		out[r.S] = Resumed{Received: s.fromCtl, Lost: s.toCtl.lost(r.A)}
		replay = append(replay, s.toCtl.after(r.A)...)
		attached = append(attached, s.id)
	}
	ctl.Send(welcome(out))
	for _, f := range replay {
		ctl.Send(f)
	}
	return attached
}

// DetachController notes that a controller connection ended; the session waits for it to return.
func (h *Hub) DetachController(sid string, ctl *Peer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[sid]; s != nil && s.ctl == ctl {
		s.ctl, s.ctlGone = nil, h.now()
	}
}

// accept checks the sequence number of a frame from one side. It returns whether to process the frame
// (false for a duplicate that a resume replayed) or an error for a gap.
func accept(last *uint64, f Frame) (bool, error) {
	switch {
	case f.N == 0:
		return false, refuse(CodeBadFrame, "frames in a session carry a number")
	case f.N <= *last:
		return false, nil
	case f.N != *last+1:
		return false, refuse(CodeSequence, "a frame is missing; reconnect to resume")
	}
	*last = f.N
	return true, nil
}

// FromController takes a frame a controller sent inside a session and forwards it to the worker.
func (h *Hub) FromController(sid string, ctl *Peer, f Frame) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sid]
	if s == nil || s.ctl != ctl {
		return refuse(CodeNoSession, "no such session")
	}
	if !fromController(f.T) {
		return refuse(CodeBadFrame, "a controller cannot send "+f.T)
	}
	now := h.now()
	if f.T == TypeRequest {
		keep := s.recent[:0]
		for _, t := range s.recent {
			if now.Sub(t) < time.Minute {
				keep = append(keep, t)
			}
		}
		s.recent = keep
		if len(s.recent) >= MaxRequestsPerMin {
			return refuse(CodeRateLimited, "too many requests")
		}
	}
	if f.A > 0 {
		s.toCtl.ack(f.A)
	}
	ok, err := accept(&s.fromCtl, f)
	if err != nil || !ok {
		return err
	}
	if f.T == TypeRequest {
		s.recent = append(s.recent, now)
	}
	s.toWorker.push(f, now)
	s.nToWorker++
	wp := h.workers[s.worker]
	if wp != nil && !s.wkGone.IsZero() {
		wp = nil
	}
	if f.T == TypeClose {
		// Ended first, so the session's token is gone before the worker hears the person closed it.
		h.end(s, "closed by the person", ctl, h.workers[s.worker])
	}
	if wp != nil {
		wp.Send(f)
	}
	return nil
}

// FromWorker takes a frame a worker sent inside a session and forwards it to the controller.
func (h *Hub) FromWorker(workerID string, wp *Peer, f Frame) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[f.S]
	if s == nil || s.worker != workerID || h.workers[workerID] != wp {
		return refuse(CodeNoSession, "no such session")
	}
	if !fromWorker(f.T) {
		return refuse(CodeBadFrame, "a worker cannot send "+f.T)
	}
	if f.A > 0 {
		s.toWorker.ack(f.A)
	}
	ok, err := accept(&s.fromWk, f)
	if err != nil || !ok {
		return err
	}
	s.toCtl.push(f, h.now())
	s.nToCtl++
	if s.ctl != nil {
		s.ctl.Send(f)
	}
	if f.T == TypeClose {
		h.end(s, "closed by the worker", wp, s.ctl)
	}
	return nil
}

// CloseSession ends a session from queen's side (access was withdrawn, for example).
func (h *Hub) CloseSession(sid, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[sid]; s != nil {
		h.end(s, reason)
	}
}

// CloseSessionsOf ends every session a person has on a worker, or on any worker when workerID is "".
func (h *Hub) CloseSessionsOf(personID, workerID, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.sessions {
		if s.person == personID && (workerID == "" || s.worker == workerID) {
			h.end(s, reason)
		}
	}
}

// CloseSessionsNotUnder ends the person's sessions on a worker that were opened under none of `terms`, and returns
// them. No terms (no policy any more) ends them all.
func (h *Hub) CloseSessionsNotUnder(personID, workerID, reason string, terms ...string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ended []string
	for _, s := range h.sessions {
		if s.person == personID && s.worker == workerID && !slices.Contains(terms, s.terms) {
			ended = append(ended, s.id)
			h.end(s, reason)
		}
	}
	return ended
}

// Sweep ends sessions that have waited too long for the side that left.
func (h *Hub) Sweep() {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for _, s := range h.sessions {
		switch {
		case s.ctl == nil && !s.ctlGone.IsZero() && now.Sub(s.ctlGone) > ResumeWindow:
			h.end(s, "the person did not come back")
		case !s.wkGone.IsZero() && now.Sub(s.wkGone) > ResumeWindow:
			h.end(s, "the worker did not come back")
		}
	}
}

// end closes a session and tells whoever is still attached. The caller holds the lock.
func (h *Hub) end(s *session, reason string, skip ...*Peer) {
	if h.sessions[s.id] == nil {
		return
	}
	delete(h.sessions, s.id)
	// The hook first: what depends on the session being open (its token) is gone before either side hears it ended.
	if h.hooks.Ended != nil {
		h.hooks.Ended(s.id, s.worker, s.person, reason, s.nToWorker, s.nToCtl)
	}
	body, _ := json.Marshal(map[string]string{"reason": reason})
	closing := Frame{V: Version, T: TypeClose, S: s.id, Body: body}
	skipped := func(p *Peer) bool {
		for _, q := range skip {
			if q == p {
				return true
			}
		}
		return false
	}
	if s.ctl != nil && !skipped(s.ctl) {
		s.ctl.Send(closing)
	}
	if wp := h.workers[s.worker]; wp != nil && !skipped(wp) {
		wp.Send(closing)
	}
}
