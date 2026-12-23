package infrastructure

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// lingeringEngine reports a finished request as still running for a moment, as TensorFold does
// on a GB10.
func lingeringEngine(t *testing.T, linger time.Duration) string {
	t.Helper()
	var mu sync.Mutex
	var busyUntil time.Time
	engine := testEngine(t, "qwen/coder", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		busyUntil = time.Now().Add(linger)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: [DONE]\n\n")
	}, func() string {
		mu.Lock()
		defer mu.Unlock()
		running := 0
		if time.Now().Before(busyUntil) {
			running = 1
		}
		return fmt.Sprintf("vllm:num_requests_running %d\nvllm:num_requests_waiting 0\n", running)
	})
	return engine.URL
}

func TestOwnRequestsMayTakeAMomentToSettle(t *testing.T) {
	origin := lingeringEngine(t, 250*time.Millisecond)
	f := activationFleet(t, origin, true)
	r := f.replicas[0]
	f.poll(t.Context(), r)
	id := activationCall(t, f, origin, "prepare", "", 200).Run.ID
	activationCall(t, f, origin, "verify", id, 200)
	waitActivation(t, f, "verified")
	activationCall(t, f, origin, "activate", id, 200)

	a, err := NewAnalytics(Config{Analytics: &AnalyticsConfig{Benchmark: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.StartBenchmark(f, "coder"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		a.mu.Lock()
		b := a.benchmarks[0]
		a.mu.Unlock()
		if b.State == "running" {
			continue
		}
		if b.State != "completed" || len(b.Samples) != benchmarkSamples {
			t.Fatalf("%+v", b)
		}
		return
	}
	t.Fatal("the benchmark did not end")
}

func TestWaitingToSettleIsBounded(t *testing.T) {
	f := activationFleet(t, lingeringEngine(t, time.Hour), true)
	r := f.replicas[0]
	_ = f.benchmarkRequest(t.Context(), r)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	f.awaitIdle(ctx, r)
	if ctx.Err() == nil || f.idle(t.Context(), r) {
		t.Fatal("a busy engine passed as idle")
	}
}

// The wizard must not offer a start that the controller would refuse.
func TestWizardOffersNoStartOnABusyGPU(t *testing.T) {
	c, m := labConfig(t)
	c.DeploymentProfiles, c.Replicas = c.Replicas, nil
	c.DeploymentProfiles[0].BenchmarkModel = "model"
	c.DeploymentRegistryPath = filepath.Join(filepath.Dir(c.OperationJournalPath), "deployments.json")
	c.Analytics = &AnalyticsConfig{Benchmark: true}
	m.others = []string{gpuA}
	f, stop := labFleet(t, c, m)
	stop() // no background polling: this test sets what was observed
	time.Sleep(30 * time.Millisecond)
	if status, err := f.SetDeployment("coding", true); status != 200 {
		t.Fatal(status, err)
	}
	r := f.replicas[0]
	look := func(others []string) ActivationTarget {
		now := time.Now()
		f.mu.Lock()
		defer f.mu.Unlock()
		r.service = &ServiceReport{Unit: "queen-model@coding.service", State: "inactive", OtherGPUs: others, ObservedAt: now}
		return f.activationTargetLocked(r, now)
	}
	if v := look([]string{gpuA}); v.CanStart || v.Reason == "" {
		t.Fatalf("%+v", v)
	}
	if v := look(nil); !v.CanStart || v.Reason != "" {
		t.Fatalf("%+v", v)
	}
}
