package link

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

// Directory is what the relay needs from the database. *store.Store implements it.
type Directory interface {
	Enroll(ctx context.Context, token, secretHash, addr string) (store.Worker, error)
	AuthenticateWorker(ctx context.Context, id, secret, addr string) (store.Worker, error)
	Worker(ctx context.Context, id string) (store.Worker, error)
	Workers(ctx context.Context) ([]store.Worker, error)
	MayDrive(ctx context.Context, who store.Subject, w store.Worker) (store.DriveGrant, error)
	// WorkerCodexPolicyFor is the Codex policy a session `who` opens on `w` runs under.
	WorkerCodexPolicyFor(ctx context.Context, who store.Subject, grant store.DriveGrant, w store.Worker) (store.CodexPolicy, error)
	StartLinkSession(ctx context.Context, id, workerID, personID string) error
	EndLinkSession(ctx context.Context, id, reason string, toWorker, toController int64) error
	Audit(ctx context.Context, actor, action, target, rid string) error
}

// People turns a bearer token into the person it names. *identity.Auth implements it.
type People interface {
	BearerPrincipal(ctx context.Context, raw string) (identity.Principal, error)
}

// Handler serves the three link endpoints and owns the hub.
type Handler struct {
	Dir    Directory
	People People
	Hub    *Hub
	// Behind says how many proxies sit in front: the client address is read from X-Forwarded-For only
	// when it is set. It is shown to Admins as "last seen from" and is not used for any decision.
	TrustForwarded bool
	wg             sync.WaitGroup

	mu sync.Mutex
	// rechecks holds, per open controller connection, how to check its person's access and Codex policy again
	// (RecheckPolicies).
	rechecks map[*conn]func(ctx context.Context)
	// tokens holds, by the hash of each worker session's token, who opened the session and on which worker. A token
	// lives as long as its session (docs/worker-codex.md).
	tokens map[string]sessionToken
}

type sessionToken struct {
	who     identity.Principal
	worker  string
	session string
}

// New makes a handler. Sessions it starts and ends are recorded and audited.
func New(dir Directory, people People) *Handler {
	h := &Handler{Dir: dir, People: people, rechecks: map[*conn]func(ctx context.Context){}, tokens: map[string]sessionToken{}}
	h.Hub = NewHub(Hooks{
		Started: func(id, workerID, personID string) {
			h.background(func(ctx context.Context) {
				if e := h.Dir.StartLinkSession(ctx, id, workerID, userRow(personID)); e != nil {
					slog.Error("link session not recorded", "session", id, "error", e)
				}
				_ = h.Dir.Audit(ctx, personID, "link.open", "worker:"+workerID+" session:"+id, id)
			})
		},
		Ended: func(id, workerID, personID, reason string, toWorker, toController int64) {
			h.forgetToken(id)
			h.background(func(ctx context.Context) {
				if e := h.Dir.EndLinkSession(ctx, id, reason, toWorker, toController); e != nil {
					slog.Error("link session end not recorded", "session", id, "error", e)
				}
				_ = h.Dir.Audit(ctx, personID, "link.close", "worker:"+workerID+" session:"+id+" "+reason, id)
			})
		},
	})
	return h
}

// userRow is the person's id when it names a row in users, else "": people with no row (an IdP user queen
// has not stored, a service client) are recorded by their audit actor only.
func userRow(personID string) string {
	if strings.HasPrefix(personID, "sub:") || strings.HasPrefix(personID, "svc:") {
		return ""
	}
	return personID
}

// background runs a recording task without holding up the hub, which calls its hooks under its lock.
func (h *Handler) background(f func(ctx context.Context)) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		f(ctx)
	}()
}

// Wait blocks until the recording tasks started so far have finished (for tests).
func (h *Handler) Wait() { h.wg.Wait() }

func (h *Handler) addr(r *http.Request) string {
	if h.TrustForwarded {
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			return strings.TrimSpace(strings.Split(v, ",")[0])
		}
	}
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// ---- enrollment ----

