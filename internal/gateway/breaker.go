package gateway

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"ant-queen/internal/config"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	failureLimit     = 3
	pauseDuration    = 30 * time.Second
	maxProviderPause = 5 * time.Minute
)

// Aliases of the same deployment share health. A remapped endpoint or a
// different model has independent state. Never retain API keys here.
type deployment struct{ provider, endpoint, kind, model string }

func deploymentOf(m config.Model, p config.Provider) deployment {
	return deployment{m.Provider, strings.TrimRight(p.BaseURL, "/"), p.Type, m.Model}
}

type circuit struct {
	active   int
	latency  [2]time.Duration
	sampled  [2]time.Time
	failures int
	until    time.Time
	probe    bool
	last     time.Time
}

type circuitBreaker struct {
	limits  map[string]int
	running map[string]int
	mu      sync.Mutex
	entries map[deployment]*circuit
	now     func() time.Time
	sweep   time.Time
	events  *prometheus.CounterVec
}

func newBreaker(reg *prometheus.Registry) *circuitBreaker {
	events := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "gateway_circuit_events_total", Help: "Circuit transitions and skipped route candidates."}, []string{"event"})
	reg.MustRegister(events)
	return &circuitBreaker{running: make(map[string]int), entries: make(map[deployment]*circuit), now: time.Now, events: events}
}

func (c *circuit) wait(now time.Time) time.Duration {
	if c == nil {
		return 0
	}
	if c.probe {
		return time.Second
	}
	return max(0, c.until.Sub(now))
}

func (b *circuitBreaker) full(provider string) bool {
	limit := b.limits[provider]
	return limit > 0 && b.running[provider] >= limit
}

// Filter before reserving budget. Recheck capacity atomically at dispatch.
func (b *circuitBreaker) filter(routes []route) ([]route, time.Duration, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	available := routes[:0]
	busy := false
	var wait time.Duration
	for _, r := range routes {
		d := b.entries[deploymentOf(r.model, r.provider)].wait(now)
		if d == 0 {
			if b.full(r.model.Provider) {
				busy = true
				b.events.WithLabelValues("capacity_skipped").Inc()
				continue
			}
			available = append(available, r)
			continue
		}
		b.events.WithLabelValues("skipped").Inc()
		if wait == 0 || d < wait {
			wait = d
		}
	}
	return available, wait, busy
}

type permit struct {
	releaseShared func(outcome, time.Duration)
	breaker       *circuitBreaker
	key           deployment
	state         *circuit
	mode          int
	started       time.Time
	elapsed       time.Duration
}

func (b *circuitBreaker) acquire(key deployment) (*permit, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.acquireLocked(key, b.now(), 0)
}

// choose ranks only pre-authorized, reserved candidates. Claim the slot
// under the same lock so concurrent arrivals see the updated load.
func (b *circuitBreaker) choose(routes []route, adaptive, stream bool) (*permit, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	mode := 0
	if stream {
		mode = 1
	}
	best := 0
	if adaptive && len(routes) > 1 {
		var lowest time.Duration
		for i, r := range routes {
			c := b.entries[deploymentOf(r.model, r.provider)]
			if c.wait(now) > 0 || b.full(r.model.Provider) {
				continue
			}
			// Sample idle unknown or stale routes once per minute under traffic.
			score := 25 * time.Millisecond
			if c != nil {
				if c.latency[mode] > 0 && now.Sub(c.sampled[mode]) < time.Minute {
					score = c.latency[mode]
				} else if c.active > 0 || c.failures > 0 {
					score = time.Second
				}
				score *= time.Duration(1+c.active) * time.Duration(1+2*c.failures)
				// A single old failure must not starve an otherwise idle route.
				if c.active == 0 && now.Sub(c.last) >= time.Minute {
					score = 25 * time.Millisecond
				}
				// Give a recovered route one real probe, even under steady low load.
				if !c.until.IsZero() {
					score = 0
				}
			}
			if lowest == 0 || score < lowest {
				best, lowest = i, score
			}
			if score == 0 {
				break
			}
		}
	}
	target := routes[best]
	copy(routes[1:best+1], routes[:best])
	routes[0] = target
	return b.acquireLocked(deploymentOf(target.model, target.provider), now, mode)
}

