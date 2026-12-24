package store

import (
	"context"
	"errors"
	"testing"
)

func TestCanceledBillLeavesQueueBeforeDispatch(t *testing.T) {
	s := &Store{}
	s.billing.waiting = map[string][]*billingOp{"busy": nil}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.bill(ctx, "busy", "", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("bill: %v", err)
	}
	if pending := s.billing.waiting["busy"]; len(pending) != 1 || pending[0] != nil {
		t.Fatal("canceled operation still queued")
	}
}

func TestBillingQueueDrainsFIFOAndReleasesKey(t *testing.T) {
	q := billingQueue{waiting: make(map[string][]*billingOp)}
	var ops [34]billingOp
	for i := range ops[:33] {
		q.waiting["hot"] = append(q.waiting["hot"], &ops[i])
	}
	q.waiting["other"] = nil
	first := q.take("hot")
	if len(first) != 16 || cap(first) != 16 {
		t.Fatalf("first batch len=%d cap=%d", len(first), cap(first))
	}
	q.waiting["hot"] = append(q.waiting["hot"], &ops[33])
	for i, group := range [][]*billingOp{first, q.take("hot"), q.take("hot")} {
		if len(group) != min(16, len(ops)-16*i) {
			t.Fatalf("batch %d length %d", i, len(group))
		}
		for j, op := range group {
			if op != &ops[16*i+j] {
				t.Fatalf("batch %d item %d out of order", i, j)
			}
		}
	}
	if _, owned := q.waiting["hot"]; !owned {
		t.Fatal("released key before last commit")
	}
	if q.take("hot") != nil {
		t.Fatal("duplicate batch")
	}
	if _, owned := q.waiting["hot"]; owned {
		t.Fatal("idle queue retained key")
	}
	if _, owned := q.waiting["other"]; !owned {
		t.Fatal("released unrelated key")
	}
}
