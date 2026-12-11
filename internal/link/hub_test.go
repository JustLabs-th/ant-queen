package link

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorded collects what the hooks were told.
type recorded struct {
	mu      sync.Mutex
	started []string
	ended   []endedSession
}

type endedSession struct {
	id, reason             string
	toWorker, toController int64
}

func (r *recorded) hooks() Hooks {
	return Hooks{
		Started: func(id, workerID, personID string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.started = append(r.started, id)
		},
		Ended: func(id, workerID, personID, reason string, toWorker, toController int64) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.ended = append(r.ended, endedSession{id, reason, toWorker, toController})
		},
	}
}

func welcomeFrame(string) Frame             { return Frame{V: Version, T: TypeWelcome} }
func welcomeWorker(map[string]uint64) Frame { return Frame{V: Version, T: TypeWelcome} }
func welcomeCtl(map[string]Resumed) Frame   { return Frame{V: Version, T: TypeWelcome} }
func req(s string, n uint64, id string) Frame {
	return Frame{V: Version, T: TypeRequest, S: s, N: n, ID: id}
}
func evt(s string, n uint64) Frame { return Frame{V: Version, T: TypeEvent, S: s, N: n} }

// next takes one queued frame, or fails the test if none is waiting.
func next(t *testing.T, p *Peer) Frame {
	t.Helper()
	select {
	case f := <-p.Out():
		return f
	case <-time.After(time.Second):
		t.Fatal("expected a frame")
		return Frame{}
	}
}

func none(t *testing.T, p *Peer) {
	t.Helper()
	select {
	case f := <-p.Out():
		t.Fatalf("unexpected frame %+v", f)
	default:
	}
}

// rig is a hub with one worker online and one session open for a person.
type rig struct {
	hub    *Hub
	rec    *recorded
	worker *Peer
	ctl    *Peer
	sid    string
	clock  time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	rec := &recorded{}
	h := NewHub(rec.hooks())
	r := &rig{hub: h, rec: rec, worker: NewPeer(), ctl: NewPeer(), clock: time.Now()}
	h.now = func() time.Time { return r.clock }
	h.AttachWorker("wk_1", r.worker, nil, welcomeWorker)
	if f := next(t, r.worker); f.T != TypeWelcome {
		t.Fatalf("worker got %s first, want welcome", f.T)
	}
	sid, err := h.OpenSession("wk_1", "u1", "terms", r.ctl, "o1", json.RawMessage(`{}`), welcomeFrame)
	if err != nil {
		t.Fatal(err)
	}
	r.sid = sid
	if f := next(t, r.ctl); f.T != TypeWelcome {
		t.Fatalf("controller got %s first, want welcome", f.T)
	}
	if f := next(t, r.worker); f.T != TypeOpen || f.S != sid || f.ID != "o1" {
		t.Fatalf("worker should be told to open: %+v", f)
	}
	return r
}

func TestOpeningOnAnOfflineWorkerIsRefused(t *testing.T) {
	h := NewHub(Hooks{})
	_, err := h.OpenSession("wk_x", "u1", "terms", NewPeer(), "o1", nil, welcomeFrame)
	if !isCode(err, CodeOffline) {
		t.Fatalf("got %v, want worker_offline", err)
	}
}

func TestFramesGoBothWaysInOrderAndKeepTheirNumbers(t *testing.T) {
	r := newRig(t)
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, 1, "r1")); e != nil {
		t.Fatal(e)
	}
	if f := next(t, r.worker); f.T != TypeRequest || f.N != 1 || f.ID != "r1" {
		t.Fatalf("worker got %+v", f)
	}
	if e := r.hub.FromWorker("wk_1", r.worker, evt(r.sid, 1)); e != nil {
		t.Fatal(e)
	}
	if f := next(t, r.ctl); f.T != TypeEvent || f.N != 1 {
		t.Fatalf("controller got %+v", f)
	}
	// A frame that skips a number is refused, and a repeated one is ignored.
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, 3, "r3")); !isCode(e, CodeSequence) {
		t.Fatalf("a gap should be a sequence error, got %v", e)
	}
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, 1, "r1")); e != nil {
		t.Fatalf("a replayed frame is ignored, got %v", e)
	}
	none(t, r.worker)
	// An unnumbered frame is not allowed inside a session.
	if e := r.hub.FromController(r.sid, r.ctl, Frame{V: Version, T: TypeRequest, S: r.sid}); !isCode(e, CodeBadFrame) {
		t.Fatalf("got %v", e)
	}
}

