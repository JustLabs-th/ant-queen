package gateway

import (
	"ant-queen/internal/store"
	"os"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/quota"
	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

func TestSharedRouting(t *testing.T) {
	db := miniredis.RunT(t)
	now := time.Now()
	db.SetTime(now)
	makeGateway := func(group string) *Gateway {
		client := redis.NewClient(&redis.Options{Addr: db.Addr()})
		t.Cleanup(func() { client.Close() })
		return New(config.Config{RoutingGroup: group, RequestTimeout: time.Second, ProviderInflight: map[string]int{"gpu": 1}, RetryBudgetPerMinute: 1}, nil, &quota.Limiter{Client: client}, prometheus.NewRegistry())
	}
	a, b := makeGateway("prod"), makeGateway("prod")
	take := func(g *Gateway, retry bool, want int64) *permit {
		t.Helper()
		p, _ := g.breaker.acquire(deployment{provider: "gpu"})
		status, _, err := g.claim(t.Context(), p, retry)
		if err != nil || status != want {
			t.Fatalf("got %d %v want %d", status, err, want)
		}
		if status != admitted {
			p.finish(ignored, 0)
		}
		return p
	}
	lost := take(a, false, admitted)
	take(b, true, atCapacity)
	take(makeGateway("dev"), false, admitted).finish(healthy, 0)
	now = now.Add(32 * time.Second)
	db.SetTime(now)
	db.FastForward(32 * time.Second)
	next := take(b, true, admitted)
	lost.finish(unhealthy, time.Minute)
	take(a, false, atCapacity)
	next.finish(healthy, 0)
	take(a, true, outOfRetries)
	for _, g := range []*Gateway{a, b, a} {
		take(g, false, admitted).finish(unhealthy, 0)
	}
	take(b, false, pausedRoute)
	now = now.Add(31 * time.Second)
	db.SetTime(now)
	db.FastForward(31 * time.Second)
	probe := take(b, false, admitted)
	take(a, false, pausedRoute)
	probe.finish(healthy, 0)
	take(a, false, admitted).finish(ignored, 0)
	now = now.Add(31 * time.Second)
	db.SetTime(now)
	take(a, true, admitted).finish(healthy, 0)
}

// Set TEST_ROUTING_REDIS_ADDR to exercise the same Lua scripts on a disposable Redis.
func TestSharedCapacityContention(t *testing.T) {
	addr := os.Getenv("TEST_ROUTING_REDIS_ADDR")
	if addr == "" {
		addr = miniredis.RunT(t).Addr()
	}
	c := config.Config{RoutingGroup: store.ID(), RequestTimeout: time.Minute, ProviderInflight: map[string]int{"gpu": 3}}
	var nodes []*Gateway
	for i := 0; i < 2; i++ {
		client := redis.NewClient(&redis.Options{Addr: addr})
		t.Cleanup(func() { client.Close() })
		nodes = append(nodes, New(c, nil, &quota.Limiter{Client: client}, prometheus.NewRegistry()))
	}
	results := make(chan *permit, 64)
	for i := 0; i < 64; i++ {
		go func() {
			g := nodes[i%2]
			p, _ := g.breaker.acquire(deployment{provider: "gpu"})
			status, _, err := g.claim(t.Context(), p, false)
			if err != nil || (status != admitted && status != atCapacity) {
				t.Errorf("claim: %v %v", status, err)
			}
			if status != admitted || err != nil {
				p.finish(ignored, 0)
				p = nil
			}
			results <- p
		}()
	}
	var held []*permit
	for i := 0; i < 64; i++ {
		if p := <-results; p != nil {
			held = append(held, p)
		}
	}
	if len(held) != 3 {
		t.Fatalf("admitted %d", len(held))
	}
	for _, p := range held {
		p.finish(unhealthy, 0)
	}
	models := map[string]config.Model{"alias": {Provider: "gpu"}}
	health, err := nodes[1].CatalogHealth(t.Context(), models, nil)
	if err != nil || health["alias"].State != "paused" {
		t.Fatalf("shared health %v %v", health, err)
	}
}
