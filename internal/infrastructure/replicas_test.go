package infrastructure

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testEngine(t *testing.T, model string, chat http.HandlerFunc, metrics func() string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer engine-secret" {
			t.Error("engine must receive only the engine credential")
			http.Error(w, "wrong credential", 401)
			return
		}
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(200)
		case "/v1/models":
			_, _ = fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
		case "/metrics":
			if metrics != nil {
				_, _ = io.WriteString(w, metrics())
			}
		case "/v1/chat/completions":
			chat(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func testFleet(t *testing.T, origins ...string) *Fleet {
	t.Helper()
	t.Setenv("TEST_ENGINE_KEY", "engine-secret")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := Config{}
	for i, origin := range origins {
		id := fmt.Sprintf("r%d", i)
		c.Nodes = append(c.Nodes, Node{ID: id, EngineURL: origin})
		c.Replicas = append(c.Replicas, ReplicaConfig{ID: id, Node: id, Pool: "pool", APIKeyEnv: "TEST_ENGINE_KEY", Start: "/opt/start", Stop: "/opt/stop"})
	}
	f, err := NewFleet(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range f.replicas {
		f.poll(ctx, r)
	}
	return f
}

func action(t *testing.T, f *Fleet, id, name string, want int) {
	t.Helper()
	if status, err := f.Action(id, name); status != want || (want < 400 && err != nil) || (want >= 400 && err == nil) {
		t.Fatalf("%s: got %d %v, want %d", name, status, err, want)
	}
}

func TestReplicaDiscoveryAndRouting(t *testing.T) {
	engine := func(label string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "" || r.Header.Get("X-Queen-Admin") != "" || r.URL.RawQuery != "" {
				t.Error("unexpected caller metadata forwarded")
			}
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"model":"qwen","stream":false}` {
				t.Errorf("body changed: %s", b)
			}
			_, _ = io.WriteString(w, label)
		}
	}
	a := testEngine(t, "qwen", engine("a"), nil)
	b := testEngine(t, "qwen", engine("b"), nil)
	c := testEngine(t, "other-model", engine("wrong"), nil)
	f := testFleet(t, a.URL, b.URL, c.URL)
	route := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/pools/pool/v1/chat/completions?arbitrary=1", strings.NewReader(`{"model":"qwen","stream":false}`))
		req.Header.Set("Authorization", "Bearer route-token")
		req.Header.Set("Cookie", "secret")
		req.Header.Set("X-Queen-Admin", "secret")
		f.Route(w, req, "pool")
		return w
	}
	if got := route(); got.Code != 503 {
		t.Fatalf("startup must be drained: %d", got.Code)
	}
	for _, r := range f.Views() {
		if !r.Ready || len(r.Models) != 1 {
			t.Fatalf("discovery failed: %+v", r)
		}
		action(t, f, r.ID, "resume", 200)
	}
	if got := route(); got.Code != 200 || got.Body.String() != "a" {
		t.Fatalf("first route: %d %s", got.Code, got.Body.String())
	}
	if got := route(); got.Code != 200 || got.Body.String() != "b" {
		t.Fatalf("round robin: %d %s", got.Code, got.Body.String())
	}
	f.mu.Lock()
	f.replicas[0].view.ObservedAt = time.Now().Add(-time.Minute)
	f.mu.Unlock()
	if got := route(); got.Body.String() != "b" {
		t.Fatalf("stale replica selected: %s", got.Body.String())
	}
	action(t, f, "r1", "drain", 200)
	if got := route(); got.Code != 503 {
		t.Fatalf("wrong model or drained replica selected: %d", got.Code)
	}
}

func TestReplicaViewHidesUnusableObservations(t *testing.T) {
	engine := testEngine(t, "qwen", func(http.ResponseWriter, *http.Request) {}, func() string {
		return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"
	})
	fleet := testFleet(t, engine.URL)
	if view := fleet.Views()[0]; !view.Ready || !view.Capabilities.Idle || !view.Metrics.Idle() {
		t.Fatalf("fresh observation missing: %+v", view)
	}

	now := time.Now()
	for _, at := range []time.Time{{}, now.Add(-time.Minute), now.Add(time.Minute)} {
		fleet.replicas[0].view.ObservedAt = at
		view := fleet.Views()[0]
		if view.Ready || view.Capabilities.Health || view.Capabilities.Metrics ||
			view.Capabilities.Idle || view.Metrics.Running != nil || view.Metrics.Waiting != nil {
			t.Errorf("invalid observation at %v was exposed: %+v", at, view)
		}
	}
}

func TestReplicaStreamDrain(t *testing.T) {
	entered, finish := make(chan struct{}), make(chan struct{})
	defer func() { select { case <-finish: default: close(finish) } }()
	s := testEngine(t, "qwen", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		close(entered)
		select {
		case <-finish:
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case <-r.Context().Done():
		}
	}, nil)
	f := testFleet(t, s.URL)
	action(t, f, "r0", "resume", 200)
	token := strings.Repeat("r", 32)
	service := httptest.NewServer(Handler(New(Config{}), f, strings.Repeat("m", 32), token))
	t.Cleanup(service.Close)
	req, _ := http.NewRequest("POST", service.URL+"/pools/pool/v1/chat/completions", strings.NewReader(`{"model":"qwen","stream":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := service.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected streaming response: %d", res.StatusCode)
	}
	<-entered
	if f.Views()[0].InFlight != 1 {
		t.Fatal("stream admission not held")
	}
	action(t, f, "r0", "drain", 200)
	if f.Views()[0].State != "draining" {
		t.Fatal("drained before stream finished")
	}
	action(t, f, "r0", "stop", 409)
	w := httptest.NewRecorder()
	f.Route(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"model":"qwen"}`)), "pool")
	if w.Code != 503 {
		t.Fatal("new request accepted while draining")
	}
	// Finish the engine response normally: the existing stream must receive DONE.
	close(finish)
	body, err := io.ReadAll(res.Body)
	if err != nil || !strings.Contains(string(body), "data: [DONE]") {
		t.Fatalf("stream interrupted by drain: %q %v", body, err)
	}
	waitState(t, f, "drained")
	if f.Views()[0].InFlight != 0 {
		t.Fatal("stream not released")
	}
}

func waitState(t *testing.T, f *Fleet, state string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if f.Views()[0].State == state {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %s, got %+v", state, f.Views()[0])
}

func TestReplicaLifecycleRequiresEngineIdle(t *testing.T) {
	var idle atomic.Bool
	var runs atomic.Int32
	s := testEngine(t, "qwen", func(http.ResponseWriter, *http.Request) {}, func() string {
		n := 1
		if idle.Load() {
			n = 0
		}
		return fmt.Sprintf("vllm:num_requests_running %d\nvllm:num_requests_waiting 0\n", n)
	})
	f := testFleet(t, s.URL)
	f.run = func(_ context.Context, _ Node, script string) error {
		if script != "/opt/start" && script != "/opt/stop" {
			t.Errorf("unexpected script %q", script)
		}
		runs.Add(1)
		return nil
	}
	action(t, f, "r0", "stop", 202)
	waitState(t, f, "drained")
	if runs.Load() != 0 || f.Views()[0].Error == "" {
		t.Fatal("busy engine stop was not refused")
	}
	idle.Store(true)
	action(t, f, "r0", "stop", 202)
	waitState(t, f, "stopped")
	if runs.Load() != 1 {
		t.Fatal("stop script not executed exactly once")
	}
	action(t, f, "r0", "start", 202)
	waitState(t, f, "active")
	if runs.Load() != 2 || f.Views()[0].Ready {
		t.Fatal("start should require a new readiness probe")
	}
}

func TestReplicaCallerCancellationBeforeHeadersKeepsReadiness(t *testing.T) {
	started := make(chan struct{})
	engine := testEngine(t, "qwen", func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		close(started)
		<-r.Context().Done()
	}, nil)
	fleet := testFleet(t, engine.URL)
	action(t, fleet, "r0", "resume", 200)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(`{"model":"qwen"}`))
	done := make(chan struct{})
	go func() {
		defer close(done)
		fleet.Route(httptest.NewRecorder(), req, "pool")
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("request did not reach the engine")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("route did not return after cancellation")
	}
	if got := fleet.Views()[0]; !got.Ready || got.InFlight != 0 {
		t.Fatalf("caller cancellation changed replica availability: %+v", got)
	}
}

func TestReplicaCredentialsAndValidation(t *testing.T) {
	s := testEngine(t, "qwen", func(http.ResponseWriter, *http.Request) {}, nil)
	f := testFleet(t, s.URL)
	management, routing := strings.Repeat("m", 32), strings.Repeat("r", 32)
	h := Handler(New(Config{}), f, management, routing)
	check := func(method, path, token string, want int) {
		t.Helper()
		body := ""
		if strings.HasPrefix(path, "/pools/") { body = `{"model":"qwen"}` }
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
		}
	}
	check("GET", "/replicas", routing, 401)
	check("GET", "/engines", routing, 401)
	check("GET", "/engines", management, 200)
	check("POST", "/replicas/r0/resume", routing, 401)
	check("POST", "/pools/pool/v1/chat/completions", management, 401)
	check("GET", "/replicas", management, 200)
	check("POST", "/replicas/r0/arbitrary", management, 400)
	check("POST", "/replicas/r0/resume", management, 200)
	check("POST", "/pools/pool/v1/chat/completions", routing, 200)
	cfg := Config{Nodes: []Node{{ID: "a", EngineURL: s.URL}}, Replicas: []ReplicaConfig{{ID:"a", Node:"a",Pool:"p",Start:"/opt/start;whoami"}}}
	if validateReplicas(cfg) == nil {
		t.Fatal("unsafe lifecycle script accepted")
	}
	cfg.Replicas[0].Start = "/opt/start"
	cfg.Replicas = append(cfg.Replicas, ReplicaConfig{ID:"b", Node:"a", Pool:"other"})
	if validateReplicas(cfg) == nil {
		t.Fatal("duplicate origin accepted")
	}
}

func TestReplicaLeastInFlight(t *testing.T) {
	s1 := testEngine(t, "qwen", func(http.ResponseWriter, *http.Request) {}, nil)
	s2 := testEngine(t, "qwen", func(http.ResponseWriter, *http.Request) {}, nil)
	f := testFleet(t, s1.URL, s2.URL)
	action(t, f, "r0", "resume", 200)
	action(t, f, "r1", "resume", 200)
	first := f.admit("pool", "qwen")
	second := f.admit("pool", "qwen")
	if first == nil || second == nil || first == second {
		t.Fatal("concurrent admissions did not spread to available replicas")
	}
	f.release(second)
	third := f.admit("pool", "qwen")
	if third != second {
		t.Fatal("least-in-flight replica not selected")
	}
	f.release(first)
	f.release(third)
}

func TestReplicaStopWithoutMetricsRefused(t *testing.T) {
	s := testEngine(t, "qwen", func(http.ResponseWriter, *http.Request) {}, nil)
	f := testFleet(t, s.URL)
	var runs atomic.Int32
	f.run = func(context.Context, Node, string) error { runs.Add(1); return nil }
	action(t, f, "r0", "stop", 202)
	waitState(t, f, "drained")
	if runs.Load() != 0 || f.Views()[0].Error == "" {
		t.Fatal("missing engine metrics must refuse stop")
	}
}

func TestMultiEngineFleet(t *testing.T) {
	t.Setenv("TEST_ENGINE_KEY", "engine-secret")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := Config{}
	names := []string{"vllm","tensorfold","sglang","llama.cpp","openai"}
	gauges := []string{
		"vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n",
		"tensorfold:requests_running 0\ntensorfold:requests_waiting 0\n",
		"sglang:num_running_reqs 0\nsglang:num_queue_reqs 0\n",
		"llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n",
		"vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n",
	}
	for i, kind := range names {
		s := testEngine(t,"qwen",func(w http.ResponseWriter,r *http.Request){ fmt.Fprint(w,kind) },func()string{return gauges[i]})
		id:=fmt.Sprintf("r%d",i)
		c.Nodes=append(c.Nodes,Node{ID:id, EngineURL:s.URL, EngineType:kind, APIKeyEnv:"TEST_ENGINE_KEY"})
		c.Replicas=append(c.Replicas,ReplicaConfig{ID:id,Node:id,Pool:"pool",Stop:"/opt/stop"})
	}
	f,err:=NewFleet(ctx,c)
	if err!=nil { t.Fatal(err) }
	for i,r := range f.replicas {
		f.poll(ctx,r)
		v:=f.Views()[i]
		if !v.Ready || v.Engine!=names[i] || v.Capabilities.Idle!=(i<4) || f.idle(ctx,r)!=(i<4) { t.Fatalf("incorrect capability: %+v",v) }
		action(t,f,r.view.ID,"resume",200)
	}
	for _,kind:=range names {
		w:=httptest.NewRecorder()
		f.Route(w,httptest.NewRequest("POST","/",strings.NewReader(`{"model":"qwen"}`)),"pool")
		if w.Code!=200 || w.Body.String()!=kind { t.Fatalf("wrong route: %d %s",w.Code,w.Body.String()) }
	}
	if generic := f.Views()[4]; generic.CanStop || generic.CanRestart {
		t.Fatalf("generic engine advertises unsupported managed stop or restart: %+v", generic)
	}
	// A generic engine with vLLM-shaped metrics still cannot authorize stop.
	action(t,f,"r4","drain",200)
	var calls atomic.Int32
	f.run=func(context.Context,Node,string)error{calls.Add(1);return nil}
	action(t,f,"r4","stop",202)
	deadline:=time.Now().Add(2*time.Second)
	for time.Now().Before(deadline) && f.Views()[4].State!="drained" { time.Sleep(10*time.Millisecond) }
	if v:=f.Views()[4]; v.State!="drained" || v.Error=="" || calls.Load()!=0 { t.Fatalf("generic stop was not refused: %+v",v) }
}

func TestEngineOverrideDoesNotInheritCredential(t *testing.T) {
	n:=Node{EngineType:"tensorfold", APIKeyEnv:"NODE_KEY", EngineURL:"http://node:8000"}
	r:=ReplicaConfig{EngineURL:"http://other:8000",EngineType:"sglang"}
	if replicaEngine(n,r)!="sglang" || replicaKeyEnv(n,r)!="" { t.Fatal("override inherited wrong credential") }
	r=ReplicaConfig{}
	if replicaEngine(n,r)!="tensorfold" || replicaKeyEnv(n,r)!="NODE_KEY" { t.Fatal("node defaults not inherited") }
}
