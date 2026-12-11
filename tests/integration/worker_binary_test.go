package integration

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"ant-queen/internal/link"
)

// TestMain also serves as the Worker test's Codex app-server subprocess.
func TestMain(m *testing.M) {
	// The worker starts Codex as `app-server --stdio`, followed by the policy's `-c key=value` overrides.
	if len(os.Args) >= 3 && os.Args[1] == "app-server" && os.Args[2] == "--stdio" && os.Getenv("ANT_TEST_CODEX_ADDR_FILE") != "" {
		runTestAppServer()
		return
	}
	os.Exit(m.Run())
}

func runTestAppServer() {
	// A worker's Codex calls queen with its session's token; without one it has nothing to call queen with.
	if !strings.HasPrefix(os.Getenv("ANT_SESSION_TOKEN"), "ws_") {
		return
	}
	// This listener lives as long as the fake Codex process does.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	defer listener.Close()
	if err := os.WriteFile(os.Getenv("ANT_TEST_CODEX_ADDR_FILE"), []byte(listener.Addr().String()), 0600); err != nil {
		return
	}
	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for {
		var request struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Sandbox        string
				ApprovalPolicy string
				Cwd            string
			}
		}
		if decoder.Decode(&request) != nil {
			return
		}
		var result json.RawMessage
		switch request.Method {
		case "initialize":
			result = json.RawMessage(`{"userAgent":"test-app-server/1"}`)
		case "configRequirements/read":
			result = json.RawMessage(`{"requirements":null}`)
		case "thread/start":
			// Opens the thread under what the worker told it, in the folder it runs in when none is named, as Codex
			// does, and says so.
			sandbox := map[string]string{"read-only": "readOnly", "workspace-write": "workspaceWrite"}[request.Params.Sandbox]
			cwd := request.Params.Cwd
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			result, _ = json.Marshal(map[string]any{
				"cwd":            cwd,
				"thread":         map[string]string{"id": "test-thread"},
				"sandbox":        map[string]any{"type": sandbox, "networkAccess": false},
				"approvalPolicy": request.Params.ApprovalPolicy,
			})
		case "turn/start":
			result = json.RawMessage(`{"turn":{"id":"test-turn","status":"inProgress"}}`)
		default:
			continue
		}
		if encoder.Encode(map[string]any{"id": request.ID, "result": result}) != nil {
			return
		}
		if request.Method == "turn/start" {
			for _, event := range []string{
				`{"method":"item/agentMessage/delta","params":{"threadId":"test-thread","turnId":"test-turn","itemId":"message","delta":"Hello!"}}`,
				`{"method":"turn/completed","params":{"threadId":"test-thread","turn":{"id":"test-turn","status":"completed"}}}`,
			} {
				if encoder.Encode(json.RawMessage(event)) != nil {
					return
				}
			}
		}
	}
}