func TestEachSideMayOnlySendItsOwnTypes(t *testing.T) {
	r := newRig(t)
	if e := r.hub.FromController(r.sid, r.ctl, Frame{V: Version, T: TypeEvent, S: r.sid, N: 1}); !isCode(e, CodeBadFrame) {
		t.Fatalf("a controller cannot send an event, got %v", e)
	}
	if e := r.hub.FromWorker("wk_1", r.worker, Frame{V: Version, T: TypeRequest, S: r.sid, N: 1}); !isCode(e, CodeBadFrame) {
		t.Fatalf("a worker cannot send a request, got %v", e)
	}
	// Another worker, or a controller that is not this session's, cannot touch it.
	other := NewPeer()
	r.hub.AttachWorker("wk_2", other, nil, welcomeWorker)
	next(t, other)
	if e := r.hub.FromWorker("wk_2", other, evt(r.sid, 1)); !isCode(e, CodeNoSession) {
		t.Fatalf("got %v", e)
	}
	if e := r.hub.FromController(r.sid, NewPeer(), req(r.sid, 1, "x")); !isCode(e, CodeNoSession) {
		t.Fatalf("got %v", e)
	}
}

func TestAControllerThatReturnsGetsWhatItMissed(t *testing.T) {
	r := newRig(t)
	for n := uint64(1); n <= 3; n++ {
		if e := r.hub.FromWorker("wk_1", r.worker, evt(r.sid, n)); e != nil {
			t.Fatal(e)
		}
		next(t, r.ctl)
	}
	// The window drops after seeing frame 1; frames 2 and 3 were sent to a dead connection.
	r.hub.DetachController(r.sid, r.ctl)
	if e := r.hub.FromWorker("wk_1", r.worker, evt(r.sid, 4)); e != nil {
		t.Fatal(e)
	}

	back := NewPeer()
	attached := r.hub.ResumeController("u1", back, []Resume{{S: r.sid, A: 1}}, func(m map[string]Resumed) Frame {
		if m[r.sid].Lost || m[r.sid].Gone || m[r.sid].Received != 0 {
			t.Errorf("resume says %+v", m[r.sid])
		}
		return Frame{V: Version, T: TypeWelcome}
	})
	if len(attached) != 1 {
		t.Fatalf("attached %v", attached)
	}
	if f := next(t, back); f.T != TypeWelcome {
		t.Fatalf("welcome must come first, got %s", f.T)
	}
	for _, want := range []uint64{2, 3, 4} {
		if f := next(t, back); f.N != want {
			t.Fatalf("replayed frame %d, want %d", f.N, want)
		}
	}
	none(t, back)

	// Someone else cannot take the session over, and an unknown one is reported gone.
	stranger := NewPeer()
	r.hub.ResumeController("u2", stranger, []Resume{{S: r.sid}, {S: "ses_nope"}}, func(m map[string]Resumed) Frame {
		if !m[r.sid].Gone || !m["ses_nope"].Gone {
			t.Errorf("both should be gone: %+v", m)
		}
		return Frame{V: Version, T: TypeWelcome}
	})
}