func (b *circuitBreaker) acquireLocked(key deployment, now time.Time, mode int) (*permit, time.Duration) {
	if !now.Before(b.sweep) {
		for k, c := range b.entries {
			if c.active == 0 && !c.probe && now.Sub(c.last) > 15*time.Minute {
				delete(b.entries, k)
			}
		}
		b.sweep = now.Add(time.Minute)
	}
	c := b.entries[key]
	if d := c.wait(now); d > 0 {
		b.events.WithLabelValues("skipped").Inc()
		return nil, d
	}
	// nil permit with zero wait denotes capacity, not a circuit pause.
	if b.full(key.provider) {
		b.events.WithLabelValues("capacity_skipped").Inc()
		return nil, 0
	}
	if b.limits[key.provider] > 0 {
		b.running[key.provider]++
	}
	if c == nil {
		c = &circuit{}
		b.entries[key] = c
	}
	c.last = now
	if !c.until.IsZero() {
		c.probe = true
		b.events.WithLabelValues("probe").Inc()
	}
	c.active++
	return &permit{breaker: b, key: key, state: c, mode: mode}, 0
}

type outcome int

const (
	ignored outcome = iota
	healthy
	unhealthy
)

// The request goroutine owns the permit. Replacing the entry on opening a
// circuit invalidates late responses from the previous generation.
func (p *permit) finish(result outcome, delay time.Duration) {
	if p == nil || p.state == nil {
		return
	}
	b, c := p.breaker, p.state
	p.state = nil
	if p.releaseShared != nil {
		p.releaseShared(result, delay)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c.active--
	if b.limits[p.key.provider] > 0 {
		b.running[p.key.provider]--
	}
	if b.entries[p.key] != c {
		return
	}
	now := b.now()
	c.last = now
	switch result {
	case ignored:
		c.probe = false
	case healthy:
		if !p.started.IsZero() {
			sample := p.elapsed
			if sample <= 0 {
				sample = now.Sub(p.started)
			}
			sample = min(30*time.Second, max(50*time.Millisecond, sample))
			if prev := c.latency[p.mode]; prev > 0 {
				sample = (3*prev + sample) / 4
			}
			c.latency[p.mode] = sample
			c.sampled[p.mode] = now
		}
		if c.probe {
			b.events.WithLabelValues("recovered").Inc()
		}
		c.failures = 0
		c.probe = false
		c.until = time.Time{}
	case unhealthy:
		c.failures++
		if p.releaseShared != nil {
			c.failures = min(c.failures, failureLimit)
			return
		}
		if c.probe || c.failures >= failureLimit || delay > 0 {
			if delay <= 0 {
				delay = pauseDuration
			}
			b.entries[p.key] = &circuit{until: now.Add(delay), last: now}
			b.events.WithLabelValues("opened").Inc()
		}
	}
}

func retryDelay(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(maxProviderPause/time.Second))) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil {
		return min(maxProviderPause, max(0, date.Sub(now)))
	}
	return 0
}

func (p *permit) reject(status int, header string) {
	switch {
	case status == 429 || status == 503:
		p.finish(unhealthy, retryDelay(header, p.breaker.now()))
	case status >= 500 && status < 600:
		p.finish(unhealthy, 0)
	default:
		p.finish(ignored, 0)
	}
}

type RouteHealth struct {
	State   string    `json:"state"`
	RetryAt time.Time `json:"retry_at"`
}

// RouteHealth reports only paused or recovering aliases on this gateway.
func (g *Gateway) RouteHealth(models map[string]config.Model, providers map[string]config.Provider) map[string]RouteHealth {
	b := g.breaker
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	out := map[string]RouteHealth{}
	for alias, m := range models {
		c := b.entries[deploymentOf(m, providers[m.Provider])]
		if c == nil || c.until.IsZero() {
			continue
		}
		state := "paused"
		if c.probe {
			state = "probing"
		} else if !now.Before(c.until) {
			state = "awaiting_probe"
		}
		out[alias] = RouteHealth{state, c.until}
	}
	return out
}