// Enroll turns an enrollment token into a worker. The worker made its own secret and sends only its hash.
func (h *Handler) Enroll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token      string `json:"token"`
		SecretHash string `json:"secret_hash"`
	}
	if e := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); e != nil {
		httpError(w, 400, CodeBadFrame, "expected a JSON body with token and secret_hash")
		return
	}
	if b, e := hex.DecodeString(in.SecretHash); e != nil || len(b) != 32 || in.Token == "" {
		httpError(w, 400, CodeBadFrame, "secret_hash must be the SHA-256 of the secret, as 64 hex digits")
		return
	}
	wk, e := h.Dir.Enroll(r.Context(), in.Token, strings.ToLower(in.SecretHash), h.addr(r))
	switch {
	case errors.Is(e, store.ErrBadEnrollment):
		httpError(w, 403, CodeForbidden, "this enrollment token is not valid")
		return
	case e != nil:
		httpError(w, 503, "unavailable", "enrollment is unavailable")
		return
	}
	_ = h.Dir.Audit(r.Context(), "worker:"+wk.ID, "worker.enroll", "worker:"+wk.ID+" label:"+wk.Label, wk.ID)
	writeJSON(w, 200, map[string]any{"worker_id": wk.ID, "label": wk.Label, "protocol": map[string]int{"min": MinVersion, "max": Version}})
}

// ---- the connection loops ----

// conn adapts a WebSocket to the hub: a writer goroutine drains the peer's queue and pings, and read
// parses frames under the dead-after deadline.
type conn struct {
	c    *websocket.Conn
	peer *Peer
	ctx  context.Context
	// done is closed when the writer has finished, after sending what was still queued.
	done chan struct{}
}

// finish closes the peer and gives the writer a moment to send what is queued (an error, a close) before
// the connection's context goes.
func (c *conn) finish(reason string) {
	c.peer.Close(reason)
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
}

func (c *conn) read(timeout time.Duration) (Frame, error) {
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	_, data, e := c.c.Read(ctx)
	if e != nil {
		return Frame{}, e
	}
	var f Frame
	if e = json.Unmarshal(data, &f); e != nil {
		return Frame{}, refuse(CodeBadFrame, "a frame is one JSON object")
	}
	return f, nil
}

// writeNow writes a frame directly; used only before the writer goroutine starts.
func (c *conn) writeNow(f Frame) error {
	b, _ := json.Marshal(f)
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	return c.c.Write(ctx, websocket.MessageText, b)
}

// pump writes everything the peer queues, and pings, until the peer closes.
func (c *conn) pump() {
	defer close(c.done)
	t := time.NewTicker(PingEvery)
	defer t.Stop()
	for {
		var f Frame
		select {
		case f = <-c.peer.Out():
		case <-t.C:
			f = Frame{V: Version, T: TypePing}
		case <-c.peer.Done():
			c.drain()
			_ = c.c.Close(websocket.StatusNormalClosure, trim(c.peer.Reason()))
			return
		case <-c.ctx.Done():
			return
		}
		if c.writeNow(f) != nil {
			c.peer.Close("write failed")
		}
	}
}

// drain writes what is still queued (a close frame, an error) before the connection goes.
func (c *conn) drain() {
	for {
		select {
		case f := <-c.peer.Out():
			if c.writeNow(f) != nil {
				return
			}
		default:
			return
		}
	}
}

func trim(s string) string {
	if len(s) > 100 {
		return s[:100]
	}
	return s
}

