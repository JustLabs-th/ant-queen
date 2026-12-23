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

func TestParseSampleKeepsDeviceIdentity(t *testing.T) {
	uuid := "GPU-5b7f1c3e-1111-2222-3333-444455556666"
	s := ParseSample(Node{ID: "a", Kind: "nvidia"}, "GPU\n"+
		"NVIDIA RTX, 1, 40, 90, 24576, 100, 1, "+uuid+", 00000000:41:00.0\n"+
		"NVIDIA RTX, 1, 40, 90, 24576, 100, [N/A], [N/A], [N/A]\n", time.Now())
	if len(s.GPUs) != 2 {
		t.Fatalf("%+v", s.GPUs)
	}
	g := s.GPUs[0]
	if g.Index == nil || *g.Index != 1 || g.UUID != uuid || g.PCIBusID != "00000000:41:00.0" {
		t.Fatalf("%+v", g)
	}
	if g = s.GPUs[1]; g.Index != nil || g.UUID != "" || g.PCIBusID != "" {
		t.Fatalf("an unreported identity must stay empty: %+v", g)
	}
}

func TestFailedReadingKeepsTheLastWorkingOne(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	online := Sample{ID: "a", Status: "online", ObservedAt: at, GPUs: []GPU{{Name: "NVIDIA RTX"}}}
	offline := Sample{ID: "a", Status: "offline", ObservedAt: time.Now()}
	first := offline.withLastReading(online)
	second := offline.withLastReading(first)
	for _, s := range []Sample{first, second} {
		if s.Status != "offline" || len(s.GPUs) != 0 || s.Last == nil || !s.Last.ObservedAt.Equal(at) || s.Last.Last != nil {
			t.Fatalf("%+v", s)
		}
	}
	if s := online.withLastReading(second); s.Last != nil {
		t.Fatal("a working reading must not carry an old one")
	}
	if s := offline.withLastReading(Sample{ID: "a", Status: "pending"}); s.Last != nil {
		t.Fatal("a machine that was never read has no last reading")
	}
}
