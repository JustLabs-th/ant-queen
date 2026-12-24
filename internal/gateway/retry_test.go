package gateway

import (
	"github.com/prometheus/client_golang/prometheus"
	"testing"
	"time"
)

func TestRetryBudgetBurstAndRefill(t *testing.T) {
	b := newRetryBudget(2, prometheus.NewRegistry())
	now := time.Unix(1800000000, 0)
	results := make(chan bool, 64)
	for i := 0; i < 64; i++ {
		go func() { results <- b.take(now) }()
	}
	allowed := 0
	for i := 0; i < 64; i++ {
		if <-results {
			allowed++
		}
	}
	if allowed != 2 {
		t.Fatal(allowed)
	}
	if b.take(now.Add(15*time.Second)) || !b.take(now.Add(30*time.Second)) || b.take(now.Add(31*time.Second)) {
		t.Fatal("bad refill")
	}
	later := now.Add(time.Hour)
	if !b.take(later) || !b.take(later) || b.take(later) {
		t.Fatal("burst exceeded")
	}
}
