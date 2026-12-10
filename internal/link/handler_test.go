package link

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

// fakeDir stands in for the database: one enrollment token, a list of workers, and a rule for who may drive.
type fakeDir struct {
	mu       sync.Mutex
	workers  map[string]store.Worker
	secrets  map[string]string // worker id -> hash of its secret
	token    string
	drive    map[string]bool // person id -> may drive
	codex    store.CodexPolicy
	codexErr error
	audits   []string
	sessions map[string]string // session -> end reason ("" while open)
}

func newFakeDir() *fakeDir {
	return &fakeDir{
		workers:  map[string]store.Worker{},
		secrets:  map[string]string{},
		token:    "ew_good",
		drive:    map[string]bool{},
		sessions: map[string]string{},
	}
}

func (d *fakeDir) Enroll(_ context.Context, token, secretHash, _ string) (store.Worker, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if token != d.token {
		return store.Worker{}, store.ErrBadEnrollment
	}
	d.token = ""
	w := store.Worker{ID: "wk_test", Label: "build"}
	d.workers[w.ID], d.secrets[w.ID] = w, secretHash
	return w, nil
}

func (d *fakeDir) AuthenticateWorker(_ context.Context, id, secret, _ string) (store.Worker, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.workers[id]
	if !ok || d.secrets[id] != store.Hash(secret) || w.RevokedAt != nil {
		return store.Worker{}, store.ErrBadWorker
	}
	return w, nil
}

func (d *fakeDir) Worker(_ context.Context, id string) (store.Worker, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w, ok := d.workers[id]; ok {
		return w, nil
	}
	return store.Worker{}, store.ErrNotFound
}

func (d *fakeDir) Workers(_ context.Context) ([]store.Worker, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]store.Worker, 0, len(d.workers))
	for _, w := range d.workers {
		out = append(out, w)
	}
	return out, nil
}

func (d *fakeDir) MayDrive(_ context.Context, who store.Subject, _ store.Worker) (store.DriveGrant, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return store.DriveGrant{Allowed: d.drive[who.UserID]}, nil
}

func (d *fakeDir) WorkerCodexPolicyFor(context.Context, store.Subject, store.DriveGrant, store.Worker) (store.CodexPolicy, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.codex, d.codexErr
}

func (d *fakeDir) StartLinkSession(_ context.Context, id, _, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions[id] = ""
	return nil
}

func (d *fakeDir) EndLinkSession(_ context.Context, id, reason string, _, _ int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions[id] = reason
	return nil
}

func (d *fakeDir) Audit(_ context.Context, actor, action, target, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.audits = append(d.audits, actor+" "+action+" "+target)
	return nil
}

func (d *fakeDir) auditHas(sub string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, a := range d.audits {
		if strings.Contains(a, sub) {
			return true
		}
	}
	return false
}

// fakePeople knows two tokens.
type fakePeople struct{}

func (fakePeople) BearerPrincipal(_ context.Context, raw string) (identity.Principal, error) {
	switch raw {
	case "tok-alice":
		return identity.Principal{ID: "u_alice", Email: "alice@example.test"}, nil
	case "tok-bob":
		return identity.Principal{ID: "u_bob", Email: "bob@example.test"}, nil
	}
	return identity.Principal{}, errors.New("bad token")
}

type env struct {
	h   *Handler
	dir *fakeDir
	srv *httptest.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := newFakeDir()
	dir.drive["u_alice"] = true
	h := New(dir, fakePeople{})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/link/enroll", h.Enroll)
	mux.HandleFunc("GET /v1/link/worker", h.Worker)
	mux.HandleFunc("GET /v1/link/control", h.Control)
	mux.HandleFunc("GET /v1/link/workers", h.Drivable)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{h, dir, srv}
}

func (e *env) ws(path string) string { return "ws" + strings.TrimPrefix(e.srv.URL, "http") + path }

