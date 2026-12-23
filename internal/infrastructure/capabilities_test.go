package infrastructure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var gpuSample = []GPU{{Name: "NVIDIA RTX", UUID: "GPU-1"}}

func readSample(id, status string, now time.Time) Sample {
	return Sample{ID: id, Kind: "nvidia", Status: status, ObservedAt: now, GPUs: gpuSample}
}

func managedService(actions map[string]ActionCapability) ServiceCapability {
	return ServiceCapability{ID: "coding", Source: serviceFromFleet, Managed: true, Registered: true,
		Status: "stopped", Traffic: "off", Origin: "http://192.0.2.10:8000", Actions: actions}
}

func allowAll() map[string]ActionCapability {
	out := map[string]ActionCapability{}
	for _, action := range serviceActions {
		out[action] = ActionCapability{Allowed: true}
	}
	return out
}

func checkStatus(n NodeCapabilities, id string) string {
	for _, c := range n.Checks {
		if c.ID == id {
			return c.Status
		}
	}
	return ""
}

func TestDescribeNodeModesAndReasons(t *testing.T) {
	now := time.Now().UTC()
	for name, test := range map[string]struct {
		sample    Sample
		services  []ServiceCapability
		hasEngine bool
		mode      string
		start     string // refusal code, "" when allowed
		next      string
	}{
		"monitor only": {readSample("gpu", "online", now), nil, false, ModeMonitor, "profile_missing", "view_profile_requirements"},
		"external":     {readSample("gpu", "online", now), nil, true, ModeExternal, "external_engine", "view_profile_requirements"},
		"managed":      {readSample("gpu", "online", now), []ServiceCapability{managedService(allowAll())}, false, ModeManaged, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			n := describeNode(test.sample, "r1", test.services, test.hasEngine, now)
			start := n.Actions["start"]
			if n.Mode != test.mode || start.Reason != test.start || start.Next != test.next || start.Allowed != (test.start == "") {
				t.Fatalf("mode %s, start %+v", n.Mode, start)
			}
			if !start.Allowed && start.Message == "" {
				t.Fatal("a refusal must say why")
			}
		})
	}
	changed := readSample("gpu", "offline", now)
	changed.Error = errSSHIdentity.Error()
	// A monitor-only machine has no action to refuse, so the check itself leads to the fix.
	n := describeNode(changed, "", nil, false, now)
	if checkStatus(n, "ssh") != "failed" || n.Checks[0].Next != "review_identity" {
		t.Fatalf("a changed identity must lead to its review: %+v", n.Checks[0])
	}
	if n.ObservedAt != nil {
		t.Fatal("a failed attempt was reported as a reading")
	}
	seen := now.Add(-time.Hour)
	dropped := readSample("gpu", "offline", now).withLastReading(readSample("gpu", "online", seen))
	if n := describeNode(dropped, "", nil, false, now); n.ObservedAt == nil || !n.ObservedAt.Equal(seen) {
		t.Fatalf("last reading at %v, want %v", n.ObservedAt, seen)
	}
	if n := describeNode(Sample{ID: "gpu", Status: "pending"}, "", nil, false, now); n.ObservedAt != nil || checkStatus(n, "ssh") != "unknown" || checkStatus(n, "gpu") != "unknown" {
		t.Fatalf("a machine that was never read must stay unknown: %+v", n)
	}
	if n := describeNode(readSample("gpu", "online", now), "", nil, false, now); checkStatus(n, "ssh") != "passed" || checkStatus(n, "profile") != "failed" || checkStatus(n, "model_files") != "not_checked" {
		t.Fatalf("each prerequisite needs its own result: %+v", n.Checks)
	}
}

func TestRegisteredEngineIsExternalNotManaged(t *testing.T) {
	now := time.Now().UTC()
	engines := []EngineEvidence{{Name: "spark-qwen", Node: "gpu", Engine: "vllm"}, {Name: "other", Node: "elsewhere", Engine: "vllm"}}
	n := describeNode(readSample("gpu", "online", now), "", nil, false, now).WithEngines(engines)
	if n.Mode != ModeExternal || len(n.Services) != 1 || n.Services[0].ID != "spark-qwen" || n.Services[0].Status != "unknown" {
		t.Fatalf("%+v", n)
	}
	for _, action := range serviceActions {
		if n.Actions[action].Allowed || n.Services[0].Actions[action].Reason != "external_engine" {
			t.Fatalf("%s offered on an engine Queen did not start", action)
		}
	}
	managed := describeNode(readSample("gpu", "online", now), "", []ServiceCapability{managedService(allowAll())}, false, now).WithEngines(engines)
	if managed.Mode != ModeManaged || !managed.Actions["start"].Allowed {
		t.Fatalf("an extra engine must not hide the managed service: %+v", managed)
	}
}

func TestDirectProviderBlocksLifecycleOnly(t *testing.T) {
	now := time.Now().UTC()
	n := describeNode(readSample("gpu", "online", now), "", []ServiceCapability{managedService(allowAll())}, false, now)
	blocked := n.WithDirectProviders(func(string) string { return "legacy" })
	if blocked.Actions["stop"].Reason != "direct_provider" || !blocked.Actions["drain"].Allowed {
		t.Fatalf("%+v", blocked.Actions)
	}
	if !n.Actions["stop"].Allowed || !n.Services[0].Actions["stop"].Allowed {
		t.Fatal("the original value changed")
	}
}

