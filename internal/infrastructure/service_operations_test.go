package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// labMachine stands in for a GPU host with one service. It proves how Queen reacts to what
// a machine reports, not that any real machine reports it this way.
type labMachine struct {
	mu            sync.Mutex
	state         string
	pid           int
	gpus, others  []string
	revision      string
	starts, stops int
	lose          bool // the command runs, but its answer never arrives
	stubborn      bool // stop ends successfully without stopping anything
	dark          bool // the machine cannot be asked
}

func (m *labMachine) set(change func(*labMachine)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

func (m *labMachine) counts() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.starts, m.stops
}

func (m *labMachine) run(_ context.Context, _ Node, script string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.HasPrefix(script, "/opt/start") {
		m.starts++
		m.state, m.pid = "active", m.pid+1
	} else {
		m.stops++
		if !m.stubborn {
			m.state = "inactive"
		}
	}
	if m.lose {
		return context.DeadlineExceeded
	}
	return nil
}

func (m *labMachine) query(context.Context, Node, string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dark {
		return "", errNotSent
	}
	out := fmt.Sprintf("unit=queen-model@coding.service\nstate=%s\nrevision=%s\n", m.state, m.revision)
	pid := 0
	if m.state == "active" {
		pid = m.pid
		for _, gpu := range m.gpus {
			out += "gpu=" + gpu + "\n"
		}
	}
	for _, gpu := range m.others {
		out += "other_gpu=" + gpu + "\n"
	}
	return out + fmt.Sprintf("pid=%d\n", pid), nil
}