func body(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// firstHello reads and checks the first frame of a connection.
func (c *conn) firstHello() (Hello, int, error) {
	f, e := c.read(HelloWithin)
	if e != nil {
		return Hello{}, 0, e
	}
	if f.T != TypeHello {
		return Hello{}, 0, refuse(CodeBadFrame, "the first frame must be a hello")
	}
	var h Hello
	if e = json.Unmarshal(f.Body, &h); e != nil {
		return Hello{}, 0, refuse(CodeBadFrame, "the hello has no readable body")
	}
	v, e := negotiate(h)
	if e != nil {
		return Hello{}, 0, refuse(CodeVersion, "no protocol version in common; this queen speaks "+itoa(MinVersion)+" to "+itoa(Version))
	}
	return h, v, nil
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// refuseAndClose tells the other side why and ends the connection.
func (c *conn) refuseAndClose(e error, status websocket.StatusCode) {
	var re *Error
	if !errors.As(e, &re) {
		re = refuse(CodeBadFrame, "the connection ended")
	}
	_ = c.writeNow(errorFrame("", "", re.Code, re.Message))
	_ = c.c.Close(status, trim(re.Code))
}

// Worker serves GET /v1/link/worker: an ant-worker dials in and stays.
func (h *Handler) Worker(w http.ResponseWriter, r *http.Request) {
	h.Hub.Sweep()
	// A worker is a program, not a page: a browser must not be able to dial this.
	if r.Header.Get("Origin") != "" {
		httpError(w, 403, CodeForbidden, "workers do not connect from a browser")
		return
	}
	ws, e := websocket.Accept(w, r, nil)
	if e != nil {
		return
	}
	ws.SetReadLimit(MaxFrameBytes)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{c: ws, peer: NewPeer(), ctx: ctx, done: make(chan struct{})}

	hello, version, e := c.firstHello()
	if e != nil {
		c.refuseAndClose(e, websocket.StatusPolicyViolation)
		return
	}
	wk, e := h.Dir.AuthenticateWorker(ctx, hello.ID, hello.Secret, h.addr(r))
	if e != nil {
		c.refuseAndClose(refuse(CodeUnauthorized, "this worker credential is not valid"), websocket.StatusPolicyViolation)
		return
	}
	go c.pump()
	h.Hub.AttachWorker(wk.ID, c.peer, hello.Resume, func(received map[string]uint64) Frame {
		sessions := map[string]map[string]uint64{}
		for sid, n := range received {
			sessions[sid] = map[string]uint64{"received": n}
		}
		return Frame{V: version, T: TypeWelcome, Body: body(map[string]any{"version": version, "id": wk.ID, "label": wk.Label, "sessions": sessions})}
	})
	slog.Info("worker connected", "worker", wk.ID, "label", wk.Label)
	defer func() {
		h.Hub.DetachWorker(wk.ID, c.peer)
		c.finish("connection ended")
		slog.Info("worker disconnected", "worker", wk.ID)
	}()
	for {
		f, e := c.read(DeadAfter)
		if e != nil {
			return
		}
		switch f.T {
		case TypePing:
			c.peer.Send(Frame{V: Version, T: TypePong})
		case TypePong:
		case TypeResponse, TypeEvent, TypeQuestion, TypeClose:
			if e := h.Hub.FromWorker(wk.ID, c.peer, f); e != nil {
				c.peer.Send(replyError(f, e))
				if isCode(e, CodeSequence) {
					return
				}
			}
		default:
			c.peer.Send(errorFrame(f.S, f.ID, CodeBadFrame, "a worker cannot send "+f.T))
		}
	}
}

func replyError(f Frame, e error) Frame {
	var re *Error
	if !errors.As(e, &re) {
		re = refuse(CodeBadFrame, e.Error())
	}
	return errorFrame(f.S, f.ID, re.Code, re.Message)
}

func isCode(e error, code string) bool {
	var re *Error
	return errors.As(e, &re) && re.Code == code
}

// subject describes the caller for access decisions.
func subject(p identity.Principal) store.Subject {
	s := store.Subject{Groups: p.Groups, Client: p.Client}
	if !p.External {
		s.UserID = p.ID
	}
	return s
}

func bearer(r *http.Request) string {
	parts := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

// person is the caller named by the request's bearer token. It answers 401 and returns false when there is none.
func (h *Handler) person(w http.ResponseWriter, r *http.Request) (identity.Principal, bool) {
	tok := bearer(r)
	if tok == "" || h.People == nil {
		httpError(w, 401, CodeUnauthorized, "a bearer token is required")
		return identity.Principal{}, false
	}
	who, e := h.People.BearerPrincipal(r.Context(), tok)
	if e != nil {
		httpError(w, 401, CodeUnauthorized, "this token is not valid")
		return identity.Principal{}, false
	}
	return who, true
}

// drivableWorker is a worker as the person who may drive it sees it: no secrets, no audit fields.
type drivableWorker struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Online bool   `json:"online"`
}

// Drivable serves GET /v1/link/workers: the workers the caller may drive, and whether each is connected now.
func (h *Handler) Drivable(w http.ResponseWriter, r *http.Request) {
	who, ok := h.person(w, r)
	if !ok {
		return
	}
	all, e := h.Dir.Workers(r.Context())
	if e != nil {
		httpError(w, 503, "unavailable", "workers are unavailable")
		return
	}
	out := []drivableWorker{}
	for _, wk := range all {
		if wk.RevokedAt != nil {
			continue
		}
		grant, e := h.Dir.MayDrive(r.Context(), subject(who), wk)
		if e != nil {
			httpError(w, 503, "unavailable", "access could not be checked")
			return
		}
		if grant.Allowed {
			out = append(out, drivableWorker{ID: wk.ID, Label: wk.Label, Online: h.Hub.Online(wk.ID)})
		}
	}
	writeJSON(w, 200, map[string]any{"workers": out})
}

// Control serves GET /v1/link/control?worker=<id>: a person's ant-drones, driving one worker.
func (h *Handler) Control(w http.ResponseWriter, r *http.Request) {
	h.Hub.Sweep()
	who, ok := h.person(w, r)
	if !ok {
		return
	}
	wk, e := h.Dir.Worker(r.Context(), r.URL.Query().Get("worker"))
	if e != nil || wk.RevokedAt != nil {
		httpError(w, 404, CodeNoSuchWorker, "no such worker")
		return
	}
	grant, e := h.Dir.MayDrive(r.Context(), subject(who), wk)
	if e != nil {
		httpError(w, 503, "unavailable", "access could not be checked")
		return
	}
	if !grant.Allowed {
		_ = h.Dir.Audit(r.Context(), who.ID, "link.refused", "worker:"+wk.ID, r.Header.Get("X-Request-ID"))
		httpError(w, 403, CodeForbidden, "you may not drive this worker")
		return
	}
	ws, e := websocket.Accept(w, r, nil)
	if e != nil {
		return
	}
	ws.SetReadLimit(MaxFrameBytes)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{c: ws, peer: NewPeer(), ctx: ctx, done: make(chan struct{})}

	hello, version, e := c.firstHello()
	if e != nil {
		c.refuseAndClose(e, websocket.StatusPolicyViolation)
		return
	}
	go c.pump()
	// Asked before ResumeController, which holds the hub's lock while it builds the welcome.
	online := h.Hub.Online(wk.ID)
	attached := h.Hub.ResumeController(who.ID, c.peer, hello.Resume, func(sessions map[string]Resumed) Frame {
		return Frame{V: version, T: TypeWelcome, Body: body(map[string]any{
			"version":  version,
			"worker":   map[string]any{"id": wk.ID, "label": wk.Label, "online": online},
			"sessions": sessions,
		})}
	})
	opened := slices.Clone(attached)
	defer func() {
		for _, sid := range opened {
			h.Hub.DetachController(sid, c.peer)
		}
		c.finish("connection ended")
	}()

	requestID := r.Header.Get("X-Request-ID")
	h.watch(c, func(ctx context.Context) { h.recheck(ctx, who, wk, requestID) })
	defer h.unwatch(c)
	checked, allowed := time.Now(), grant
	// stillAllowed rechecks at most every AccessRecheck; a person whose access was withdrawn may not ask any more.
	stillAllowed := func() bool {
		if time.Since(checked) < AccessRecheck {
			return allowed.Allowed
		}
		if g, ok := h.recheck(ctx, who, wk, requestID); ok {
			checked, allowed = time.Now(), g
		}
		return allowed.Allowed
	}
	for {
		f, e := c.read(DeadAfter)
		if e != nil {
			return
		}
		switch f.T {
		case TypePing:
			c.peer.Send(Frame{V: Version, T: TypePong})
		case TypePong:
		case TypeOpen:
			if !stillAllowed() {
				c.peer.Send(errorFrame("", f.ID, CodeForbidden, "you may no longer drive this worker"))
				return
			}
			// The worker applies this to the session's Codex; a session without one is not opened.
			policy, e := h.Dir.WorkerCodexPolicyFor(ctx, subject(who), allowed, wk)
			if e != nil {
				c.peer.Send(errorFrame("", f.ID, CodeForbidden, e.Error()))
				continue
			}
			sid, e := h.openSession(who, wk.ID, policy, c.peer, f.ID, json.RawMessage(nonEmpty(f.Body)), version)
			if e != nil {
				c.peer.Send(replyError(f, e))
				continue
			}
			opened = append(opened, sid)
		case TypeRequest, TypeAnswer, TypeClose:
			if f.T == TypeRequest && !stillAllowed() {
				c.peer.Send(errorFrame(f.S, f.ID, CodeForbidden, "you may no longer drive this worker"))
				return
			}
			if e := h.Hub.FromController(f.S, c.peer, f); e != nil {
				c.peer.Send(replyError(f, e))
				if isCode(e, CodeSequence) {
					return
				}
			}
		default:
			c.peer.Send(errorFrame(f.S, f.ID, CodeBadFrame, "a controller cannot send "+f.T))
		}
	}
}

// OpenRun opens a session on `workerID` for `who` that queen itself controls through `ctl`: a worker job's run
// (docs/worker-jobs.md). The access check and the policy are a person's own, made to run unattended
// (store.JobCodexPolicy); the worker sees an ordinary session.
func (h *Handler) OpenRun(ctx context.Context, who identity.Principal, workerID string, ctl *Peer, openID string) (string, error) {
	wk, e := h.Dir.Worker(ctx, workerID)
	if e != nil || wk.RevokedAt != nil {
		return "", refuse(CodeNoSuchWorker, "the job's worker no longer exists")
	}
	grant, e := h.Dir.MayDrive(ctx, subject(who), wk)
	if e != nil {
		return "", e
	}
	if !grant.Allowed {
		return "", refuse(CodeForbidden, "the job's owner may no longer drive this worker")
	}
	policy, e := h.Dir.WorkerCodexPolicyFor(ctx, subject(who), grant, wk)
	if e != nil {
		return "", refuse(CodeForbidden, e.Error())
	}
	return h.openSession(who, wk.ID, store.JobCodexPolicy(policy), ctl, openID, json.RawMessage(`{}`), Version)
}

// openSession opens a session for `who` on `workerID` under `policy`, controlled through `ctl`: it issues the
// session's token, sends the worker `open` with the person, the policy and the token, and binds the token to the
// session. Callers decide `policy` after checking `who` may drive the worker.
func (h *Handler) openSession(who identity.Principal, workerID string, policy store.CodexPolicy, ctl *Peer, openID string, params json.RawMessage, version int) (string, error) {
	token := h.issueToken(who, workerID)
	open := body(map[string]any{
		"person": map[string]string{"id": who.ID, "email": who.Email},
		"params": params,
		"codex":  policy,
		"token":  token,
	})
	sid, e := h.Hub.OpenSession(workerID, who.ID, policyTerms(policy), ctl, openID, open, func(sid string) Frame {
		// Bound under the hub's lock, before the session can end, so Ended always finds the token.
		h.bindToken(token, sid)
		return Frame{V: version, T: TypeWelcome, S: sid, ID: openID, Body: body(map[string]any{"session": sid})}
	})
	if e != nil {
		h.discardToken(token)
		return "", e
	}
	return sid, nil
}

// recheck asks again whether `who` may drive `wk` and under which Codex policy, and ends their sessions there that
// may no longer run as they are: all of them when access was withdrawn, those under an old policy otherwise. ok is
// false when access could not be checked; nothing is ended then.
func (h *Handler) recheck(ctx context.Context, who identity.Principal, wk store.Worker, requestID string) (grant store.DriveGrant, ok bool) {
	g, e := h.Dir.MayDrive(ctx, subject(who), wk)
	if e != nil {
		return store.DriveGrant{}, false
	}
	if !g.Allowed {
		h.Hub.CloseSessionsOf(who.ID, wk.ID, "access withdrawn")
		_ = h.Dir.Audit(ctx, who.ID, "link.refused", "worker:"+wk.ID+" access withdrawn", requestID)
		return g, true
	}
	h.endSessionsUnderAnOldPolicy(ctx, who, g, wk, requestID)
	return g, true
}

// RecheckPolicies checks every connected person's access and Codex policy now, without waiting for their next
// request. The admin changes that decide them (publishing the Drones policy, roles, tool sets, role bindings,
// worker access) call it, so sessions they affect end at once. A session whose person is not connected (within the
// resume window) is rechecked at their next request.
func (h *Handler) RecheckPolicies() {
	h.mu.Lock()
	checks := make([]func(ctx context.Context), 0, len(h.rechecks))
	for _, check := range h.rechecks {
		checks = append(checks, check)
	}
	h.mu.Unlock()
	for _, check := range checks {
		h.background(check)
	}
}

func (h *Handler) watch(c *conn, check func(ctx context.Context)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rechecks[c] = check
}

func (h *Handler) unwatch(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.rechecks, c)
}

// endSessionsUnderAnOldPolicy ends the person's sessions on a worker that run under a Codex policy that is no
// longer theirs (an Owner published again, their roles or the worker's agent role changed). The worker's Codex
// was started under the old one; the person opens the worker again to work under the new one. A failure to look
// the policy up leaves the sessions alone.
func (h *Handler) endSessionsUnderAnOldPolicy(ctx context.Context, who identity.Principal, grant store.DriveGrant, wk store.Worker, requestID string) {
	var terms []string
	reason := ""
	policy, e := h.Dir.WorkerCodexPolicyFor(ctx, subject(who), grant, wk)
	var none store.NoCodexPolicy
	switch {
	case errors.As(e, &none):
		reason = "you no longer have a Drones policy on this worker: " + none.Reason
	case e != nil:
		return
	default:
		// A job's run on the worker is under the same policy made to run unattended; it stays while that is current.
		terms = []string{policyTerms(policy), policyTerms(store.JobCodexPolicy(policy))}
		reason = "your Drones policy changed: open the worker again to work under the new one"
	}
	for _, sid := range h.Hub.CloseSessionsNotUnder(who.ID, wk.ID, reason, terms...) {
		_ = h.Dir.Audit(ctx, who.ID, "link.policy_changed", "worker:"+wk.ID+" session:"+sid, requestID)
	}
}

// issueToken makes the token a worker session's Codex uses for its model and connector calls (docs/worker-codex.md).
// Only its hash is kept; it works once bound to a session and until that session ends.
func (h *Handler) issueToken(who identity.Principal, worker string) string {
	token := store.SessionTokenPrefix + strings.ToLower(store.ID()+store.ID())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tokens[store.Hash(token)] = sessionToken{who: who, worker: worker}
	return token
}

func (h *Handler) bindToken(token, session string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t, ok := h.tokens[store.Hash(token)]; ok {
		t.session = session
		h.tokens[store.Hash(token)] = t
	}
}

// forgetToken ends the token of a session that ended.
func (h *Handler) forgetToken(session string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for hash, t := range h.tokens {
		if t.session == session {
			delete(h.tokens, hash)
		}
	}
}

// discardToken drops a token issued for an open that did not become a session.
func (h *Handler) discardToken(token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.tokens, store.Hash(token))
}

// SessionPrincipal says who opened the worker session a token belongs to, and on which worker. ok is false for a
// token queen did not issue or whose session has ended.
func (h *Handler) SessionPrincipal(token string) (who identity.Principal, worker string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, found := h.tokens[store.Hash(token)]
	if !found || t.session == "" {
		return identity.Principal{}, "", false
	}
	return t.who, t.worker, true
}

// policyTerms is a policy as the hub compares it: the JSON the worker was sent.
func policyTerms(policy store.CodexPolicy) string {
	b, _ := json.Marshal(policy) // a plain struct always encodes
	return string(b)
}

func nonEmpty(b json.RawMessage) []byte {
	if len(b) == 0 {
		return []byte("{}")
	}
	return b
}
