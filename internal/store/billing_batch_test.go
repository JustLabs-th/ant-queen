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
