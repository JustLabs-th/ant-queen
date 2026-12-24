package integration

import (
	"sync"
	"testing"

	"ant-queen/internal/store"
)

func TestConcurrentFinishAndLedgerRollback(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	s := f.rt.Store
	r := store.Request{ID: store.ID(), KeyID: &f.key.ID}
	if err := s.Start(ctx, r, []byte("{}"), 30); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(ctx, r.ID, f.key.ID, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(ctx, r.ID, f.key.ID, 1000); err == nil {
		t.Fatal("duplicate reservation")
	}
	r.State, r.Status, r.Cost, r.UsageStatus = "completed", 200, 17, "reported"
	verify := func(wantReserved, wantSpent, wantRows int) {
		t.Helper()
		var reserved, spent, rows int
		err := s.DB.QueryRow(ctx, `SELECT reserved_microusd,spent_microusd,(SELECT count(*) FROM usage_ledger WHERE request_id=$2) FROM budget_periods WHERE key_id=$1`, f.key.ID, r.ID).Scan(&reserved, &spent, &rows)
		if err != nil || reserved != wantReserved || spent != wantSpent || rows != wantRows {
			t.Fatalf("reserved=%d spent=%d ledger=%d err=%v", reserved, spent, rows, err)
		}
	}
	verify(1000, 0, 0)
	if _, err := s.DB.Exec(ctx, `ALTER TABLE usage_ledger ADD CONSTRAINT fail_ledger CHECK (cost_microusd <> 17)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(ctx, r); err == nil {
		t.Fatal("ledger failure ignored")
	}
	verify(1000, 0, 0)
	if _, err := s.DB.Exec(ctx, `ALTER TABLE usage_ledger DROP CONSTRAINT fail_ledger`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := s.Finish(ctx, r); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	verify(0, 17, 1)
}

func TestAttemptCaptureRollbackPreventsDispatch(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	if _, err := f.rt.Store.DB.Exec(ctx, `ALTER TABLE capture_events ADD CONSTRAINT fail_outgoing CHECK(stage<>'upstream_request')`); err != nil {
		t.Fatal(err)
	}
	status, _, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 503 || f.calls.Load() != 0 {
		t.Fatalf("status %d upstream %d", status, f.calls.Load())
	}
	r := f.waitRequest(h.Get("X-Request-ID"), "failed")
	var n int
	if err := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM request_attempts WHERE request_id=$1`, r.ID).Scan(&n); err != nil || n != 0 || r.Cost != 0 {
		t.Fatalf("partial attempt count=%d cost=%d err=%v", n, r.Cost, err)
	}
}

func TestAdmissionBudgetDenialKeepsOnlyInboundAndRefusal(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	db := f.rt.Store.DB
	if _, err := db.Exec(ctx, `UPDATE api_keys SET monthly_budget_microusd=1 WHERE id=$1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	status, _, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 402 || f.calls.Load() != 0 {
		t.Fatalf("status %d upstream %d", status, f.calls.Load())
	}
	r := f.waitRequest(h.Get("X-Request-ID"), "rejected")
	var stages string
	var reservations, attempts int
	err := db.QueryRow(ctx, `SELECT string_agg(stage,',' ORDER BY id),
 (SELECT count(*) FROM budget_reservations WHERE request_id=$1),
 (SELECT count(*) FROM request_attempts WHERE request_id=$1)
 FROM capture_events WHERE request_id=$1`, r.ID).Scan(&stages, &reservations, &attempts)
	if err != nil || stages != "client_request,client_request_metadata,client_response" || reservations != 0 || attempts != 0 {
		t.Fatalf("stages=%s reservations=%d attempts=%d err=%v", stages, reservations, attempts, err)
	}
}