func labConfig(t *testing.T) (Config, *labMachine) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the journal needs POSIX file permissions")
	}
	t.Setenv("TEST_ENGINE_KEY", "engine-secret")
	engine := testEngine(t, "model", nil, func() string { return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n" })
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return Config{
		OperationJournalPath: filepath.Join(dir, "operations.json"),
		Nodes:                []Node{{ID: "gpu", EngineURL: engine.URL}},
		Replicas: []ReplicaConfig{{ID: "coding", Node: "gpu", Pool: "pool", APIKeyEnv: "TEST_ENGINE_KEY", Start: "/opt/start", Stop: "/opt/stop",
			Status: "/opt/status", Devices: []string{gpuA}, ModelRevision: "r7", LoadTimeout: 5}},
	}, &labMachine{state: "inactive", gpus: []string{gpuA}, revision: "r7"}
}

// labFleet runs a controller against the machine until the test ends or stop is called.
func labFleet(t *testing.T, c Config, m *labMachine) (f *Fleet, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f, err := NewFleet(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	f.run, f.query, f.checkEvery = m.run, m.query, 5*time.Millisecond
	go func() {
		for ctx.Err() == nil {
			for _, r := range f.replicas {
				f.poll(ctx, r)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return f, cancel
}

func ask(t *testing.T, f *Fleet, action string, request ReplicaRequest, want int) string {
	t.Helper()
	id, status, err := f.Request("coding", action, request)
	if status != want || (err != nil) != (want >= 400) {
		t.Fatalf("%s: %d %v, want %d", action, status, err, want)
	}
	return id
}

func waitOperation(t *testing.T, f *Fleet, id string, states ...string) Operation {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var op Operation
	for time.Now().Before(deadline) {
		op, _ = f.Operation(id)
		for _, state := range states {
			if op.State == state {
				return op
			}
		}
		time.Sleep(3 * time.Millisecond)
	}
	t.Fatalf("operation is %+v, want %v", op, states)
	return op
}

func labService(f *Fleet) ServiceCapability { return f.servicesByNode(time.Now())["gpu"][0] }

func TestSupervisedStartProvesPlacementBeforeTraffic(t *testing.T) {
	c, m := labConfig(t)
	f, _ := labFleet(t, c, m)
	ask(t, f, "resume", ReplicaRequest{}, 409) // an answering endpoint alone is not enough
	id := ask(t, f, "start", ReplicaRequest{Actor: "owner-1"}, 202)
	op := waitOperation(t, f, id, operationSucceeded, operationFailed)
	if op.State != operationSucceeded || op.Actor != "owner-1" || op.Report == nil || op.Report.PID != 1 || op.Report.GPUs[0] != gpuA {
		t.Fatalf("%+v", op)
	}
	if v := f.Views()[0]; v.State != "drained" {
		t.Fatalf("start opened traffic: %s", v.State)
	}
	if s := labService(f); s.Placement != "verified" || !s.Supervised || s.Operation.ID != id || s.Operation.Key != "" {
		t.Fatalf("%+v", s)
	}
	ask(t, f, "resume", ReplicaRequest{}, 200)
	if f.Views()[0].State != "active" {
		t.Fatal("verified service was not resumed")
	}
}

func TestWrongPlacementStaysDrained(t *testing.T) {
	for name, change := range map[string]func(*labMachine){
		"another GPU":      func(m *labMachine) { m.gpus = []string{gpuB} },
		"one GPU too many": func(m *labMachine) { m.gpus = []string{gpuA, gpuB} },
		"another revision": func(m *labMachine) { m.revision = "r6" },
	} {
		t.Run(name, func(t *testing.T) {
			c, m := labConfig(t)
			change(m)
			f, _ := labFleet(t, c, m)
			op := waitOperation(t, f, ask(t, f, "start", ReplicaRequest{}, 202), operationSucceeded, operationFailed)
			if op.State != operationFailed || op.Report == nil {
				t.Fatalf("%+v", op)
			}
			ask(t, f, "resume", ReplicaRequest{}, 409)
			if _, stops := m.counts(); stops != 0 {
				t.Fatal("Queen stopped a service nobody asked it to stop")
			}
		})
	}
	t.Run("not shown by the machine", func(t *testing.T) {
		c, m := labConfig(t)
		c.Replicas[0].LoadTimeout = 1
		m.gpus = nil
		f, _ := labFleet(t, c, m)
		op := waitOperation(t, f, ask(t, f, "start", ReplicaRequest{}, 202), operationSucceeded, operationFailed)
		if op.State != operationFailed || !strings.Contains(op.Message, "placement unverified") {
			t.Fatalf("%+v", op)
		}
		ask(t, f, "resume", ReplicaRequest{}, 409)
	})
}

func TestRepeatedAndConcurrentStartsSendOneCommand(t *testing.T) {
	c, m := labConfig(t)
	f, _ := labFleet(t, c, m)
	key := strings.Repeat("k", 20)
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i], _, _ = f.Request("coding", "start", ReplicaRequest{Key: key, Actor: "a"})
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("one intent became several operations: %v", ids)
		}
	}
	ask(t, f, "start", ReplicaRequest{Key: strings.Repeat("j", 20), Actor: "b"}, 409) // another browser
	waitOperation(t, f, ids[0], operationSucceeded)
	if again := ask(t, f, "start", ReplicaRequest{Key: key, Actor: "a"}, 202); again != ids[0] {
		t.Fatal("a late retry became a new operation")
	}
	ask(t, f, "stop", ReplicaRequest{Key: key, Actor: "a"}, 409)
	ask(t, f, "start", ReplicaRequest{Key: key, Actor: "b"}, 409)
	if starts, _ := m.counts(); starts != 1 {
		t.Fatalf("%d starts", starts)
	}
	// A service that already runs is adopted, not started twice.
	waitOperation(t, f, ask(t, f, "start", ReplicaRequest{}, 202), operationSucceeded)
	if starts, _ := m.counts(); starts != 1 {
		t.Fatalf("a running service was started again: %d", starts)
	}
}

func TestLostAnswerIsSettledByLookingNotRepeating(t *testing.T) {
	c, m := labConfig(t)
	m.lose = true
	f, _ := labFleet(t, c, m)
	id := ask(t, f, "start", ReplicaRequest{}, 202)
	waitOperation(t, f, id, operationUnknown)
	for _, action := range []string{"start", "stop", "restart", "resume"} {
		ask(t, f, action, ReplicaRequest{}, 409)
	}
	r := f.replicas[0]
	look := func() {
		time.Sleep(2 * time.Millisecond)
		if _, err := f.observeService(r); err != nil {
			t.Fatal(err)
		}
		f.settleUnknown(r)
		f.settleUnknown(r) // the same observation must not count twice
	}
	look()
	if op, _ := f.Operation(id); op.State != operationUnknown {
		t.Fatalf("one observation settled it: %+v", op)
	}
	look()
	waitOperation(t, f, id, operationSucceeded)
	if starts, stops := m.counts(); starts != 1 || stops != 0 {
		t.Fatalf("%d starts, %d stops", starts, stops)
	}
}

func TestOwnerClosesWhatTheMachineCannotSettle(t *testing.T) {
	c, m := labConfig(t)
	m.lose = true
	f, _ := labFleet(t, c, m)
	id := ask(t, f, "start", ReplicaRequest{}, 202)
	waitOperation(t, f, id, operationUnknown)
	if status, _ := f.SettleOperation(id, "close"); status != 200 {
		t.Fatal(status)
	}
	if status, _ := f.SettleOperation(id, "close"); status != 409 {
		t.Fatal("a settled operation was closed again")
	}
	if status, _ := f.SettleOperation(id, "start"); status != 400 {
		t.Fatal("an unknown action was accepted")
	}
	if f.Views()[0].State != "drained" {
		t.Fatal("closing opened traffic")
	}
	if starts, _ := m.counts(); starts != 1 {
		t.Fatal("closing sent a command")
	}
}

func TestControllerRestartKeepsTrafficOffAndSendsNothing(t *testing.T) {
	c, m := labConfig(t)
	c.Replicas[0].Devices = []string{gpuB} // keeps the start waiting for its evidence
	m.gpus = nil
	first, stop := labFleet(t, c, m)
	id := ask(t, first, "start", ReplicaRequest{Key: strings.Repeat("k", 20)}, 202)
	waitOperation(t, first, id, operationVerifying)
	stop()
	time.Sleep(20 * time.Millisecond)

	m.set(func(m *labMachine) { m.gpus = []string{gpuB} })
	second, _ := labFleet(t, c, m)
	op, found := second.Operation(id)
	if !found || op.State != operationUnknown || second.Views()[0].State != "drained" {
		t.Fatalf("%+v %+v", op, second.Views()[0])
	}
	if again := ask(t, second, "start", ReplicaRequest{Key: strings.Repeat("k", 20)}, 202); again != id {
		t.Fatal("the retry of an interrupted start became a new one")
	}
	for range 2 {
		time.Sleep(2 * time.Millisecond)
		_, _ = second.observeService(second.replicas[0])
		second.settleUnknown(second.replicas[0])
	}
	waitOperation(t, second, id, operationSucceeded)
	if starts, stops := m.counts(); starts != 1 || stops != 0 {
		t.Fatalf("%d starts, %d stops", starts, stops)
	}
	stopSecond := second.Views()[0].State
	if stopSecond != "drained" {
		t.Fatal("recovery opened traffic")
	}

	// A profile that no longer exists as it was cannot be checked any more.
	b, _ := json.Marshal([]Operation{{ID: strings.Repeat("A", 26), Replica: "coding", Definition: "other", Action: "start", State: operationStarting}})
	if err := os.WriteFile(c.OperationJournalPath, b, 0600); err != nil {
		t.Fatal(err)
	}
	third, _ := labFleet(t, c, m)
	if op := third.Operations()[0]; op.State != operationClosed {
		t.Fatalf("%+v", op)
	}
}

func TestStopIsConfirmedOnTheMachine(t *testing.T) {
	c, m := labConfig(t)
	f, _ := labFleet(t, c, m)
	waitOperation(t, f, ask(t, f, "start", ReplicaRequest{}, 202), operationSucceeded)
	m.set(func(m *labMachine) { m.stubborn = true })
	op := waitOperation(t, f, ask(t, f, "stop", ReplicaRequest{}, 202), operationSucceeded, operationFailed)
	if op.State != operationFailed || f.Views()[0].State == "stopped" {
		t.Fatalf("a service that still runs was shown as stopped: %+v", op)
	}
	waitState(t, f, "drained")
	m.set(func(m *labMachine) { m.stubborn = false })
	deadline := time.Now().Add(5 * time.Second)
	for !f.Views()[0].Ready && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	waitOperation(t, f, ask(t, f, "restart", ReplicaRequest{}, 202), operationSucceeded)
	if op := f.Operations()[0]; op.Report.PID != 2 {
		t.Fatalf("restart kept the old process: %+v", op.Report)
	}
	waitOperation(t, f, ask(t, f, "stop", ReplicaRequest{}, 202), operationSucceeded)
	if f.Views()[0].State != "stopped" {
		t.Fatal(f.Views()[0].State)
	}
}

func TestNothingIsSentWithoutEvidenceOrJournal(t *testing.T) {
	c, m := labConfig(t)
	f, _ := labFleet(t, c, m)
	m.set(func(m *labMachine) { m.dark = true })
	if op := waitOperation(t, f, ask(t, f, "start", ReplicaRequest{}, 202), operationFailed); !strings.Contains(op.Message, "nothing was sent") {
		t.Fatalf("%+v", op)
	}
	waitState(t, f, "drained")
	m.set(func(m *labMachine) { m.dark, m.others = false, []string{gpuA} })
	if op := waitOperation(t, f, ask(t, f, "start", ReplicaRequest{}, 202), operationFailed); !strings.Contains(op.Message, "in use by another process") {
		t.Fatalf("%+v", op)
	}
	waitState(t, f, "drained")
	ask(t, f, "start", ReplicaRequest{}, 409) // now known before anything is written down
	m.set(func(m *labMachine) { m.others = nil })
	_, _ = f.observeService(f.replicas[0])
	if err := os.RemoveAll(filepath.Dir(c.OperationJournalPath)); err != nil {
		t.Fatal(err)
	}
	ask(t, f, "start", ReplicaRequest{}, 409)
	if starts, stops := m.counts(); starts != 0 || stops != 0 || f.Views()[0].State != "drained" {
		t.Fatalf("%d starts, %d stops, %s", starts, stops, f.Views()[0].State)
	}
}

func TestServicesDoNotShareAReservedGPU(t *testing.T) {
	c, m := labConfig(t)
	other := c.Replicas[0]
	other.ID, other.Pool, other.Devices, other.EngineURL = "vision", "vision", []string{gpuA, gpuB}, "http://127.0.0.1:1"
	c.Replicas = append(c.Replicas, other)
	f, _ := labFleet(t, c, m)
	id := ask(t, f, "start", ReplicaRequest{}, 202)
	if _, status, _ := f.Request("vision", "start", ReplicaRequest{}); status != 409 {
		t.Fatalf("two services started on one GPU: %d", status)
	}
	waitOperation(t, f, id, operationSucceeded)
	if got := f.servicesByNode(time.Now())["gpu"][1].Actions["start"].Reason; got != "device_busy" {
		t.Fatalf("got %q", got)
	}
}

func TestDrainingTheLastReplicaNeedsAnExplicitYes(t *testing.T) {
	a, b := testEngine(t, "model", nil, nil), testEngine(t, "model", nil, nil)
	f := testFleet(t, a.URL, b.URL)
	for _, r := range f.replicas {
		r.view.State = "active"
	}
	if _, status, err := f.Request("r0", "drain", ReplicaRequest{}); status != 200 {
		t.Fatalf("another replica serves the model: %d %v", status, err)
	}
	if !f.Views()[1].LastInPool {
		t.Fatal("the console is not told that this is the last one")
	}
	if _, status, _ := f.Request("r1", "drain", ReplicaRequest{}); status != 409 || f.Views()[1].State != "active" {
		t.Fatalf("the last replica was drained: %d", status)
	}
	if _, status, _ := f.Request("r1", "drain", ReplicaRequest{AcceptDowntime: true}); status != 200 {
		t.Fatal(status)
	}
}

func TestCommandResultReadsHowSSHEnded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	for name, test := range map[string]struct{ script, want string }{
		"done":               {"exit 0", ""},
		"script failed":      {"exit 3", operationFailed},
		"could not connect":  {"echo 'ssh: connect to host 192.0.2.1 port 22: Connection refused' >&2; exit 255", operationFailed},
		"connection lost":    {"echo 'client_loop: send disconnect: Broken pipe' >&2; exit 255", operationUnknown},
		"timed out":          {"exec sleep 5", operationUnknown},
		"chatty but healthy": {"head -c 300000 /dev/zero", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+test.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			_, err := runRemote(ctx, sshConnection{host: "192.0.2.1", port: 22}, "/opt/start")
			if state, message := commandResult(err); state != test.want || (state != "") != (message != "") {
				t.Fatalf("%v: %q %q", err, state, message)
			}
		})
	}
}

