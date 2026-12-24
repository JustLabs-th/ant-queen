package integration

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"ant-queen/internal/app"
	"ant-queen/internal/config"
	"ant-queen/internal/gateway"
	"ant-queen/internal/store"
)

func deferSettlement(c *config.Config) { c.DeferredSettlement = true }

// balance reads the key's reserved and spent budget over every month.
func (f *fixture) balance() (reserved, spent int64) {
	f.t.Helper()
	if err := f.rt.Store.DB.QueryRow(context.Background(), `SELECT COALESCE(sum(reserved_microusd),0)::bigint,COALESCE(sum(spent_microusd),0)::bigint FROM budget_periods WHERE key_id=$1`, f.key.ID).Scan(&reserved, &spent); err != nil {
		f.t.Fatal(err)
	}
	return reserved, spent
}

func (f *fixture) wantBalance(reserved, spent int64) {
	f.t.Helper()
	if r, s := f.balance(); r != reserved || s != spent {
		f.t.Fatalf("reserved=%d spent=%d, want %d and %d", r, s, reserved, spent)
	}
}

func (f *fixture) stages(id string) (stages string) {
	f.t.Helper()
	if err := f.rt.Store.DB.QueryRow(context.Background(), `SELECT COALESCE(string_agg(stage,',' ORDER BY id),'') FROM capture_events WHERE request_id=$1`, id).Scan(&stages); err != nil {
		f.t.Fatal(err)
	}
	return stages
}

// open starts a request holding amount of the key's budget.
func (f *fixture) open(amount int64) store.Request {
	f.t.Helper()
	ctx := context.Background()
	r := store.Request{ID: store.ID(), KeyID: &f.key.ID}
	if err := f.rt.Store.StartRecording(ctx, &r, []byte("{}"), 30); err != nil {
		f.t.Fatal(err)
	}
	if err := f.rt.Store.Reserve(ctx, r.ID, f.key.ID, amount); err != nil {
		f.t.Fatal(err)
	}
	r.State, r.Status, r.UsageStatus = "completed", 200, "reported"
	return r
}

func (f *fixture) record(r store.Request) {
	f.t.Helper()
	if err := f.rt.Store.RecordAnswer(context.Background(), r, "", 0, store.CaptureEvent{Stage: "client_response", Payload: []byte("{}")}); err != nil {
		f.t.Fatal(err)
	}
}

func TestRecordHoldsTheReservationUntilSettled(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	r := f.open(1000)
	r.Cost = 17
	f.record(r)
	f.wantBalance(1000, 0)

	// Closing again, either way, charges and keeps nothing more.
	if err := f.rt.Store.RecordAnswer(ctx, r, "", 0, store.CaptureEvent{Stage: "client_response", Payload: []byte("{}")}); err == nil {
		t.Fatal("a second answer was accepted")
	}
	if stages := f.stages(r.ID); stages != "client_request,client_response" {
		t.Fatalf("stages %s", stages)
	}
	if err := f.rt.Store.Finish(ctx, r); err != nil {
		t.Fatal(err)
	}
	f.wantBalance(1000, 0)

	if n, err := f.rt.Store.SettlePending(ctx, f.key.ID); err != nil || n != 1 {
		t.Fatalf("settled=%d err=%v", n, err)
	}
	f.wantBalance(0, 17)
	if n, err := f.rt.Store.SettlePending(ctx, f.key.ID); err != nil || n != 0 {
		t.Fatalf("settled twice: %d err=%v", n, err)
	}
	f.wantBalance(0, 17)
}

func TestRecordChargesTheReservationWhenUsageIsUnknown(t *testing.T) {
	f := newFixture(t, nil)
	r := f.open(1000)
	r.UsageStatus = "unknown"
	f.record(r)
	if _, err := f.rt.Store.SettlePending(t.Context(), f.key.ID); err != nil {
		t.Fatal(err)
	}
	f.wantBalance(0, 1000)
	if got := f.waitRequest(r.ID, "completed"); got.UsageStatus != "estimated_unknown" || got.Cost != 1000 {
		t.Fatalf("%+v", got)
	}
}

func TestSettlingLeavesRunningRequestsAlone(t *testing.T) {
	f := newFixture(t, nil)
	f.open(1000)
	done := f.open(500)
	done.Cost = 5
	f.record(done)
	if err := f.rt.Store.SettleAllPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.wantBalance(1000, 5)
}