// Every way to run a command on a machine must refuse while its last reading is missing,
// failed or old, and what only changes routing must keep working.
func TestUnreadableMachineRefusesCommands(t *testing.T) {
	engine := testEngine(t, "model", nil, func() string { return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n" })
	identity := Sample{Status: "offline", Error: errSSHIdentity.Error()}
	for reason, sample := range map[string]Sample{
		"":                    {Status: "online"},
		"machine_stale":       {Status: "stale"},
		"machine_unreachable": {Status: "offline", Error: "timed out"},
		"identity_changed":    identity,
		"machine_unread":      {Status: "pending"},
	} {
		for _, action := range serviceActions {
			f := testFleet(t, engine.URL)
			f.run = func(context.Context, Node, string) error { return nil }
			f.readMachine = func(string) Sample { return sample }
			want := reason
			if !needsMachine(action) {
				want = ""
			}
			if got := f.servicesByNode(time.Now())["r0"][0].Actions[action]; got.Reason != want || got.Allowed != (want == "") {
				t.Errorf("%s with %q: offered %+v", action, reason, got)
			}
			status, err := f.Action("r0", action)
			if (err != nil) != (want != "") || (want != "" && status != 409) {
				t.Errorf("%s with %q: %d %v", action, reason, status, err)
			}
			if state := f.Views()[0].State; want != "" && state != "drained" {
				t.Errorf("a refused %s left the replica %s", action, state)
			}
		}
	}
}

func TestFleetJudgesByTheCollectorsReading(t *testing.T) {
	engine := testEngine(t, "model", nil, nil)
	f := testFleet(t, engine.URL)
	f.run = func(context.Context, Node, string) error { return nil }
	c := New(Config{Nodes: []Node{{ID: "r0"}}})
	f.ReadMachinesFrom(c)
	if _, err := f.Action("r0", "start"); err == nil {
		t.Fatal("started on a machine that was never read")
	}
	c.samples[0].Status, c.samples[0].ObservedAt = "online", time.Now().Add(-2*sampleStaleAfter)
	if _, err := f.Action("r0", "start"); err == nil {
		t.Fatal("started on an old reading")
	}
	c.samples[0].ObservedAt = time.Now()
	if _, err := f.Action("r0", "start"); err != nil {
		t.Fatal(err)
	}
}

// The console must never be told that something is allowed which Action would refuse.
func TestCapabilitiesAgreeWithActionGuard(t *testing.T) {
	metrics := "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"
	engine := testEngine(t, "model", nil, func() string { return metrics })
	for _, state := range []string{"active", "draining", "drained", "stopped", "starting"} {
		for _, action := range serviceActions {
			f := testFleet(t, engine.URL)
			f.run = func(context.Context, Node, string) error { return nil }
			f.replicas[0].view.State = state
			got := f.servicesByNode(time.Now())["r0"][0].Actions[action]
			_, err := f.Action("r0", action)
			if got.Allowed && err != nil {
				t.Errorf("%s from %s offered, but refused with %v", action, state, err)
			}
			if !got.Allowed && err != nil && got.Message != err.Error() {
				t.Errorf("%s from %s: console says %q, controller says %q", action, state, got.Message, err)
			}
			if !got.Allowed && err == nil && got.Reason != "idle_unknown" && got.Reason != "engine_busy" && got.Reason != "last_replica" {
				t.Errorf("%s from %s refused as %s, but the controller accepts it", action, state, got.Reason)
			}
		}
	}
}

func TestStopNeedsIdleEvidence(t *testing.T) {
	for reason, metrics := range map[string]string{
		"idle_unknown": "",
		"engine_busy":  "vllm:num_requests_running 1\nvllm:num_requests_waiting 0\n",
		"":             "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n",
	} {
		engine := testEngine(t, "model", nil, func() string { return metrics })
		f := testFleet(t, engine.URL)
		if got := f.servicesByNode(time.Now())["r0"][0].Actions["stop"].Reason; got != reason {
			t.Errorf("metrics %q: got %q, want %q", metrics, got, reason)
		}
	}
}

func TestMonitorOnlyMachineCannotBeControlledThroughTheAPI(t *testing.T) {
	r, cfg, d, _ := registryFixture(t)
	view, err := r.Test(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	d.Fingerprint = view.Fingerprint
	saved, err := r.Save(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	c := New(cfg)
	c.Registry = r
	f, err := NewFleet(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.run = func(context.Context, Node, string) error {
		t.Error("a command ran on a monitor-only machine")
		return nil
	}
	token := strings.Repeat("m", 32)
	h := Handler(c, f, token, strings.Repeat("r", 32))
	call := func(method, path, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, http.NoBody)
		req.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := call("GET", "/capabilities", strings.Repeat("r", 32)); w.Code != 401 {
		t.Fatalf("routing token read capabilities: %d", w.Code)
	}
	w := call("GET", "/capabilities", token)
	var out CapabilitiesView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || len(out.Nodes) != 2 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	for _, n := range out.Nodes {
		if n.Mode != ModeMonitor || n.Actions["start"].Allowed {
			t.Fatalf("%+v", n)
		}
		if n.NodeID == d.ID && n.Revision != saved.Revision {
			t.Fatalf("revision %q, want %q", n.Revision, saved.Revision)
		}
	}
	for _, action := range serviceActions {
		if w := call("POST", "/replicas/"+d.ID+"/"+action, token); w.Code != 404 {
			t.Errorf("%s: %d %s", action, w.Code, w.Body.String())
		}
	}
	if w := call("PUT", "/deployment-profiles/"+d.ID, token); w.Code != 409 && w.Code != 404 {
		t.Errorf("registering a profile from the console: %d", w.Code)
	}
}
