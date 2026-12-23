package infrastructure

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	gpuA = "GPU-aaaa1111-2222-3333-4444-555566667777"
	gpuB = "GPU-bbbb1111-2222-3333-4444-555566667777"
)

func TestParseServiceReport(t *testing.T) {
	good := "unit=queen-model@coding.service\nstate=active\npid=42\nrevision=r7\ngpu=" + gpuA + "\ngpu=" + gpuB + "\nother_gpu=" + gpuB + "\n"
	r, err := parseServiceReport(good, time.Now())
	if err != nil || !r.running() || r.PID != 42 || r.Revision != "r7" || len(r.GPUs) != 2 || len(r.OtherGPUs) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	for name, output := range map[string]string{
		"nothing":       "",
		"no state":      "unit=a.service\npid=1",
		"no pid":        "unit=a.service\nstate=active",
		"unknown state": "unit=a.service\nstate=fine\npid=1",
		"unknown field": good + "extra=1",
		"noise":         "Warning: something\n" + good,
		"bad pid":       "unit=a.service\nstate=active\npid=-1",
		"GPU by index":  "unit=a.service\nstate=active\npid=1\ngpu=0",
	} {
		if r, err := parseServiceReport(output, time.Now()); err == nil {
			t.Errorf("%s accepted as evidence: %+v", name, r)
		}
	}
}

func TestJudgeService(t *testing.T) {
	profile := ReplicaConfig{Devices: []string{gpuA, gpuB}, ModelRevision: "r7"}
	good := ServiceReport{Unit: "a.service", State: "active", PID: 1, Revision: "r7", GPUs: []string{gpuB, gpuA, gpuA}}
	for want, change := range map[string]func(*ServiceReport){
		"":                        func(*ServiceReport) {},
		"service_not_running":     func(r *ServiceReport) { r.State = "activating" },
		"model_revision_mismatch": func(r *ServiceReport) { r.Revision = "" },
		"placement_unverified":    func(r *ServiceReport) { r.GPUs = nil },
		"placement_mismatch":      func(r *ServiceReport) { r.GPUs = []string{gpuA} },
	} {
		report := good
		change(&report)
		if got := judgeService(profile, report); got.code != want {
			t.Errorf("got %+v, want %q", got, want)
		}
	}
	extra := good
	extra.GPUs = []string{gpuA, gpuB, strings.Replace(gpuA, "aaaa", "cccc", 1)}
	if judgeService(profile, extra).code != "placement_mismatch" {
		t.Error("an extra GPU was accepted")
	}
	if (ServiceReport{State: "inactive", GPUs: []string{gpuA}}).stopped() {
		t.Error("a left-over process on the GPU counted as stopped")
	}
}

func TestSupervisionConfigIsComplete(t *testing.T) {
	c := Config{OperationJournalPath: "/state/operations.json"}
	good := ReplicaConfig{Start: "/s", Stop: "/p", Status: "/t", Devices: []string{gpuA}}
	if err := validateSupervision(c, good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config, *ReplicaConfig){
		"no journal":              func(c *Config, _ *ReplicaConfig) { c.OperationJournalPath = "" },
		"no stop script":          func(_ *Config, r *ReplicaConfig) { r.Stop = "" },
		"no devices":              func(_ *Config, r *ReplicaConfig) { r.Devices = nil },
		"GPU by index":            func(_ *Config, r *ReplicaConfig) { r.Devices = []string{"0"} },
		"the same GPU twice":      func(_ *Config, r *ReplicaConfig) { r.Devices = []string{gpuA, gpuA} },
		"devices without a check": func(_ *Config, r *ReplicaConfig) { r.Status = "" },
		"endless load":            func(_ *Config, r *ReplicaConfig) { r.LoadTimeout = 7201 },
	} {
		c, r := c, good
		change(&c, &r)
		if validateSupervision(c, r) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestUnknownVerdict(t *testing.T) {
	running := func(pid int) ServiceReport { return ServiceReport{State: "active", PID: pid} }
	stopped := ServiceReport{State: "inactive"}
	for _, test := range []struct {
		action     string
		supervised bool
		report     ServiceReport
		answers    bool
		want       string
	}{
		{"start", true, running(2), false, "started"},
		{"start", true, stopped, false, "not_running"},
		{"start", true, ServiceReport{State: "activating", PID: 2}, false, ""},
		{"stop", true, stopped, false, "stopped"},
		{"stop", true, running(1), true, "still_running"},
		{"stop", true, ServiceReport{State: "inactive", GPUs: []string{gpuA}}, false, ""},
		{"restart", true, running(2), false, "started"},
		{"restart", true, running(1), true, "still_running"},
		{"restart", true, stopped, false, "not_running"},
		{"start", false, ServiceReport{}, true, "started"},
		{"start", false, ServiceReport{}, false, ""},
		{"stop", false, ServiceReport{}, false, ""},
		{"restart", false, ServiceReport{}, true, ""},
	} {
		if got := unknownVerdict(Operation{Action: test.action, BeforePID: 1}, test.supervised, test.report, test.answers); got != test.want {
			t.Errorf("%+v: got %q", test, got)
		}
	}
}

// The examples operators copy must stay valid for the controller they are shipped with.
func TestPilotExamplesAreValid(t *testing.T) {
	examples, err := filepath.Glob("../../deploy/infrastructure/pilot/profile.*.example.json")
	if err != nil || len(examples) != 2 {
		t.Fatalf("found %v, %v", examples, err)
	}
	for _, path := range examples {
		c, err := LoadConfig(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		} else if !c.DeploymentProfiles[0].supervised() {
			t.Errorf("%s does not check its service on the machine", path)
		}
	}
}