func TestSettlingAcrossMonthsAndSettlers(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	db := f.rt.Store.DB
	// More than one settlement statement's worth, half of it reserved last month.
	if _, err := db.Exec(ctx, `WITH r AS (
 INSERT INTO requests(id,key_id,state,finished_at,expires_at)
 SELECT 'bulk-'||n,$1,'completed',now(),now()+interval '1 day' FROM generate_series(1,1200) n RETURNING id
), p AS (
 INSERT INTO budget_periods(key_id,period,reserved_microusd)
 VALUES ($1,date_trunc('month',now())::date,60000),($1,(date_trunc('month',now())-interval '1 month')::date,60000)
), l AS (
 INSERT INTO usage_ledger(request_id,cost_microusd,status) SELECT id,3,'reported' FROM r
) SELECT 1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO budget_reservations(request_id,key_id,period,amount_microusd)
 SELECT 'bulk-'||n,$1,(date_trunc('month',now())-make_interval(months=>n%2))::date,100 FROM generate_series(1,1200) n`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	other, err := store.New(ctx, f.c.DatabaseURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.DB.Close()
	var wg sync.WaitGroup
	for i := range 8 {
		s := []*store.Store{f.rt.Store, other}[i%2]
		wg.Go(func() {
			s.SettleSoon(f.key.ID)
			if _, err := s.SettlePending(ctx, f.key.ID); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.rt.Store.WaitForSettling()
	other.WaitForSettling()
	f.wantBalance(0, 3600)
	var uneven int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM budget_periods WHERE key_id=$1 AND (reserved_microusd<>0 OR spent_microusd<>1800)`, f.key.ID).Scan(&uneven); err != nil || uneven != 0 {
		t.Fatalf("%d months do not add up, err=%v", uneven, err)
	}
}

func TestDeferredSettlementChargesLikeInline(t *testing.T) {
	const answered = "client_request,client_request_metadata,upstream_request,upstream_response_metadata,upstream_response,client_response"
	f := newFixture(t, deferSettlement)
	var spent int64
	for _, model := range []string{"fast", "quality"} {
		for _, stream := range []bool{false, true} {
			status, body, h := f.call("POST", "/v1/chat/completions", f.token, chat(model, stream), false)
			if status != 200 || !bytes.Contains(body, []byte("Hello")) {
				t.Fatalf("%d %s", status, body)
			}
			r := f.waitRequest(h.Get("X-Request-ID"), "completed")
			if r.UsageStatus != "reported" || r.Cost == 0 || r.Status != 200 {
				t.Fatalf("%+v", r)
			}
			if stages := f.stages(r.ID); !stream && stages != answered {
				t.Fatalf("stages %s", stages)
			}
			var state string
			var status2 int
			if err := f.rt.Store.DB.QueryRow(t.Context(), `SELECT state,http_status FROM request_attempts WHERE request_id=$1`, r.ID).Scan(&state, &status2); err != nil || state != "completed" || status2 != 200 {
				t.Fatalf("attempt %s %d err=%v", state, status2, err)
			}
			spent += r.Cost
		}
	}
	f.server.Close() // waits for the handlers, whose settlements then finish
	f.rt.Store.WaitForSettling()
	f.wantBalance(0, spent)
}

func TestRecordedChargesDoNotRefuseAnAffordableRequest(t *testing.T) {
	f := newFixture(t, deferSettlement)
	ctx := t.Context()
	// One request reserves 10000 + 100*2 on this model and costs 18.
	if _, err := f.rt.Store.DB.Exec(ctx, `UPDATE api_keys SET monthly_budget_microusd=10300 WHERE id=$1`, f.key.ID); err != nil {
		t.Fatal(err)
	}
	r := f.open(10200)
	r.Cost = 18
	f.record(r)
	status, body, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	if stages := f.stages(h.Get("X-Request-ID")); strings.Count(stages, "client_request,") != 1 || strings.Count(stages, "upstream_request") != 1 {
		t.Fatalf("admission kept twice: %s", stages)
	}

	// Money really spent, or held by a running request, still refuses.
	if _, err := f.rt.Store.SettlePending(ctx, f.key.ID); err != nil {
		t.Fatal(err)
	}
	f.open(100)
	calls := f.calls.Load()
	if status, _, _ = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false); status != 402 || f.calls.Load() != calls {
		t.Fatalf("status %d upstream %d", status, f.calls.Load()-calls)
	}
}

func TestDeferredSettlementNeverExceedsTheBudget(t *testing.T) {
	f := newFixture(t, deferSettlement)
	const budget = 10300 // room for one reservation at a time, six answers at most
	if _, err := f.rt.Store.DB.Exec(t.Context(), `UPDATE api_keys SET monthly_budget_microusd=$2 WHERE id=$1`, f.key.ID, budget); err != nil {
		t.Fatal(err)
	}
	if _, err := f.rt.Store.DB.Exec(t.Context(), `CREATE FUNCTION over_budget() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF NEW.reserved_microusd<0 OR NEW.reserved_microusd+NEW.spent_microusd>10300 THEN RAISE 'over budget'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER over_budget BEFORE INSERT OR UPDATE ON budget_periods FOR EACH ROW EXECUTE FUNCTION over_budget()`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				req, _ := http.NewRequest("POST", f.server.URL+"/v1/chat/completions", strings.NewReader(chat("fast", false)))
				req.Header.Set("Authorization", "Bearer "+f.token)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				resp.Body.Close()
				if resp.StatusCode != 200 && resp.StatusCode != 402 {
					t.Errorf("status %d", resp.StatusCode)
				}
			}
		})
	}
	wg.Wait()
	f.server.Close()
	f.rt.Store.WaitForSettling()
	f.wantBalance(0, int64(f.calls.Load())*18)
	if f.calls.Load() == 0 {
		t.Fatal("nothing was admitted")
	}
}

func TestWorkerSettlesWhatAStoppedGatewayRecorded(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	r := f.open(1000)
	r.Cost = 17
	f.record(r) // and the process ends here
	if _, err := f.rt.Store.DB.Exec(ctx, `UPDATE requests SET last_activity_at=now()-interval '1 hour' WHERE id=$1`, r.ID); err != nil {
		t.Fatal(err)
	}
	w := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
	for range 2 {
		if err := w.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.wantBalance(0, 17) // the usage that was recorded, not the reservation
	f.waitRequest(r.ID, "completed")
}

func TestExpiryWaitsForSettlement(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	db := f.rt.Store.DB
	r := f.open(1000)
	r.Cost = 17
	f.record(r)
	if _, err := db.Exec(ctx, `UPDATE requests SET expires_at=now()-interval '1 hour' WHERE id=$1`, r.ID); err != nil {
		t.Fatal(err)
	}
	// Settlement fails, so the tick may not get as far as deleting what it still needs.
	if _, err := db.Exec(ctx, `ALTER TABLE budget_periods ADD CONSTRAINT fail_settlement CHECK (spent_microusd<>17)`); err != nil {
		t.Fatal(err)
	}
	w := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
	if err := w.Tick(ctx); err == nil {
		t.Fatal("settlement failure ignored")
	}
	if _, err := f.rt.Store.Request(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE budget_periods DROP CONSTRAINT fail_settlement`); err != nil {
		t.Fatal(err)
	}
	if err := w.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantBalance(0, 17)
	if _, err := f.rt.Store.Request(ctx, r.ID); err == nil {
		t.Fatal("an expired, settled request was kept")
	}
}

// Whatever part of the answer's commit fails, the client must not get the answer and the request must not look
// answered. The provider was called, so the reservation is charged.
func TestAnswerIsWithheldWhenItsCommitFails(t *testing.T) {
	for name, constraint := range map[string]string{
		"capture": `ALTER TABLE capture_events ADD CONSTRAINT fail_answer CHECK (stage<>'client_response')`,
		"ledger":  `ALTER TABLE usage_ledger ADD CONSTRAINT fail_answer CHECK (cost_microusd<>18)`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, deferSettlement)
			if _, err := f.rt.Store.DB.Exec(t.Context(), constraint); err != nil {
				t.Fatal(err)
			}
			status, body, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
			if status != 503 || bytes.Contains(body, []byte("Hello")) {
				t.Fatalf("%d %s", status, body)
			}
			r := f.waitRequest(h.Get("X-Request-ID"), "incomplete")
			if r.Error != "capture_unavailable" || r.UsageStatus != "estimated_unknown" {
				t.Fatalf("%+v", r)
			}
			if stages := f.stages(r.ID); stages != "client_request,client_request_metadata,upstream_request" {
				t.Fatalf("half an answer was kept: %s", stages)
			}
			f.server.Close()
			f.rt.Store.WaitForSettling()
			f.wantBalance(0, 10200)
		})
	}
}

type brokenClient struct{ http.ResponseWriter }

func (brokenClient) Write([]byte) (int, error) { return 0, errors.New("client went away") }

func TestUndeliveredAnswerIsIncompleteAndChargedItsUsage(t *testing.T) {
	f := newFixture(t, deferSettlement)
	g := gateway.New(f.c, f.rt.Store, f.rt.Quota, prometheus.NewRegistry())
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(chat("fast", false)))
	req.Header.Set("Authorization", "Bearer "+f.token)
	g.Chat(brokenClient{w}, req)
	r := f.waitRequest(w.Header().Get("X-Request-ID"), "incomplete")
	if r.Error != "response_interrupted" || r.UsageStatus != "reported" || r.Cost != 18 {
		t.Fatalf("%+v", r)
	}
	f.rt.Store.WaitForSettling()
	f.wantBalance(0, 18)
}
