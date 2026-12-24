package store

// Closing a request and settling its reservation.
//
// Closing writes what one request used on rows that belong to that request alone. Settling moves the amount
// from the key's reserved balance to its spent balance, on a row every request of the key shares. FinishWithAttempt
// does both in one statement. RecordAnswer closes in the commit that keeps the answer, and leaves the reservation
// holding its full amount until SettleSoon or SettlePending moves it, many requests at a time
// (docs/gateway-settlement-proposal.md).

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// A request is closed once: the guard on finished_at makes a second finisher charge nothing. Between closeHead
// and closeCharge goes `held`, the request's reservation: finishing settles it there, recording only reads it.
const closeHead = `WITH target AS (
 SELECT id,finished_at,archive_key,encrypted FROM requests WHERE id=$1 FOR UPDATE
), held AS (`

const settleHeld = `
 UPDATE budget_reservations b SET settled_at=now()
 FROM target t WHERE b.request_id=t.id AND t.finished_at IS NULL AND b.settled_at IS NULL
 RETURNING b.request_id,b.key_id,b.period,b.amount_microusd`

const readHeld = `
 SELECT b.request_id,b.key_id,b.period,b.amount_microusd
 FROM budget_reservations b JOIN target t ON b.request_id=t.id WHERE b.settled_at IS NULL`

// An unknown usage with a reservation is charged the whole reservation. The statement ends inside the WHERE of
// charge so that RecordAnswer can narrow it.
const closeCharge = `
), charge AS (
 SELECT t.id,h.key_id,h.period,h.amount_microusd,
   CASE WHEN h.request_id IS NOT NULL AND $7::text='unknown' THEN h.amount_microusd ELSE $6::bigint END AS cost,
   CASE WHEN h.request_id IS NOT NULL AND $7='unknown' THEN 'estimated_unknown' ELSE $7 END AS status
 FROM target t LEFT JOIN held h ON h.request_id=t.id WHERE t.finished_at IS NULL`

const closeRows = `
), ledger AS (
 INSERT INTO usage_ledger(request_id,cost_microusd,status) SELECT id,cost,status FROM charge
), last_attempt AS (
 UPDATE request_attempts a SET state=$2,http_status=$12,finished_at=now()
 FROM charge c WHERE a.request_id=c.id AND a.id=$11 AND a.finished_at IS NULL
), completed AS (
 UPDATE requests r SET state=$2,http_status=$3,input_tokens=$4,output_tokens=$5,
   cost_microusd=c.cost,usage_status=c.status,error_code=$8,finished_at=now(),first_output_at=$9,provider=$10
 FROM charge c WHERE r.id=c.id
`

const finishSQL = closeHead + settleHeld + closeCharge + closeRows + `), balance AS (
 UPDATE budget_periods b SET reserved_microusd=b.reserved_microusd-c.amount_microusd,
   spent_microusd=b.spent_microusd+c.cost
 FROM charge c WHERE b.key_id=c.key_id AND b.period=c.period
)
SELECT id FROM target`

// The events are kept only by the call that closes the request, and a request that cannot take them (archived, or
// sealed differently) is not closed at all.
const recordSQL = closeHead + readHeld + closeCharge + ` AND t.archive_key IS NULL AND t.encrypted=$15` + closeRows + `), captured AS (
 INSERT INTO capture_events(request_id,attempt_id,stage,payload)
 SELECT c.id,NULLIF($11,''),e.stage,e.payload
 FROM charge c, unnest($13::text[],$14::bytea[]) WITH ORDINALITY AS e(stage,payload,n) ORDER BY e.n
)
SELECT EXISTS(SELECT FROM charge) FROM target`

// closeArgs are the parameters $1 to $12 of finishSQL and recordSQL.
func closeArgs(r Request, aid string, status int) []any {
	return []any{r.ID, r.State, r.Status, r.Input, r.Output, r.Cost, r.UsageStatus, r.Error, r.FirstOutputAt, r.Provider, aid, status}
}

// Finish closes a request that has no attempt to close with it (see FinishWithAttempt).
func (s *Store) Finish(ctx context.Context, r Request) error {
	return s.FinishWithAttempt(ctx, r, "", 0)
}

// FinishWithAttempt closes a request and settles its reservation in one commit.
func (s *Store) FinishWithAttempt(ctx context.Context, r Request, aid string, status int) error {
	// Serialize with capture, recovery and other finishers. A second call
	// still finds the request but produces no charge or ledger row. All
	// writes commit together, without holding the balance across round trips.
	var id string
	key := ""
	if r.KeyID != nil {
		key = *r.KeyID
	}
	return s.bill(ctx, key, finishSQL, closeArgs(r, aid, status), []any{&id})
}