func TestFramesTheControllerAcknowledgedAreNotReplayed(t *testing.T) {
	r := newRig(t)
	for n := uint64(1); n <= 2; n++ {
		_ = r.hub.FromWorker("wk_1", r.worker, evt(r.sid, n))
		next(t, r.ctl)
	}
	// The controller's next frame acknowledges worker frame 2.
	if e := r.hub.FromController(r.sid, r.ctl, Frame{V: Version, T: TypeRequest, S: r.sid, N: 1, A: 2, ID: "r1"}); e != nil {
		t.Fatal(e)
	}
	next(t, r.worker)
	r.hub.DetachController(r.sid, r.ctl)
	back := NewPeer()
	r.hub.ResumeController("u1", back, []Resume{{S: r.sid, A: 0}}, func(m map[string]Resumed) Frame {
		if m[r.sid].Lost {
			t.Error("nothing was lost: the acknowledged frames were simply forgotten")
		}
		return Frame{V: Version, T: TypeWelcome}
	})
	next(t, back)
	none(t, back)
}

func TestFramesDroppedFromTheReplayBufferAreReportedAsLost(t *testing.T) {
	r := newRig(t)
	r.hub.DetachController(r.sid, r.ctl)
	for n := uint64(1); n <= ReplayFrames+50; n++ {
		if e := r.hub.FromWorker("wk_1", r.worker, evt(r.sid, n)); e != nil {
			t.Fatal(e)
		}
	}
	back := NewPeer()
	var lost bool
	r.hub.ResumeController("u1", back, []Resume{{S: r.sid, A: 0}}, func(m map[string]Resumed) Frame {
		lost = m[r.sid].Lost
		return Frame{V: Version, T: TypeWelcome}
	})
	if !lost {
		t.Fatal("the controller missed frames that are gone and must be told to reload")
	}
}

func TestAWorkerThatReturnsGetsTheRequestsItMissed(t *testing.T) {
	r := newRig(t)
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, 1, "r1")); e != nil {
		t.Fatal(e)
	}
	next(t, r.worker)
	if e := r.hub.FromWorker("wk_1", r.worker, evt(r.sid, 1)); e != nil {
		t.Fatal(e)
	}
	next(t, r.ctl)

	// The worker's connection drops; the controller is told, and its next request waits.
	r.hub.DetachWorker("wk_1", r.worker)
	if f := next(t, r.ctl); f.T != TypeEvent || string(f.Body) == "" {
		t.Fatalf("the controller should hear the worker went offline: %+v", f)
	}
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, 2, "r2")); e != nil {
		t.Fatal(e)
	}

	back := NewPeer()
	r.hub.AttachWorker("wk_1", back, []Resume{{S: r.sid, A: 1}}, func(m map[string]uint64) Frame {
		if m[r.sid] != 1 {
			t.Errorf("queen has 1 frame from the worker, said %d", m[r.sid])
		}
		return Frame{V: Version, T: TypeWelcome}
	})
	if f := next(t, back); f.T != TypeWelcome {
		t.Fatalf("welcome first, got %s", f.T)
	}
	if f := next(t, back); f.T != TypeRequest || f.N != 2 {
		t.Fatalf("the missed request should follow: %+v", f)
	}
}

func TestSessionsAWorkerForgotAreEnded(t *testing.T) {
	r := newRig(t)
	r.hub.DetachWorker("wk_1", r.worker)
	next(t, r.ctl) // worker/offline
	back := NewPeer()
	// The worker restarted and remembers nothing.
	r.hub.AttachWorker("wk_1", back, nil, welcomeWorker)
	f := next(t, r.ctl)
	if f.T != TypeClose {
		t.Fatalf("the controller should be told the session ended: %+v", f)
	}
	if len(r.rec.ended) != 1 || r.rec.ended[0].reason != "worker restarted" {
		t.Fatalf("ended: %+v", r.rec.ended)
	}
}