// The real ant-worker enrolls, connects through Queen, and relays a Codex turn.
// Set ANT_WORKER_BIN to a built ant-worker to run it.
func TestTheRealWorkerEnrollsConnectsAndAnswers(t *testing.T) {
	bin := os.Getenv("ANT_WORKER_BIN")
	if bin == "" {
		t.Skip("set ANT_WORKER_BIN to the ant-worker binary")
	}
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store

	people := testPeople{"tok-alice": {ID: "u_alice", Email: "alice@corp.test", Groups: []string{"builders"}}}
	lk := link.New(s, people)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/link/enroll", lk.Enroll)
	mux.HandleFunc("GET /v1/link/worker", lk.Worker)
	mux.HandleFunc("GET /v1/link/control", lk.Control)
	// The worker asks for the person's models with the session's token; this stands in for the gateway, which
	// accepts only a token of a session still open (tests TestAWorkerSessionCallsQueenAsThePerson).
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		who, _, ok := lk.SessionPrincipal(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if !ok || who.ID != "u_alice" {
			http.Error(w, "not a session token", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fast","object":"model"}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// Sessions on a worker run under the person's Drones policy.
	publishDronesPolicy(t, s, workspacePolicy())
	token, _, e := s.CreateEnrollment(ctx, "build", nil, "", 0)
	if e != nil {
		t.Fatal(e)
	}
	label := "build"
	if _, e := s.GrantAccess(ctx, "group", "builders", nil, &label, nil, ""); e != nil {
		t.Fatal(e)
	}

	home := t.TempDir()
	if out, e := exec.Command(bin, "--home", home, "enroll", "--server", srv.URL, "--token", token).CombinedOutput(); e != nil {
		t.Fatalf("enroll: %v\n%s", e, out)
	}
	fakeCodex, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	catalog := filepath.Join(home, "models.json")
	if e := os.WriteFile(catalog, []byte(`{"models":[{"slug":"base","apply_patch_tool_type":"freeform"}]}`), 0600); e != nil {
		t.Fatal(e)
	}
	folder := filepath.Join(t.TempDir(), "build")
	run := exec.Command(bin, "--home", home, "--codex", fakeCodex, "--catalog", catalog, "--folder", folder, "run")
	codexAddrFile := filepath.Join(home, "test-codex-address")
	run.Env = append(os.Environ(), "ANT_TEST_CODEX_ADDR_FILE="+codexAddrFile)
	if e := run.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = run.Process.Kill(); _ = run.Wait() })

	workers, e := s.Workers(ctx)
	if e != nil || len(workers) != 1 {
		t.Fatalf("workers: %v %v", workers, e)
	}
	wid := workers[0].ID
	for deadline := time.Now().Add(10 * time.Second); !lk.Hub.Online(wid); {
		if time.Now().After(deadline) {
			t.Fatal("the worker never connected")
		}
		time.Sleep(100 * time.Millisecond)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	c, _, e := websocket.Dial(ctx, wsURL+"/v1/link/control?worker="+wid, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer tok-alice"}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	send := func(fr link.Frame) {
		t.Helper()
		fr.V = link.Version
		b, _ := json.Marshal(fr)
		if e := c.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func() link.Frame {
		t.Helper()
		for {
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, data, e := c.Read(rctx)
			cancel()
			if e != nil {
				t.Fatalf("read: %v", e)
			}
			var fr link.Frame
			if e := json.Unmarshal(data, &fr); e != nil {
				t.Fatal(e)
			}
			if fr.T != link.TypePing {
				return fr
			}
		}
	}
	send(link.Frame{T: link.TypeHello, Body: json.RawMessage(`{"versions":{"min":1,"max":1}}`)})
	if fr := recv(); fr.T != link.TypeWelcome {
		t.Fatalf("welcome: %s %s", fr.T, fr.Body)
	}
	send(link.Frame{T: link.TypeOpen, ID: "o1"})
	open := recv()
	if open.T != link.TypeWelcome || open.ID != "o1" || open.S == "" {
		t.Fatalf("session opened: %+v", open)
	}
	sid := open.S
	opened := recv()
	var opening struct {
		Result struct {
			Engine string
			Server struct{ UserAgent string }
		}
	}
	if e := json.Unmarshal(opened.Body, &opening); e != nil ||
		opened.T != link.TypeResponse || opened.ID != "o1" ||
		opening.Result.Engine != "codex" || opening.Result.Server.UserAgent != "test-app-server/1" {
		t.Fatalf("the worker's answer to open: %+v %s", opened, opened.Body)
	}

	send(link.Frame{T: link.TypeRequest, S: sid, N: 1, ID: "r1",
		Body: json.RawMessage(`{"method":"thread/start","params":{}}`)})
	thread := recv()
	// The worker has no agent role, so the person's policy is locked on it: Codex is told read-only.
	if thread.T != link.TypeResponse || thread.ID != "r1" || !strings.Contains(string(thread.Body), `"id":"test-thread"`) ||
		!strings.Contains(string(thread.Body), `"type":"readOnly"`) {
		t.Fatalf("thread/start: %+v %s", thread, thread.Body)
	}
	// Opened without a folder, the thread works in the worker's own.
	var startedIn struct{ Result struct{ Cwd string } }
	if e := json.Unmarshal(thread.Body, &startedIn); e != nil || !sameFolder(startedIn.Result.Cwd, folder) {
		t.Fatalf("the thread works in %q, not the worker's folder %q (%v)", startedIn.Result.Cwd, folder, e)
	}
	send(link.Frame{T: link.TypeRequest, S: sid, N: 2, ID: "r2",
		Body: json.RawMessage(`{"method":"turn/start","params":{"threadId":"test-thread","input":[{"type":"text","text":"Say hello","text_elements":[]}]}}`)})
	var started, answered, completed bool
	for i := 0; i < 3; i++ {
		fr := recv()
		switch fr.T {
		case link.TypeResponse:
			started = fr.ID == "r2" && strings.Contains(string(fr.Body), `"id":"test-turn"`)
		case link.TypeEvent:
			var event struct {
				Method string
				Params struct {
					Delta string
					Turn  struct{ Status string }
				}
			}
			if e := json.Unmarshal(fr.Body, &event); e != nil {
				t.Fatal(e)
			}
			answered = answered || event.Method == "item/agentMessage/delta" && event.Params.Delta == "Hello!"
			completed = completed || event.Method == "turn/completed" && event.Params.Turn.Status == "completed"
		default:
			t.Fatalf("unexpected turn frame: %+v %s", fr, fr.Body)
		}
	}
	if !started || !answered || !completed {
		t.Fatalf("turn frames: started=%t answered=%t completed=%t", started, answered, completed)
	}
	codexAddr, e := os.ReadFile(codexAddrFile)
	if e != nil {
		t.Fatal(e)
	}
	conn, e := net.DialTimeout("tcp", string(codexAddr), time.Second)
	if e != nil {
		t.Fatalf("fake Codex should be running before close: %v", e)
	}
	_ = conn.Close()
	lk.Hub.CloseSession(sid, "test cleanup")
	if fr := recv(); fr.T != link.TypeClose || fr.S != sid {
		t.Fatalf("session closed: %+v", fr)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		conn, e := net.DialTimeout("tcp", string(codexAddr), time.Second)
		if e != nil {
			break
		}
		_ = conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("Queen closed the session, but the Worker did not stop Codex")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// sameFolder compares two paths as the file system names them (a temporary folder may be reached through a link,
// or in another case, on Windows).
func sameFolder(a, b string) bool {
	ia, ea := os.Stat(a)
	ib, eb := os.Stat(b)
	return ea == nil && eb == nil && os.SameFile(ia, ib)
}
