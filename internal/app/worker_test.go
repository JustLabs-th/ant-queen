package app

import (
	"context"
	"errors"
	"testing"
)

func TestDrainRunsUntilNothingIsLeft(t *testing.T) {
	left := 60
	e := drain(context.Background(), func(context.Context) (bool, error) {
		if left == 0 {
			return false, nil
		}
		left--
		return true, nil
	})
	if e != nil || left != 0 {
		t.Fatalf("left %d, error %v", left, e)
	}
}

func TestDrainStopsAtAnErrorOrWhenCancelled(t *testing.T) {
	broken := errors.New("storage unavailable")
	calls := 0
	if e := drain(context.Background(), func(context.Context) (bool, error) { calls++; return true, broken }); !errors.Is(e, broken) || calls != 1 {
		t.Fatalf("calls %d, error %v", calls, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls = 0
	e := drain(ctx, func(context.Context) (bool, error) {
		calls++
		if calls == 3 {
			cancel()
		}
		return true, nil
	})
	if !errors.Is(e, context.Canceled) || calls != 3 {
		t.Fatalf("calls %d, error %v", calls, e)
	}
}