func TestClosingEndsTheSessionOnceAndTellsTheOtherSide(t *testing.T) {
	r := newRig(t)
	for n := uint64(1); n <= 2; n++ {
		_ = r.hub.FromController(r.sid, r.ctl, req(r.sid, n, "r"))
		next(t, r.worker)
	}
	_ = r.hub.FromWorker("wk_1", r.worker, evt(r.sid, 1))
	next(t, r.ctl)
	if e := r.hub.FromController(r.sid, r.ctl, Frame{V: Version, T: TypeClose, S: r.sid, N: 3}); e != nil {
		t.Fatal(e)
	}
	if f := next(t, r.worker); f.T != TypeClose || f.N != 3 {
		t.Fatalf("the worker gets the close the person sent: %+v", f)
	}
	none(t, r.worker) // not a second one from queen
	none(t, r.ctl)    // and the person is not told what they just did
	if len(r.rec.ended) != 1 {
		t.Fatalf("ended: %+v", r.rec.ended)
	}
	e := r.rec.ended[0]
	if e.reason != "closed by the person" || e.toWorker != 3 || e.toController != 1 {
		t.Fatalf("recorded %+v", e)
	}
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, 4, "r")); !isCode(e, CodeNoSession) {
		t.Fatalf("a closed session accepts nothing, got %v", e)
	}
}

func TestASessionWaitsForTheSideThatLeftThenEnds(t *testing.T) {
	r := newRig(t)
	r.hub.DetachController(r.sid, r.ctl)
	r.clock = r.clock.Add(ResumeWindow - time.Second)
	r.hub.Sweep()
	if len(r.rec.ended) != 0 {
		t.Fatal("it should still be waiting")
	}
	r.clock = r.clock.Add(2 * time.Second)
	r.hub.Sweep()
	if len(r.rec.ended) != 1 || r.rec.ended[0].reason != "the person did not come back" {
		t.Fatalf("ended: %+v", r.rec.ended)
	}
}

func TestRequestsAreRateLimitedPerSession(t *testing.T) {
	r := newRig(t)
	for n := uint64(1); n <= MaxRequestsPerMin; n++ {
		if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, n, "r")); e != nil {
			t.Fatalf("request %d: %v", n, e)
		}
		next(t, r.worker)
	}
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, MaxRequestsPerMin+1, "r")); !isCode(e, CodeRateLimited) {
		t.Fatalf("got %v", e)
	}
	r.clock = r.clock.Add(61 * time.Second)
	if e := r.hub.FromController(r.sid, r.ctl, req(r.sid, MaxRequestsPerMin+1, "r")); e != nil {
		t.Fatalf("a minute later it is allowed again: %v", e)
	}
}

func TestAWorkerHasALimitOnOpenSessions(t *testing.T) {
	r := newRig(t)
	for i := 1; i < MaxSessionsPerWork; i++ {
		if _, e := r.hub.OpenSession("wk_1", "u1", "terms", NewPeer(), "o", nil, welcomeFrame); e != nil {
			t.Fatalf("session %d: %v", i+1, e)
		}
	}
	if _, e := r.hub.OpenSession("wk_1", "u1", "terms", NewPeer(), "o", nil, welcomeFrame); !isCode(e, CodeBusy) {
		t.Fatalf("got %v", e)
	}
}

func TestRevokingAWorkerEndsItsSessionsAndClosesItsConnection(t *testing.T) {
	r := newRig(t)
	r.hub.DisconnectWorker("wk_1", "worker revoked")
	select {
	case <-r.worker.Done():
	default:
		t.Fatal("the worker's connection should be closed")
	}
	if f := next(t, r.ctl); f.T != TypeClose {
		t.Fatalf("the controller should be told: %+v", f)
	}
	if r.hub.Online("wk_1") {
		t.Fatal("it is no longer online")
	}
}