func TestOperationsAPI(t *testing.T) {
	c, m := labConfig(t)
	f, _ := labFleet(t, c, m)
	token := strings.Repeat("m", 32)
	h := Handler(New(c), f, token, strings.Repeat("r", 32))
	call := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(ActorHeader, "owner-1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("POST", "/replicas/coding/start", `{"key":"short"}`, 400)
	call("POST", "/replicas/coding/start", `{"command":"reboot"}`, 400)
	var accepted ReplicaResponse
	if err := json.Unmarshal([]byte(call("POST", "/replicas/coding/start", `{"key":"kkkkkkkkkkkkkkkkkkkk"}`, 202)), &accepted); err != nil || accepted.OperationID == "" {
		t.Fatalf("%+v %v", accepted, err)
	}
	waitOperation(t, f, accepted.OperationID, operationSucceeded)
	body := call("GET", "/operations/"+accepted.OperationID, "", 200)
	if !strings.Contains(body, `"actor":"owner-1"`) || strings.Contains(body, "kkkk") {
		t.Fatal(body)
	}
	call("GET", "/operations/unknown", "", 404)
	call("POST", "/operations/"+accepted.OperationID+"/recheck", "", 409)
	var view OperationsView
	if err := json.Unmarshal([]byte(call("GET", "/operations", "", 200)), &view); err != nil || len(view.ServiceOperations) != 1 || !view.JournalPersistent {
		t.Fatalf("%+v %v", view, err)
	}
}
