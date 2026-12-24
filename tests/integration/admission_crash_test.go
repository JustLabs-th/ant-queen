package integration

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/app"
	"ant-queen/internal/capture"
	"ant-queen/internal/store"
)

// Exit without running cleanup or Finish. The parent owns the disposable
// schema and the mock provider, so both survive the child.
func TestAdmissionCrash(t *testing.T) {
	if phase := os.Getenv("AQ_TEST_CRASH_PHASE"); phase != "" {
		ctx := t.Context()
		cipher, err := capture.NewCipher(os.Getenv("AQ_TEST_CIPHER"))
		if err != nil {
			t.Fatal(err)
		}
		s, err := store.New(ctx, os.Getenv("AQ_TEST_DSN"), cipher)
		if err != nil {
			t.Fatal(err)
		}
		key, err := s.FindKey(ctx, os.Getenv("AQ_TEST_TOKEN"))
		if err != nil {
			t.Fatal(err)
		}
		r := store.Request{ID: os.Getenv("AQ_TEST_ID"), KeyID: &key.ID, Model: "fast", Provider: "openai"}
		if phase == "before" {
			os.Exit(23)
		}
		body := chat("mock-openai", false)
		_, created, err := s.AdmitAttempt(ctx, &r, "mock-openai", 1000, []byte(body), []byte(chat("fast", false)), []byte("{}"), 30)
		if phase == "during" {
			if err == nil || created || !strings.Contains(err.Error(), "57P01") {
				t.Fatalf("unexpected admission result %v %v", created, err)
			}
			os.Exit(23)
		}
		if err != nil || !created {
			t.Fatalf("admission %v %v", created, err)
		}
		if phase == "dispatched" {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, os.Getenv("AQ_TEST_UPSTREAM")+"/v1/chat/completions", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer upstream-secret")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 200 {
				t.Fatal(resp.StatusCode)
			}
		}
		os.Exit(23)
	}
	for _, phase := range []string{"before", "during", "committed", "dispatched"} {
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			db := f.rt.Store.DB
			if phase == "during" {
				// The reservation exists inside this transaction when the trigger fires.
				_, err := db.Exec(ctx, `CREATE FUNCTION abort_reservation() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN PERFORM pg_terminate_backend(pg_backend_pid()); RETURN NEW; END $$;
    CREATE TRIGGER fail_admission AFTER INSERT ON budget_reservations FOR EACH ROW EXECUTE FUNCTION abort_reservation()`)
				if err != nil {
					t.Fatal(err)
				}
			}
			id := store.ID()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAdmissionCrash$")
			cmd.Env = append(os.Environ(), "AQ_TEST_CRASH_PHASE="+phase, "AQ_TEST_ID="+id, "AQ_TEST_TOKEN="+f.token, "AQ_TEST_DSN="+f.c.DatabaseURL, "AQ_TEST_CIPHER="+f.c.EncryptionKey, "AQ_TEST_UPSTREAM="+f.up.URL)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("child exit %v %s", err, output)
			}
			var stages string
			var requests, reservations, attempts, ledger, reserved, spent int
			check := func() {
				t.Helper()
				err := db.QueryRow(ctx, `SELECT
     (SELECT count(*) FROM requests WHERE id=$1),
     (SELECT count(*) FROM budget_reservations WHERE request_id=$1),
     (SELECT count(*) FROM request_attempts WHERE request_id=$1),
     (SELECT count(*) FROM usage_ledger WHERE request_id=$1),
     COALESCE((SELECT reserved_microusd FROM budget_periods WHERE key_id=$2),0),
     COALESCE((SELECT spent_microusd FROM budget_periods WHERE key_id=$2),0),
     COALESCE((SELECT string_agg(stage,',' ORDER BY id) FROM capture_events WHERE request_id=$1),'')`, id, f.key.ID).Scan(&requests, &reservations, &attempts, &ledger, &reserved, &spent, &stages)
				if err != nil {
					t.Fatal(err)
				}
			}
			check()
			if phase == "before" || phase == "during" {
				if requests+reservations+attempts+ledger+reserved+spent != 0 || stages != "" || f.calls.Load() != 0 {
					t.Fatal("partial admission survived")
				}
				return
			}
			if requests != 1 || reservations != 1 || attempts != 1 || reserved != 1000 || spent != 0 || ledger != 0 || stages != "client_request,client_request_metadata,upstream_request" {
				t.Fatalf("incomplete committed journal %q", stages)
			}
			if _, err := db.Exec(ctx, `UPDATE requests SET last_activity_at=now()-interval '1 hour' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
			w := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
			for range 2 {
				if err := w.Tick(ctx); err != nil {
					t.Fatal(err)
				}
			}
			r := f.waitRequest(id, "interrupted")
			check()
			calls := int64(0)
			if phase == "dispatched" {
				calls = 1
			}
			if int64(f.calls.Load()) != calls || ledger != 1 || spent != 1000 || reserved != 0 || r.UsageStatus != "estimated_unknown" {
				t.Fatalf("calls=%d ledger=%d spent=%d reserved=%d usage=%s", f.calls.Load(), ledger, spent, reserved, r.UsageStatus)
			}
		})
	}
}