func TestAnOldConnectionOfTheSameWorkerIsReplaced(t *testing.T) {
	r := newRig(t)
	fresh := NewPeer()
	r.hub.AttachWorker("wk_1", fresh, []Resume{{S: r.sid}}, welcomeWorker)
	select {
	case <-r.worker.Done():
	default:
		t.Fatal("the older connection should be closed")
	}
	// The old connection's cleanup must not unseat the new one.
	r.hub.DetachWorker("wk_1", r.worker)
	if !r.hub.Online("wk_1") {
		t.Fatal("the new connection is the current one")
	}
}

func TestAPeerThatCannotKeepUpIsClosedNotWaitedFor(t *testing.T) {
	p := NewPeer()
	for i := 0; i < cap(p.out)+1; i++ {
		p.Send(Frame{V: Version, T: TypeEvent})
	}
	select {
	case <-p.Done():
		if p.Reason() != "too slow" {
			t.Fatalf("reason %q", p.Reason())
		}
	default:
		t.Fatal("a full queue should close the peer")
	}
}

func TestVersionsAreNegotiatedToTheHighestInCommon(t *testing.T) {
	var h Hello
	h.Versions.Min, h.Versions.Max = 1, 5
	if v, e := negotiate(h); e != nil || v != Version {
		t.Fatalf("got %d, %v", v, e)
	}
	h.Versions.Min, h.Versions.Max = Version+1, Version+3
	if _, e := negotiate(h); e == nil {
		t.Fatal("a worker that needs a newer protocol cannot connect")
	}
	if _, e := negotiate(Hello{}); e == nil {
		t.Fatal("a hello with no versions is refused")
	}
}

func TestOnlySessionsOpenedUnderOtherTermsAreClosed(t *testing.T) {
	r := newRig(t)
	if ended := r.hub.CloseSessionsNotUnder("u1", "wk_1", "policy changed", "terms"); len(ended) != 0 {
		t.Fatalf("a session under the same terms stays: %v", ended)
	}
	if ended := r.hub.CloseSessionsNotUnder("u1", "wk_1", "policy changed", "job terms", "terms"); len(ended) != 0 {
		t.Fatalf("a session under any of the current terms stays (a person's and a job run's): %v", ended)
	}
	if ended := r.hub.CloseSessionsNotUnder("u2", "wk_1", "policy changed", "other"); len(ended) != 0 {
		t.Fatalf("another person's sessions stay: %v", ended)
	}
	if ended := r.hub.CloseSessionsNotUnder("u1", "wk_1", "policy changed", "other"); len(ended) != 1 || ended[0] != r.sid {
		t.Fatalf("ended = %v", ended)
	}
	if f := next(t, r.ctl); f.T != TypeClose || !strings.Contains(string(f.Body), "policy changed") {
		t.Fatalf("controller got %s %s", f.T, f.Body)
	}
}

// A person's close ends the session, and so revokes its token in the Ended hook, before the worker is sent the
// close: a worker that heard the session closed never finds its token still working.
func TestAPersonsCloseEndsTheSessionBeforeTheWorkerHearsIt(t *testing.T) {
	worker, ctl := NewPeer(), NewPeer()
	queuedAtEnd := -1
	h := NewHub(Hooks{Ended: func(string, string, string, string, int64, int64) { queuedAtEnd = len(worker.out) }})
	h.AttachWorker("wk_1", worker, nil, welcomeWorker)
	next(t, worker)
	sid, err := h.OpenSession("wk_1", "u1", "terms", ctl, "o1", json.RawMessage(`{}`), welcomeFrame)
	if err != nil {
		t.Fatal(err)
	}
	next(t, worker)
	if err := h.FromController(sid, ctl, Frame{V: Version, T: TypeClose, S: sid, N: 1, Body: json.RawMessage(`{"reason":"done"}`)}); err != nil {
		t.Fatal(err)
	}
	if queuedAtEnd != 0 {
		t.Fatalf("the worker had %d frames queued when the session ended; the close must come after", queuedAtEnd)
	}
	if f := next(t, worker); f.T != TypeClose || f.S != sid {
		t.Fatalf("the worker is still told: %+v", f)
	}
}
