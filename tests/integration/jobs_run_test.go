package integration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"ant-queen/internal/link"
	"ant-queen/internal/store"
)

// "Run now" starts a run of a job as its owner: queen opens a session on the worker under the owner's policy made
// to run unattended, starts the thread in the job's folder and the turn with its prompt, and records the turn's
// answer (docs/worker-jobs.md, slice 2).
func TestRunNowRunsAJobOnTheWorkerAsItsOwner(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	ctx := context.Background()
	s := f.rt.Store
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	publishDronesPolicy(t, s, workspacePolicy())
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := s.GrantAccess(ctx, "group", "llm-users", &wk.ID, nil, nil, ""); e != nil {
		t.Fatal(e)
	}
	// The owner signs in once (a bearer call makes their row); their groups are those of their last browser sign-in.
	person := m.sign(t, map[string]any{"sub": "pat", "email": "pat@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	if status, b, _ := f.call("GET", "/v1/link/workers", person, "", false); status != 200 {
		t.Fatalf("sign in: %d %s", status, b)
	}
	var owner string
	if e := s.DB.QueryRow(ctx, `SELECT id FROM users WHERE subject='pat'`).Scan(&owner); e != nil {
		t.Fatal(e)
	}
	if e := s.SaveClaims(ctx, owner, []byte(`{"groups":["llm-users"]}`)); e != nil {
		t.Fatal(e)
	}
	job, e := s.CreateJob(ctx, store.Job{Name: "Report", WorkerID: wk.ID, OwnerID: owner, Trigger: store.JobOnWebhook,
		Prompt: "Summarise the build.", Folder: "/srv/build"}, time.Now())
	if e != nil {
		t.Fatal(e)
	}

	// Nobody else may start it, and the worker is offline at first.
	other := m.sign(t, map[string]any{"sub": "sam", "email": "sam@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	if status, _, _ := f.call("POST", "/v1/jobs/"+job.ID+"/run", other, "", false); status != 404 {
		t.Fatalf("someone else's job: %d", status)
	}
	if status, b, _ := f.call("POST", "/v1/jobs/"+job.ID+"/run", person, "", false); status != 202 {
		t.Fatalf("run now: %d %s", status, b)
	}
	if run := lastRun(t, s, job.ID); run.Status != "worker_offline" {
		t.Fatalf("offline worker: %+v", run)
	}

	wsURL := "ws" + strings.TrimPrefix(f.server.URL, "http")
	w, _, e := websocket.Dial(ctx, wsURL+"/v1/link/worker", nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = w.CloseNow() })
	send := func(fr link.Frame, body string) {
		t.Helper()
		fr.V, fr.Body = link.Version, json.RawMessage(body)
		b, _ := json.Marshal(fr)
		if e := w.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func() link.Frame {
		t.Helper()
		for {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, data, e := w.Read(rctx)
			cancel()
			if e != nil {
				t.Fatalf("read: %v", e)
			}
			var fr link.Frame
			_ = json.Unmarshal(data, &fr)
			if fr.T != link.TypePing {
				return fr
			}
		}
	}
	send(link.Frame{T: link.TypeHello}, `{"versions":{"min":1,"max":1},"id":"`+wk.ID+`","secret":"the-secret"}`)
	recv()

	if status, b, _ := f.call("POST", "/v1/jobs/"+job.ID+"/run", person, "", false); status != 202 {
		t.Fatalf("run now: %d %s", status, b)
	}
	open := recv()
	var opened struct {
		Person struct{ ID string }
		Codex  store.CodexPolicy
		Token  string
	}
	if e := json.Unmarshal(open.Body, &opened); e != nil || open.T != link.TypeOpen || opened.Person.ID != owner || !strings.HasPrefix(opened.Token, "ws_") {
		t.Fatalf("open: %s %s", open.T, open.Body)
	}
	if opened.Codex.Approvals != "never" || opened.Codex.Sandbox != "workspace-write" || !strings.Contains(string(open.Body), `"prefix":["rm","-rf"]`) {
		t.Fatalf("the run's policy never asks, works in the workspace and may not delete: %s", open.Body)
	}
	sid := open.S
	send(link.Frame{T: link.TypeResponse, S: sid, N: 1, ID: open.ID}, `{"result":{"engine":"codex"}}`)
	thread := recv()
	if thread.T != link.TypeRequest || !strings.Contains(string(thread.Body), `"method":"thread/start"`) || !strings.Contains(string(thread.Body), `"cwd":"/srv/build"`) {
		t.Fatalf("thread/start: %s %s", thread.T, thread.Body)
	}
	send(link.Frame{T: link.TypeResponse, S: sid, N: 2, ID: thread.ID}, `{"result":{"thread":{"id":"th_1"}}}`)
	turn := recv()
	if !strings.Contains(string(turn.Body), `"method":"turn/start"`) || !strings.Contains(string(turn.Body), `"text":"Summarise the build."`) ||
		!strings.Contains(string(turn.Body), `"threadId":"th_1"`) {
		t.Fatalf("turn/start: %s", turn.Body)
	}
	send(link.Frame{T: link.TypeResponse, S: sid, N: 3, ID: turn.ID}, `{"result":{"turn":{"id":"tu_1","status":"inProgress"}}}`)
	send(link.Frame{T: link.TypeEvent, S: sid, N: 4}, `{"method":"item/agentMessage/delta","params":{"itemId":"m1","delta":"All green."}}`)
	send(link.Frame{T: link.TypeEvent, S: sid, N: 5}, `{"method":"turn/completed","params":{"turn":{"id":"tu_1","status":"completed"}}}`)
	if closed := recv(); closed.T != link.TypeClose || closed.S != sid {
		t.Fatalf("the run closes its session: %s %s", closed.T, closed.Body)
	}
	run := lastRun(t, s, job.ID)
	if run.Status != "completed" || run.Answer != "All green." || run.ThreadID != "th_1" {
		t.Fatalf("recorded run: %+v", run)
	}
}

// lastRun waits for the latest run of a job to end and returns it.
func lastRun(t *testing.T, s *store.Store, jobID string) store.JobRun {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		runs, e := s.JobRuns(context.Background(), jobID, 1)
		if e != nil {
			t.Fatal(e)
		}
		if len(runs) == 1 && runs[0].Status != store.JobRunRunning {
			return runs[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run did not end: %+v", runs)
		}
	}
}

// A run while another is going is recorded as skipped, and runs left going by a restart are interrupted.
func TestJobRunsOneAtATimeAndARestartInterruptsThem(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store
	owner, _ := s.UpsertSSOUser(ctx, "https://idp.test", "olivia", "o@example.test", "viewer", false, false, true)
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, _ := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	job, e := s.CreateJob(ctx, store.Job{Name: "x", WorkerID: wk.ID, OwnerID: owner.ID, Trigger: store.JobOnWebhook, Prompt: "x"}, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	first, started, e := s.StartJobRun(ctx, job.ID, "manual", "")
	if e != nil || !started || first.Status != "running" {
		t.Fatalf("first: %+v %v %v", first, started, e)
	}
	second, started, e := s.StartJobRun(ctx, job.ID, "schedule", "")
	if e != nil || started || second.Status != "skipped" || second.EndedAt == nil {
		t.Fatalf("second: %+v %v %v", second, started, e)
	}
	if n, e := s.InterruptJobRuns(ctx); e != nil || n != 1 {
		t.Fatalf("interrupted %d %v", n, e)
	}
	runs, _ := s.JobRuns(ctx, job.ID, 10)
	if len(runs) != 2 || runs[1].Status != "interrupted" && runs[0].Status != "interrupted" {
		t.Fatalf("runs: %+v", runs)
	}
	if third, started, _ := s.StartJobRun(ctx, job.ID, "manual", ""); !started || third.Status != "running" {
		t.Fatal("after the restart a run can start again")
	}
}
