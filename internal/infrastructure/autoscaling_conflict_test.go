package infrastructure

import (
	"context"
	"math/rand/v2"
	"net/http"
	"sync"
	"testing"
	"time"
)

var conflictPlan = ScalingPlan{MinReplicas: 1, MaxReplicas: 3, HighPercent: 80, LowPercent: 30, CooldownSeconds: 30, WindowMinutes: 5}

// scalingFleet has three engines that answer: r0 takes requests, r1 and r2 stand by. No command
// reaches a machine; run only counts what would have been sent.
func scalingFleet(t *testing.T) *Fleet {
	t.Helper()
	origins := []string{}
	for range 3 {
		engine := testEngine(t, "model", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) },
			func() string { return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n" })
		origins = append(origins, engine.URL)
	}
	f := testFleet(t, origins...)
	f.cluster = &ClusterConfig{}
	for _, r := range f.replicas {
		r.spec.MaxInFlight = 4
	}
	f.run = func(context.Context, Node, string) error { return nil }
	action(t, f, "r0", "resume", 200)
	return f
}

func startScaling(t *testing.T, f *Fleet) *ScalingRun {
	t.Helper()
	origins := map[string]string{}
	for _, r := range f.replicas {
		origins[r.view.ID] = r.origin.String()
	}
	plan := conflictPlan
	if _, status, err := f.ScalingAction("pool", "start", ScalingRequest{Draft: ScalingDraft{Plan: &plan, Acknowledge: true}, Origins: origins}); err != nil {
		t.Fatal(status, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scaling["pool"]
}

// observe lets automation see enough fresh samples, past its cooldown, to act at the given load.
func observe(f *Fleet, load int) {
	for range 4 {
		f.mu.Lock()
		now := time.Now()
		for _, r := range f.replicas {
			r.view.ObservedAt = now
			if r.view.State == "active" {
				r.view.InFlight = load
			}
		}
		for _, run := range f.scaling {
			run.lastAction = now.Add(-time.Hour)
		}
		f.mu.Unlock()
		f.reconcileScaling(time.Time{})
		time.Sleep(time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.replicas {
		r.view.InFlight = 0
	}
}

func states(f *Fleet) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := ""
	for _, r := range f.replicas {
		out += r.view.State + " "
	}
	return out
}

func TestAutomationStepsAsideForAPerson(t *testing.T) {
	for name, person := range map[string]func(*testing.T, *Fleet){
		"drains the first replica": func(t *testing.T, f *Fleet) { action(t, f, "r0", "drain", 200) },
		"adds a standby":           func(t *testing.T, f *Fleet) { action(t, f, "r2", "resume", 200) },
		"stops a standby": func(t *testing.T, f *Fleet) {
			action(t, f, "r2", "stop", 202)
			for deadline := time.Now().Add(6 * time.Second); f.Views()[2].State == "stopping"; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the stop did not end")
				}
			}
		},
		"cordons a machine": func(t *testing.T, f *Fleet) {
			if status, err := f.NodeAction("r2", "cordon"); status != 200 {
				t.Fatal(status, err)
			}
		},
		"changes the pool's limits": func(t *testing.T, f *Fleet) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.policies = map[string]RoutingPolicy{"pool": {Strategy: WeightedRouting, MaxInFlight: 3}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := scalingFleet(t)
			run := startScaling(t, f)
			observe(f, 4)
			if got := states(f); got != "active active drained " {
				t.Fatal("automation did not add a replica under load: ", got)
			}
			person(t, f)
			left := states(f)
			observe(f, 4)
			observe(f, 0)
			f.mu.Lock()
			state, events := run.State, len(run.Events)
			f.mu.Unlock()
			if state != "suspended" || events != 1 {
				t.Fatalf("automation carried on: %s after %d changes", state, events)
			}
			if got := states(f); got != left {
				t.Fatalf("automation changed %q to %q", left, got)
			}
		})
	}
}

// People, automation and requests at the same time. Nobody accepts downtime, so whatever the order,
// the pool must keep a replica that takes requests, and no command may be sent twice.
func TestAutomationAndPeopleNeverEmptyAPool(t *testing.T) {
	f := scalingFleet(t)
	startScaling(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	check := func() { // caller holds f.mu
		active := 0
		for _, r := range f.replicas {
			if r.view.State == "active" && r.view.Ready {
				active++
			}
			if r.view.InFlight < 0 {
				t.Errorf("%s has %d requests", r.view.ID, r.view.InFlight)
			}
		}
		if active == 0 {
			t.Error("the pool was emptied without anyone accepting downtime")
			cancel()
		}
	}
	var work sync.WaitGroup
	loop := func(step func(random *rand.Rand)) {
		work.Add(1)
		go func() {
			defer work.Done()
			random := rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
			for ctx.Err() == nil {
				step(random)
				f.mu.Lock()
				check()
				f.mu.Unlock()
			}
		}()
	}
	loop(func(random *rand.Rand) { // automation, restarted by an owner whenever it steps aside
		f.mu.Lock()
		now := time.Now()
		for _, r := range f.replicas {
			if !changingLifecycle(r.view.State) {
				r.view.ObservedAt = now
			}
		}
		for _, run := range f.scaling {
			run.lastAction = now.Add(-time.Hour)
		}
		suspended := f.scaling["pool"].State != "running"
		f.mu.Unlock()
		f.reconcileScaling(time.Time{})
		if suspended {
			plan, origins := conflictPlan, map[string]string{}
			for _, r := range f.replicas {
				origins[r.view.ID] = r.origin.String()
			}
			_, _, _ = f.ScalingAction("pool", "start", ScalingRequest{Draft: ScalingDraft{Plan: &plan, Acknowledge: true}, Origins: origins})
		}
	})
	for range 3 { // owners, each in their own browser
		loop(func(random *rand.Rand) {
			id := f.replicas[random.IntN(3)].spec.ID
			_, _, _ = f.Request(id, []string{"drain", "resume"}[random.IntN(2)], ReplicaRequest{})
		})
	}
	for range 6 {
		loop(func(random *rand.Rand) {
			if r := f.admit("pool", "model"); r != nil {
				time.Sleep(time.Duration(random.IntN(300)) * time.Microsecond)
				f.release(r)
			}
		})
	}
	work.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.replicas {
		if r.view.InFlight != 0 {
			t.Errorf("%s still counts %d requests", r.view.ID, r.view.InFlight)
		}
	}
}
