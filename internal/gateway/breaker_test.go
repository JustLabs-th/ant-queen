package gateway

import (
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestCircuitProbe(t *testing.T) {
	b := newBreaker(prometheus.NewRegistry())
	now := time.Unix(1800000000, 0)
	b.now = func() time.Time { return now }
	k := deployment{provider: "p", model: "a"}
	take := func() *permit {
		p, d := b.acquire(k)
		if p == nil {
			t.Fatalf("unexpected pause %s", d)
		}
		return p
	}
	stale := take()
	for i := 0; i < 4; i++ {
		take().reject(401, "60")
	}
	take().reject(500, "")
	take().finish(healthy, 0)
	for i := 0; i < 3; i++ {
		take().reject(503, "")
	}
	stale.finish(healthy, 0)
	if p, d := b.acquire(k); p != nil || d != 30*time.Second {
		t.Fatal("expected pause", d)
	}
	if p, _ := b.acquire(deployment{provider: "p", model: "b"}); p == nil {
		t.Fatal("unrelated model paused")
	}
	now = now.Add(pauseDuration)
	out := make(chan *permit, 64)
	for i := 0; i < 64; i++ {
		go func() { p, _ := b.acquire(k); out <- p }()
	}
	var winner *permit
	for i := 0; i < 64; i++ {
		if p := <-out; p != nil {
			if winner != nil {
				t.Fatal("multiple probes")
			}
			winner = p
		}
	}
	if winner == nil {
		t.Fatal("no probe")
	}
	winner.finish(ignored, 0)
	take().finish(unhealthy, 0)
	if p, _ := b.acquire(k); p != nil {
		t.Fatal("failed probe did not reopen")
	}
	now = now.Add(pauseDuration)
	take().finish(healthy, 0)
	a, c := take(), take()
	a.finish(healthy, 0)
	c.finish(healthy, 0)
}

func TestProviderPause(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for _, tc := range []struct {
		code    int
		value   string
		seconds int
	}{
		{429, "15", 15}, {503, now.Add(time.Minute).Format(http.TimeFormat), 60}, {429, "18446744073709551615", 300}, {503, "invalid", 0}, {400, "20", 0}, {502, "15", 0},
	} {
		b := newBreaker(prometheus.NewRegistry())
		b.now = func() time.Time { return now }
		p, _ := b.acquire(deployment{})
		p.reject(tc.code, tc.value)
		if _, d := b.acquire(deployment{}); d != time.Duration(tc.seconds)*time.Second {
			t.Errorf("%+v: %s", tc, d)
		}
	}
}

func TestAdaptiveRanking(t *testing.T) {
	b := newBreaker(prometheus.NewRegistry())
	now := time.Unix(1800000000, 0)
	b.now = func() time.Time { return now }
	pick := func(adaptive, stream bool, want string) *permit {
		t.Helper()
		routes := make([]route, 2)
		routes[0].model.Provider = "a"
		routes[1].model.Provider = "b"
		p, _ := b.choose(routes, adaptive, stream)
		if p == nil || p.key.provider != want || routes[0].model.Provider != want || routes[1].model.Provider == want {
			t.Fatalf("expected %s first, got %v", want, routes)
		}
		p.started = now
		return p
	}
	a := pick(true, false, "a")
	other := pick(true, false, "b")
	other.finish(ignored, 0)
	now = now.Add(150 * time.Millisecond)
	a.finish(healthy, 0)
	b1 := pick(true, false, "b")
	now = now.Add(100 * time.Millisecond)
	b1.finish(healthy, 0)
	pick(false, false, "a").finish(ignored, 0)
	pick(true, true, "a").finish(ignored, 0)
	busy := pick(true, false, "b")
	pick(true, false, "a").finish(ignored, 0)
	busy.finish(unhealthy, 0)
	pick(true, false, "a").finish(ignored, 0)
	now = now.Add(2 * time.Minute)
	pick(true, false, "a").finish(healthy, 0)
	pick(true, false, "b").finish(healthy, 0)
}

func TestProviderCapacityConcurrent(t *testing.T) {
	b := newBreaker(prometheus.NewRegistry())
	b.limits = map[string]int{"gpu": 3}
	results := make(chan *permit, 64)
	for i := 0; i < 64; i++ {
		go func() { p, _ := b.acquire(deployment{provider: "gpu", model: []string{"a", "b"}[i%2]}); results <- p }()
	}
	var held []*permit
	for i := 0; i < 64; i++ {
		if p := <-results; p != nil {
			held = append(held, p)
		}
	}
	if len(held) != 3 {
		t.Fatalf("admitted %d, want 3", len(held))
	}
	for _, p := range held {
		p.finish(ignored, 0)
		p.finish(ignored, 0)
	}
	if b.running["gpu"] != 0 {
		t.Fatal("capacity leak")
	}
}