// client is a test peer on a WebSocket, with a helper to send and read frames.
type client struct {
	t *testing.T
	c *websocket.Conn
}

func (e *env) dial(t *testing.T, path string, header http.Header) (*client, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, e.ws(path), &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return nil, resp, err
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return &client{t, c}, resp, nil
}

func (c *client) send(f Frame) {
	c.t.Helper()
	if f.V == 0 {
		f.V = Version
	}
	b, _ := json.Marshal(f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := c.c.Write(ctx, websocket.MessageText, b); e != nil {
		c.t.Fatalf("write: %v", e)
	}
}

// recv reads the next frame, skipping pings.
func (c *client) recv() Frame {
	c.t.Helper()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, data, e := c.c.Read(ctx)
		cancel()
		if e != nil {
			c.t.Fatalf("read: %v", e)
		}
		var f Frame
		if e := json.Unmarshal(data, &f); e != nil {
			c.t.Fatalf("bad frame %s", data)
		}
		if f.T == TypePing {
			continue
		}
		return f
	}
}

func hello(id, secret string, resume ...Resume) Frame {
	h := Hello{ID: id, Secret: secret, Resume: resume}
	h.Versions.Min, h.Versions.Max = 1, 1
	return Frame{T: TypeHello, Body: body(h)}
}

func bearerHeader(tok string) http.Header { return http.Header{"Authorization": {"Bearer " + tok}} }

// enrolled makes a worker with a known secret.
func (e *env) enrolled(t *testing.T) (id, secret string) {
	t.Helper()
	secret = "s3cret"
	e.dir.mu.Lock()
	e.dir.workers["wk_test"] = store.Worker{ID: "wk_test", Label: "build"}
	e.dir.secrets["wk_test"] = store.Hash(secret)
	e.dir.mu.Unlock()
	return "wk_test", secret
}

