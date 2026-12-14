package infrastructure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseSampleMemoryModes(t *testing.T) {
	out := "CPU_START\ncpu 100 0 50 850 0 0 0 0\nCPU_END\ncpu 120 0 60 920 0 0 0 0\nMEMORY\nMemTotal: 1048576 kB\nMemAvailable: 524288 kB\nGPU\nNVIDIA GPU, 42, 55, 100.5, 32768, 16384\n"
	for _, kind := range []string{"gb10", "nvidia"} {
		s := ParseSample(Node{ID:"a", Kind:kind}, out, time.Now())
		if s.Status != "online" || s.CPU == nil || *s.CPU < 29.99 || *s.CPU > 30.01 ||
			s.MemoryTotal == nil || *s.MemoryTotal != 1024 || s.MemoryUsed == nil || *s.MemoryUsed != 512 || len(s.GPUs) != 1 {
			t.Fatalf("unexpected sample: %+v", s)
		}
		g := s.GPUs[0]
		if kind == "gb10" && (g.MemoryUsed != nil || g.MemoryTotal != nil) { t.Fatal("unified memory double counted") }
		if kind == "nvidia" && (g.MemoryUsed == nil || *g.MemoryUsed != 16384) { t.Fatal("missing discrete VRAM") }
	}
}

func TestMissingValues(t *testing.T) {
	s := ParseSample(Node{ID:"a", Kind:"gb10"}, "GPU\nGPU, N/A, N/A, [Not Supported], N/A, N/A\n", time.Now())
	if s.Status != "degraded" || s.CPU != nil || len(s.GPUs) != 1 || s.GPUs[0].Utilization != nil {
		t.Fatalf("missing values incorrectly reported: %+v", s)
	}
}

func TestProbeEngine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health": w.WriteHeader(http.StatusOK)
		case "/metrics":
			_, _ = w.Write([]byte("vllm:num_requests_running{model_name=\"a\"} 3\nvllm:num_requests_running{model_name=\"b\"} 2\nvllm:kv_cache_usage_perc{model_name=\"a\"} 0.4\nvllm:kv_cache_usage_perc{model_name=\"b\"} 0.6\n"))
		default: t.Errorf("unexpected path %s", r.URL.Path); w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s := ProbeEngine(context.Background(), Client(time.Second), server.URL)
	if s.Status != "ready" || s.Running == nil || *s.Running != 5 || s.KVCache == nil || *s.KVCache != 0.6 || s.Waiting != nil {
		t.Fatalf("unexpected engine metrics: %+v", s)
	}
}

func TestOrigin(t *testing.T) {
	for _, raw := range []string{"", "ftp://host", "https://user:password@host", "http://host/v1", "http://host?a=b", "http://host/#abc"} {
		if _, err := Origin(raw); err == nil { t.Errorf("accepted invalid origin %q", raw) }
	}
	for _, raw := range []string{"http://192.0.2.1:8000", "https://engine.example/", "http://[::1]:8000"} {
		if _, err := Origin(raw); err != nil { t.Errorf("rejected %q: %v", raw, err) }
	}
}

func TestSnapshotStale(t *testing.T) {
	c := New(Config{Nodes: []Node{{ID:"a", Kind:"gb10"}}})
	if got := c.Snapshot().Nodes[0].Status; got != "pending" { t.Fatalf("got %s", got) }
	c.samples[0].Status = "online"
	c.samples[0].ObservedAt = time.Now().Add(-time.Minute)
	if got := c.Snapshot().Nodes[0].Status; got != "stale" { t.Fatalf("got %s", got) }
	if c.samples[0].Status != "online" { t.Fatal("snapshot mutated stored status") }
}
