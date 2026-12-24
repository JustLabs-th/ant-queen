package gateway

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// A process-wide token bucket bounds extra load even across many different
// keys and models. It never queues retries or throttles the first attempt.
type retryBudget struct {
	mu               sync.Mutex
	capacity, tokens float64
	last             time.Time
	events           *prometheus.CounterVec
}

func newRetryBudget(limit int, reg *prometheus.Registry) *retryBudget {
	if limit <= 0 {
		limit = 60
	}
	events := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "gateway_retry_budget_total", Help: "Extra inference attempts allowed or denied by the retry budget."}, []string{"result"})
	reg.MustRegister(events)
	return &retryBudget{capacity: float64(limit), tokens: float64(limit), events: events}
}

func (b *retryBudget) take(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.After(b.last) {
		b.tokens = min(b.capacity, b.tokens+now.Sub(b.last).Minutes()*b.capacity)
		b.last = now
	}
	if b.tokens < 1 {
		b.events.WithLabelValues("denied").Inc()
		return false
	}
	b.tokens--
	b.events.WithLabelValues("allowed").Inc()
	return true
}