func (e *env) workerOnline(t *testing.T) *client {
	t.Helper()
	id, secret := e.enrolled(t)
	w, _, err := e.dial(t, "/v1/link/worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	w.send(hello(id, secret))
	if f := w.recv(); f.T != TypeWelcome {
		t.Fatalf("worker got %s: %s", f.T, f.Body)
	}
	return w
}

func TestEnrollmentTurnsATokenIntoAWorkerOnce(t *testing.T) {
	e := newEnv(t)
	post := func(token, hash string) (int, map[string]any) {
		b, _ := json.Marshal(map[string]string{"token": token, "secret_hash": hash})
		resp, err := http.Post(e.srv.URL+"/v1/link/enroll", "application/json", strings.NewReader(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	hash := store.Hash("my-secret")
	if status, _ := post("ew_wrong", hash); status != 403 {
		t.Fatalf("a wrong token is refused, got %d", status)
	}
	if status, _ := post("ew_good", "nothex"); status != 400 {
		t.Fatalf("a malformed hash is refused, got %d", status)
	}
	status, out := post("ew_good", hash)
	if status != 200 || out["worker_id"] != "wk_test" || out["label"] != "build" {
		t.Fatalf("enrolled: %d %v", status, out)
	}
	if status, _ := post("ew_good", hash); status != 403 {
		t.Fatalf("a token works once, got %d", status)
	}
	if !e.dir.auditHas("worker.enroll") {
		t.Fatal("enrollment is audited")
	}
}

func TestAWorkerWithAWrongSecretOrFromABrowserIsRefused(t *testing.T) {
	e := newEnv(t)
	id, _ := e.enrolled(t)

	w, _, err := e.dial(t, "/v1/link/worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	w.send(hello(id, "wrong"))
	f := w.recv()
	if f.T != TypeError || !strings.Contains(string(f.Body), CodeUnauthorized) {
		t.Fatalf("got %s %s", f.T, f.Body)
	}

	if _, resp, err := e.dial(t, "/v1/link/worker", http.Header{"Origin": {"https://evil.example"}}); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("a browser origin must be refused before the upgrade: %v %v", err, resp)
	}

	// The first frame must be a hello that speaks a version we speak.
	w2, _, _ := e.dial(t, "/v1/link/worker", nil)
	bad := Hello{ID: id, Secret: "s3cret"}
	bad.Versions.Min, bad.Versions.Max = 9, 9
	w2.send(Frame{T: TypeHello, Body: body(bad)})
	if f := w2.recv(); f.T != TypeError || !strings.Contains(string(f.Body), CodeVersion) {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
}

func TestOnlyAPersonWhoMayDriveCanConnect(t *testing.T) {
	e := newEnv(t)
	id, _ := e.enrolled(t)
	path := "/v1/link/control?worker=" + id
	check := func(header http.Header, want int) {
		t.Helper()
		_, resp, err := e.dial(t, path, header)
		if err == nil || resp == nil || resp.StatusCode != want {
			t.Fatalf("want HTTP %d, got %v %v", want, resp, err)
		}
	}
	check(nil, 401)
	check(bearerHeader("tok-nobody"), 401)
	check(bearerHeader("tok-bob"), 403) // a valid person with no grant
	if !e.dir.auditHas("u_bob link.refused") {
		t.Fatal("a refusal is audited")
	}
	if _, resp, err := e.dial(t, "/v1/link/control?worker=wk_nope", bearerHeader("tok-alice")); err == nil || resp.StatusCode != 404 {
		t.Fatalf("an unknown worker is 404: %v %v", resp, err)
	}
}

func TestAPersonSeesOnlyTheWorkersTheyMayDrive(t *testing.T) {
	e := newEnv(t)
	e.workerOnline(t)
	revoked := time.Now()
	e.dir.mu.Lock()
	e.dir.workers["wk_gone"] = store.Worker{ID: "wk_gone", Label: "old", RevokedAt: &revoked}
	e.dir.mu.Unlock()
	list := func(tok string) (int, []drivableWorker) {
		t.Helper()
		req, _ := http.NewRequest("GET", e.srv.URL+"/v1/link/workers", nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct{ Workers []drivableWorker }
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Workers
	}
	if code, _ := list(""); code != 401 {
		t.Fatalf("no token: HTTP %d", code)
	}
	if code, got := list("tok-alice"); code != 200 || len(got) != 1 || got[0] != (drivableWorker{ID: "wk_test", Label: "build", Online: true}) {
		t.Fatalf("alice may drive the live worker and not the revoked one: %d %+v", code, got)
	}
	if code, got := list("tok-bob"); code != 200 || len(got) != 0 {
		t.Fatalf("bob has no grant: %d %+v", code, got)
	}
}

func TestAPersonDrivesAWorkerThroughTheRelay(t *testing.T) {
	e := newEnv(t)
	w := e.workerOnline(t)
	e.dir.mu.Lock()
	e.dir.codex = store.CodexPolicy{Version: store.CodexPolicyVersion, Sandbox: "read-only", Approvals: "on-request", WebSearch: "disabled"}
	e.dir.mu.Unlock()
	c, _, err := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	if err != nil {
		t.Fatal(err)
	}
	c.send(hello("", ""))
	wel := c.recv()
	if wel.T != TypeWelcome || !strings.Contains(string(wel.Body), `"online":true`) {
		t.Fatalf("welcome: %+v %s", wel.T, wel.Body)
	}

	// Open a session: the person is told its id, the worker is told who is asking.
	c.send(Frame{T: TypeOpen, ID: "o1", Body: json.RawMessage(`{"cwd":"/srv/build"}`)})
	opened := c.recv()
	if opened.T != TypeWelcome || opened.S == "" || opened.ID != "o1" {
		t.Fatalf("open answered with %+v", opened)
	}
	sid := opened.S
	open := w.recv()
	if open.T != TypeOpen || open.S != sid || open.ID != "o1" {
		t.Fatalf("worker should be told: %+v", open)
	}
	var ob struct {
		Person struct{ ID, Email string }
		Params struct{ Cwd string }
		Codex  store.CodexPolicy
	}
	_ = json.Unmarshal(open.Body, &ob)
	if ob.Person.ID != "u_alice" || ob.Person.Email != "alice@example.test" || ob.Params.Cwd != "/srv/build" ||
		ob.Codex.Sandbox != "read-only" || ob.Codex.Approvals != "on-request" {
		t.Fatalf("open body: %s", open.Body)
	}
	w.send(Frame{T: TypeResponse, S: sid, N: 1, ID: "o1", Body: json.RawMessage(`{"result":{"connectionId":1}}`)})
	if f := c.recv(); f.T != TypeResponse || f.ID != "o1" || f.N != 1 {
		t.Fatalf("person got %+v", f)
	}

	// A request goes down, a notification and a question come back, and the answer goes down.
	c.send(Frame{T: TypeRequest, S: sid, N: 1, A: 1, ID: "r1", Body: json.RawMessage(`{"method":"thread/start","params":{}}`)})
	if f := w.recv(); f.T != TypeRequest || f.N != 1 || f.ID != "r1" || !strings.Contains(string(f.Body), "thread/start") {
		t.Fatalf("worker got %+v", f)
	}
	w.send(Frame{T: TypeEvent, S: sid, N: 2, A: 1, Body: json.RawMessage(`{"method":"turn/started","params":{}}`)})
	if f := c.recv(); f.T != TypeEvent || f.N != 2 {
		t.Fatalf("person got %+v", f)
	}
	w.send(Frame{T: TypeQuestion, S: sid, N: 3, Body: json.RawMessage(`{"id":7,"method":"item/commandExecution/requestApproval"}`)})
	if f := c.recv(); f.T != TypeQuestion || f.N != 3 {
		t.Fatalf("person got %+v", f)
	}
	c.send(Frame{T: TypeAnswer, S: sid, N: 2, A: 3, Body: json.RawMessage(`{"id":7,"decision":"accept"}`)})
	if f := w.recv(); f.T != TypeAnswer || f.N != 2 {
		t.Fatalf("worker got %+v", f)
	}

	// Closing ends the session and it is recorded.
	c.send(Frame{T: TypeClose, S: sid, N: 3})
	if f := w.recv(); f.T != TypeClose {
		t.Fatalf("worker got %+v", f)
	}
	// The worker sees the person's close before the hub calls its Ended hook, which starts the recording task,
	// so Wait alone can return before that task exists. Wait for the task's last write instead.
	for deadline := time.Now().Add(5 * time.Second); !e.dir.auditHas("u_alice link.close"); {
		if time.Now().After(deadline) {
			t.Fatal("the session end was not recorded within 5 seconds")
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.dir.mu.Lock()
	reason, known := e.dir.sessions[sid]
	e.dir.mu.Unlock()
	if !known || reason != "closed by the person" {
		t.Fatalf("session record: %q (known %v)", reason, known)
	}
	if !e.dir.auditHas("u_alice link.open") || !e.dir.auditHas("u_alice link.close") {
		t.Fatalf("audits: %v", e.dir.audits)
	}
}

func TestASessionTokenWorksWhileItsSessionIsOpen(t *testing.T) {
	e := newEnv(t)
	w := e.workerOnline(t)
	c, _, _ := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	sid := c.recv().S
	var open struct{ Token string }
	if err := json.Unmarshal(w.recv().Body, &open); err != nil || !strings.HasPrefix(open.Token, store.SessionTokenPrefix) {
		t.Fatalf("the worker is given a session token: %q %v", open.Token, err)
	}
	who, worker, ok := e.h.SessionPrincipal(open.Token)
	if !ok || who.ID != "u_alice" || worker != "wk_test" {
		t.Fatalf("the token names the person and the worker: %+v %q %v", who, worker, ok)
	}
	if _, _, ok := e.h.SessionPrincipal(open.Token + "x"); ok {
		t.Fatal("only the token itself works")
	}

	c.send(Frame{T: TypeClose, S: sid, N: 1, Body: json.RawMessage(`{"reason":"done"}`)})
	w.recv()
	if _, _, ok := e.h.SessionPrincipal(open.Token); ok {
		t.Fatal("the token stops working when its session ends")
	}
}

func TestAnOpenThatFailsLeavesNoToken(t *testing.T) {
	e := newEnv(t)
	e.enrolled(t) // enrolled, not connected
	c, _, _ := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	if f := c.recv(); f.T != TypeError {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
	e.h.mu.Lock()
	left := len(e.h.tokens)
	e.h.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d tokens left after a failed open", left)
	}
}

func TestASessionWithoutACodexPolicyIsNotOpened(t *testing.T) {
	e := newEnv(t)
	w := e.workerOnline(t)
	e.dir.mu.Lock()
	e.dir.codexErr = errors.New("Ask your Queen administrator to publish the Drones Policy.")
	e.dir.mu.Unlock()
	c, _, err := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	if err != nil {
		t.Fatal(err)
	}
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	if f := c.recv(); f.T != TypeError || f.ID != "o1" || !strings.Contains(string(f.Body), "publish the Drones Policy") {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
	// The worker is never asked to open it: the next thing it hears is the ping it asks for.
	w.send(Frame{T: TypePing})
	if f := w.recv(); f.T != TypePong {
		t.Fatalf("the worker heard %s %s", f.T, f.Body)
	}
}

func TestOpeningOnAnOfflineWorkerSaysSo(t *testing.T) {
	e := newEnv(t)
	e.enrolled(t)
	c, _, err := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	if err != nil {
		t.Fatal(err)
	}
	c.send(hello("", ""))
	if wel := c.recv(); !strings.Contains(string(wel.Body), `"online":false`) {
		t.Fatalf("the welcome says the worker is offline: %s", wel.Body)
	}
	c.send(Frame{T: TypeOpen, ID: "o1"})
	if f := c.recv(); f.T != TypeError || !strings.Contains(string(f.Body), CodeOffline) || f.ID != "o1" {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
}

func TestAControllerThatDroppedComesBackAndGetsWhatItMissed(t *testing.T) {
	e := newEnv(t)
	w := e.workerOnline(t)
	c, _, _ := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	sid := c.recv().S
	w.recv()
	w.send(Frame{T: TypeResponse, S: sid, N: 1, ID: "o1", Body: json.RawMessage(`{}`)})
	c.recv()

	// The person's connection drops; the worker keeps talking.
	_ = c.c.CloseNow()
	time.Sleep(50 * time.Millisecond)
	w.send(Frame{T: TypeEvent, S: sid, N: 2, Body: json.RawMessage(`{"method":"item/agentMessage/delta","params":{}}`)})
	w.send(Frame{T: TypeEvent, S: sid, N: 3, Body: json.RawMessage(`{"method":"turn/completed","params":{}}`)})
	time.Sleep(50 * time.Millisecond)

	back, _, err := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	if err != nil {
		t.Fatal(err)
	}
	back.send(hello("", "", Resume{S: sid, A: 1}))
	wel := back.recv()
	if wel.T != TypeWelcome || !strings.Contains(string(wel.Body), sid) {
		t.Fatalf("welcome: %s", wel.Body)
	}
	for _, n := range []uint64{2, 3} {
		if f := back.recv(); f.T != TypeEvent || f.N != n {
			t.Fatalf("expected replayed frame %d, got %+v", n, f)
		}
	}

	// Someone else cannot pick the session up.
	e.dir.mu.Lock()
	e.dir.drive["u_bob"] = true
	e.dir.mu.Unlock()
	other, _, err := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-bob"))
	if err != nil {
		t.Fatal(err)
	}
	other.send(hello("", "", Resume{S: sid}))
	if wel := other.recv(); !strings.Contains(string(wel.Body), `"gone":true`) {
		t.Fatalf("someone else's session is reported gone: %s", wel.Body)
	}
}

func TestWithdrawingAccessEndsTheSessionsAtTheNextRequest(t *testing.T) {
	e := newEnv(t)
	w := e.workerOnline(t)
	c, _, _ := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	sid := c.recv().S
	w.recv()

	e.dir.mu.Lock()
	e.dir.drive["u_alice"] = false
	e.dir.mu.Unlock()
	time.Sleep(AccessRecheck + 100*time.Millisecond)
	c.send(Frame{T: TypeRequest, S: sid, N: 1, ID: "r1"})
	// The person is told the session ended and why, and then that they may not ask any more.
	if f := c.recv(); f.T != TypeClose || !strings.Contains(string(f.Body), "access withdrawn") {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
	if f := c.recv(); f.T != TypeError || !strings.Contains(string(f.Body), CodeForbidden) {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
	if got := w.recv(); got.T != TypeClose || !strings.Contains(string(got.Body), "access withdrawn") {
		t.Fatalf("the worker is told the session ended: %+v %s", got.T, got.Body)
	}
}

// openedUnder opens a session with the fake directory giving `policy`, and returns the connections and its id.
func openedUnder(t *testing.T, e *env, policy store.CodexPolicy) (c, w *client, sid string) {
	t.Helper()
	w = e.workerOnline(t)
	e.dir.mu.Lock()
	e.dir.codex = policy
	e.dir.mu.Unlock()
	c, _, _ = e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	sid = c.recv().S
	w.recv()
	return c, w, sid
}

func readOnlyPolicy() store.CodexPolicy {
	return store.CodexPolicy{Version: store.CodexPolicyVersion, Sandbox: "read-only", Approvals: "on-request", WebSearch: "disabled"}
}

func TestASessionEndsWhenThePersonsPolicyChanges(t *testing.T) {
	e := newEnv(t)
	c, w, sid := openedUnder(t, e, readOnlyPolicy())

	changed := readOnlyPolicy()
	changed.Instructions = "Published again."
	e.dir.mu.Lock()
	e.dir.codex = changed
	e.dir.mu.Unlock()
	time.Sleep(AccessRecheck + 100*time.Millisecond)
	c.send(Frame{T: TypeRequest, S: sid, N: 1, ID: "r1"})
	if f := c.recv(); f.T != TypeClose || !strings.Contains(string(f.Body), "policy changed") {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
	if f := c.recv(); f.T != TypeError || !strings.Contains(string(f.Body), CodeNoSession) {
		t.Fatalf("the request is not delivered: %s %s", f.T, f.Body)
	}
	if got := w.recv(); got.T != TypeClose || !strings.Contains(string(got.Body), "policy changed") {
		t.Fatalf("the worker is told the session ended: %+v %s", got.T, got.Body)
	}
	if !e.dir.auditHas("u_alice link.policy_changed worker:wk_test session:" + sid) {
		t.Fatal("the end is audited")
	}
	// Opening again works, under the new policy.
	c.send(Frame{T: TypeOpen, ID: "o2"})
	if f := c.recv(); f.T != TypeWelcome || f.S == "" {
		t.Fatalf("reopen: %s %s", f.T, f.Body)
	}
	if open := w.recv(); !strings.Contains(string(open.Body), "Published again.") {
		t.Fatalf("the worker is told the new policy: %s", open.Body)
	}
}

func TestPublishingEndsSessionsUnderTheOldPolicyAtOnce(t *testing.T) {
	e := newEnv(t)
	c, w, sid := openedUnder(t, e, readOnlyPolicy())

	// A publish that leaves the person's policy as it was ends nothing.
	e.h.RecheckPolicies()
	e.h.Wait()
	c.send(Frame{T: TypeRequest, S: sid, N: 1, ID: "r1", Body: json.RawMessage(`{"method":"model/list"}`)})
	if got := w.recv(); got.T != TypeRequest || got.ID != "r1" {
		t.Fatalf("the session still runs: %+v %s", got.T, got.Body)
	}

	// One that changes it ends the session at once, before the person sends anything or AccessRecheck passes.
	changed := readOnlyPolicy()
	changed.Instructions = "Published again."
	e.dir.mu.Lock()
	e.dir.codex = changed
	e.dir.mu.Unlock()
	e.h.RecheckPolicies()
	if f := c.recv(); f.T != TypeClose || f.S != sid || !strings.Contains(string(f.Body), "policy changed") {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
	if got := w.recv(); got.T != TypeClose || !strings.Contains(string(got.Body), "policy changed") {
		t.Fatalf("the worker is told the session ended: %+v %s", got.T, got.Body)
	}
}

func TestASessionEndsWhenThePersonNoLongerHasAPolicyButNotWhenTheLookupFails(t *testing.T) {
	e := newEnv(t)
	c, w, sid := openedUnder(t, e, readOnlyPolicy())

	e.dir.mu.Lock()
	e.dir.codexErr = errors.New("database unavailable")
	e.dir.mu.Unlock()
	time.Sleep(AccessRecheck + 100*time.Millisecond)
	c.send(Frame{T: TypeRequest, S: sid, N: 1, ID: "r1", Body: json.RawMessage(`{"method":"model/list"}`)})
	if got := w.recv(); got.T != TypeRequest || got.ID != "r1" {
		t.Fatalf("a failed lookup leaves the session running: %+v %s", got.T, got.Body)
	}

	e.dir.mu.Lock()
	e.dir.codexErr = store.NoCodexPolicy{Reason: "Ask your Queen administrator to publish the Drones Policy."}
	e.dir.mu.Unlock()
	time.Sleep(AccessRecheck + 100*time.Millisecond)
	c.send(Frame{T: TypeRequest, S: sid, N: 2, ID: "r2"})
	if f := c.recv(); f.T != TypeClose || !strings.Contains(string(f.Body), "no longer have a Drones policy") {
		t.Fatalf("got %s %s", f.T, f.Body)
	}
}

func TestAWorkerThatReconnectsKeepsItsSessions(t *testing.T) {
	e := newEnv(t)
	w := e.workerOnline(t)
	c, _, _ := e.dial(t, "/v1/link/control?worker=wk_test", bearerHeader("tok-alice"))
	c.send(hello("", ""))
	c.recv()
	c.send(Frame{T: TypeOpen, ID: "o1"})
	sid := c.recv().S
	w.recv()
	w.send(Frame{T: TypeResponse, S: sid, N: 1, ID: "o1", Body: json.RawMessage(`{}`)})
	c.recv()

	_ = w.c.CloseNow()
	if f := c.recv(); f.T != TypeEvent || !strings.Contains(string(f.Body), "worker/offline") {
		t.Fatalf("the person hears the worker went away: %+v %s", f.T, f.Body)
	}
	c.send(Frame{T: TypeRequest, S: sid, N: 1, ID: "r1", Body: json.RawMessage(`{"method":"thread/list"}`)})

	id, secret := "wk_test", "s3cret"
	w2, _, err := e.dial(t, "/v1/link/worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	w2.send(hello(id, secret, Resume{S: sid, A: 0}))
	wel := w2.recv()
	if wel.T != TypeWelcome || !strings.Contains(string(wel.Body), `"received":1`) {
		t.Fatalf("welcome should say queen has frame 1 from the worker: %s", wel.Body)
	}
	if f := w2.recv(); f.T != TypeRequest || f.ID != "r1" {
		t.Fatalf("the request sent while it was away is delivered: %+v", f)
	}
}
