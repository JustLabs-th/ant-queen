package store

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
)

// PostgreSQL already serializes writes to a key's monthly balance. While a
// commit is in flight, group the next writes to that same key, in arrival
// order, for a single durable commit. No timer and no background backlog.
type billingQueue struct {
	once     sync.Once
	metrics  *prometheus.HistogramVec
	sizes    prometheus.Histogram
	explicit bool
	mu       sync.Mutex
	waiting  map[string][]*billingOp
}

type billingOp struct {
	ctx        context.Context
	sql        string
	args, dest []any
	done       chan error
	queued     time.Time
}

func (s *Store) bill(ctx context.Context, key, sql string, args, dest []any) error {
	if key == "" {
		return s.singleBill(ctx, sql, args, dest)
	}
	q := &s.billing
	queued := time.Now()
	q.mu.Lock()
	if q.waiting == nil {
		q.waiting = make(map[string][]*billingOp)
	}
	pending, running := q.waiting[key]
	if running {
		op := &billingOp{ctx, sql, args, dest, make(chan error, 1), queued}
		q.waiting[key] = append(pending, op)
		q.mu.Unlock()
		select {
		case err := <-op.done:
			return err
		case <-ctx.Done():
			// Only detach work that has not started. Once sent, wait for the
			// actual commit result before returning to the caller.
			q.mu.Lock()
			for i, p := range q.waiting[key] {
				if p == op {
					q.waiting[key][i] = nil
					q.mu.Unlock()
					return ctx.Err()
				}
			}
			q.mu.Unlock()
			return <-op.done
		}
	}
	q.waiting[key] = nil
	q.mu.Unlock()
	q.observe("queue", queued)
	err := s.singleBill(ctx, sql, args, dest)
	if group := q.take(key); len(group) > 0 {
		// A single drainer owns this key until it observes the queue empty.
		// Do not make the first caller wait for subsequent commits.
		go func() {
			for len(group) > 0 {
				s.commitBills(group)
				group = q.take(key)
			}
		}()
	}
	return err
}

func (q *billingQueue) take(key string) []*billingOp {
	q.mu.Lock()
	pending := q.waiting[key]
	if len(pending) == 0 {
		delete(q.waiting, key)
		q.mu.Unlock()
		return nil
	}
	n := min(len(pending), 16)
	q.waiting[key] = pending[n:]
	// Cap the slice so additional enqueues cannot overwrite the active batch.
	group := pending[:n:n]
	q.mu.Unlock()
	return group
}

func (s *Store) commitBills(group []*billingOp) {
	defer clear(group)
	batch := &pgx.Batch{QueuedQueries: make([]*pgx.QueuedQuery, 0, len(group))}
	live := group[:0]
	for _, op := range group {
		if op == nil {
			continue
		}
		if err := op.ctx.Err(); err != nil {
			op.done <- err
			continue
		}
		s.billing.observe("queue", op.queued)
		live = append(live, op)
		batch.Queue(op.sql, op.args...)
	}
	if len(live) == 0 {
		return
	}
	if len(live) > 1 {
		// A single client's disconnect must not cancel other callers' commits.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		scanErrors := make([]error, len(live))
		err := s.billingRun(ctx, len(live), func(db billingDB) error {
			results := db.SendBatch(ctx, batch)
			for i, op := range live {
				scanErrors[i] = results.QueryRow().Scan(op.dest...)
			}
			return results.Close()
		})

		var pgErr *pgconn.PgError
		// A SQL exception aborts the implicit transaction. Only then is it
		// safe to isolate the bad statement by retrying each one separately.
		if !errors.As(err, &pgErr) {
			for i, op := range live {
				op.done <- errors.Join(err, scanErrors[i])
			}
			return
		}
	}
	for _, op := range live {
		op.done <- s.singleBill(op.ctx, op.sql, op.args, op.dest)
	}
}

// RegisterBillingMetrics runs at gateway startup, before accepting traffic.
func (s *Store) RegisterBillingMetrics(reg *prometheus.Registry) {
	q := &s.billing
	q.once.Do(func() {
		q.metrics = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "gateway_billing_seconds", Help: "Billing queue per live operation and database timings per transaction. Implicit SQL includes commit.", Buckets: prometheus.ExponentialBuckets(.00001, 2, 18)}, []string{"stage"})
		q.sizes = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "gateway_billing_batch_size", Help: "Live statements per attempted billing transaction.", Buckets: []float64{1, 2, 4, 8, 16}})
		q.explicit = os.Getenv("ANT_BENCH_EXPLICIT_COMMIT") == "1"
	})
	reg.MustRegister(q.metrics, q.sizes)
}

func (q *billingQueue) observe(stage string, start time.Time) {
	if q.metrics != nil {
		q.metrics.WithLabelValues(stage).Observe(time.Since(start).Seconds())
	}
}

type billingDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
}

func (s *Store) singleBill(ctx context.Context, sql string, args, dest []any) error {
	return s.billingRun(ctx, 1, func(db billingDB) error { return db.QueryRow(ctx, sql, args...).Scan(dest...) })
}

func (s *Store) billingRun(ctx context.Context, n int, run func(billingDB) error) error {
	q := &s.billing
	if q.sizes != nil {
		q.sizes.Observe(float64(n))
	}
	start := time.Now()
	conn, err := s.DB.Acquire(ctx)
	q.observe("acquire", start)
	if err != nil {
		return err
	}
	defer conn.Release()
	if !q.explicit {
		start = time.Now()
		err = run(conn)
		q.observe("sql_commit", start)
		return err
	}
	// Diagnostic only. BEGIN and COMMIT add round trips to the normal path.
	start = time.Now()
	tx, err := conn.Begin(ctx)
	q.observe("begin", start)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	start = time.Now()
	err = run(tx)
	q.observe("sql", start)
	if err != nil {
		return err
	}
	start = time.Now()
	err = tx.Commit(ctx)
	q.observe("commit", start)
	return err
}