// RecordAnswer keeps the answer's events, closes the request and writes its charge to the ledger in one commit,
// without touching the key's balance. The answer may be released only when it returns nil; settle the key after.
func (s *Store) RecordAnswer(ctx context.Context, r Request, aid string, status int, events ...CaptureEvent) error {
	stages, payloads, err := s.sealEvents(r.ID, r.Encrypted, events)
	if err != nil {
		return err
	}
	var closed bool
	args := append(closeArgs(r, aid, status), stages, payloads, r.Encrypted)
	if err = s.DB.QueryRow(ctx, recordSQL, args...).Scan(&closed); err != nil {
		return err
	}
	if !closed {
		return errors.New("request is not capturable")
	}
	return nil
}

// SetClosedState corrects how an already closed request ended, for an answer that was recorded and then not
// delivered. What it was charged stays.
func (s *Store) SetClosedState(ctx context.Context, r Request, aid string) error {
	_, err := s.DB.Exec(ctx, `WITH closed AS (
 UPDATE requests SET state=$2,error_code=$3 WHERE id=$1 AND finished_at IS NOT NULL RETURNING id
), attempt AS (
 UPDATE request_attempts a SET state=$2 FROM closed c WHERE a.request_id=c.id AND a.id=$4
)
SELECT 1`, r.ID, r.State, r.Error, aid)
	return err
}

const (
	// settleBatch bounds one settlement statement.
	settleBatch = 500
	// settleEvery is how long SettleSoon gathers charges. A commit of its own per request would cost more than
	// recording saves; a refused reservation does not wait for it (see SettlePending).
	settleEvery = 100 * time.Millisecond
)

// The ledger row is the proof a request was closed; a reservation with one and no settled_at is still to move.
// One statement, so it happens entirely or not at all, and never twice.
const settleHead = `WITH due AS (
 SELECT b.request_id,b.key_id,b.period,b.amount_microusd,l.cost_microusd
 FROM budget_reservations b JOIN usage_ledger l ON l.request_id=b.request_id
 WHERE b.key_id=$1 AND b.settled_at IS NULL
 ORDER BY b.request_id LIMIT $2 FOR UPDATE OF b`

const settleTail = `
), settled AS (
 UPDATE budget_reservations b SET settled_at=now() FROM due d WHERE b.request_id=d.request_id
), totals AS (
 SELECT key_id,period,sum(amount_microusd) AS reserved,sum(cost_microusd) AS cost FROM due GROUP BY key_id,period
), balance AS (
 UPDATE budget_periods p SET reserved_microusd=p.reserved_microusd-t.reserved,spent_microusd=p.spent_microusd+t.cost
 FROM totals t WHERE p.key_id=t.key_id AND p.period=t.period
)
SELECT count(*) FROM due`

const (
	// settleFreeSQL leaves alone what another settler holds: it shares a commit with admissions that already hold
	// the balance row, so waiting here could deadlock.
	settleFreeSQL = settleHead + ` SKIP LOCKED` + settleTail
	// settleAllSQL waits for other settlers, so the balance is complete when it returns.
	settleAllSQL = settleHead + settleTail
)

// SettlePending moves every recorded, unsettled charge of a key to its balance before returning.
func (s *Store) SettlePending(ctx context.Context, key string) (int, error) {
	total := 0
	for {
		var n int
		if err := s.DB.QueryRow(ctx, settleAllSQL, key, settleBatch).Scan(&n); err != nil {
			return total, err
		}
		total += n
		if n < settleBatch {
			return total, nil
		}
	}
}

// SettleAllPending settles what any process recorded and did not settle, such as before a crash.
func (s *Store) SettleAllPending(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT b.key_id FROM budget_reservations b
 JOIN usage_ledger l ON l.request_id=b.request_id WHERE b.settled_at IS NULL`)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, key := range keys {
		if _, err = s.SettlePending(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// SettleSoon settles a key in the background, in the key's billing queue so that it shares a commit with the
// admissions waiting there. A failure is left for SettleAllPending.
func (s *Store) SettleSoon(key string) {
	s.settling.run(key, func() {
		time.Sleep(settleEvery)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for {
			var n int
			if err := s.bill(ctx, key, settleFreeSQL, []any{key, settleBatch}, []any{&n}); err != nil {
				slog.Error("budget settlement failed; the archive worker retries it", "key_id", key, "error", err)
				return
			}
			if n < settleBatch {
				return
			}
		}
	})
}

// WaitForSettling returns once the background settlements this process started are done.
func (s *Store) WaitForSettling() { s.settling.active.Wait() }

// coalescer runs one job at a time per name. Requests made while a job runs are covered by one more run.
type coalescer struct {
	mu sync.Mutex
	// again holds the names with a run in progress, true when another run was asked for meanwhile.
	again  map[string]bool
	active sync.WaitGroup
}

func (c *coalescer) run(name string, job func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, running := c.again[name]; running {
		c.again[name] = true
		return
	}
	if c.again == nil {
		c.again = make(map[string]bool)
	}
	c.again[name] = false
	c.active.Go(func() {
		for {
			job()
			c.mu.Lock()
			if !c.again[name] {
				delete(c.again, name)
				c.mu.Unlock()
				return
			}
			c.again[name] = false
			c.mu.Unlock()
		}
	})
}
