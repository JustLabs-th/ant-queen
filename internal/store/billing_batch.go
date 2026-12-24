package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL already serializes writes to a key's monthly balance. While a
// commit is in flight, group the next writes to that same key, in arrival
// order, for a single durable commit. No timer and no background backlog.
type billingQueue struct {
	mu      sync.Mutex
	waiting map[string][]*billingOp
}

type billingOp struct {
	ctx        context.Context
	sql        string
	args, dest []any
	done       chan error
}

func (s *Store) bill(ctx context.Context, key, sql string, args, dest []any) error {
	if key == "" {
		return s.DB.QueryRow(ctx, sql, args...).Scan(dest...)
	}
	q := &s.billing
	op := &billingOp{ctx, sql, args, dest, make(chan error, 1)}
	q.mu.Lock()
	if q.waiting == nil {
		q.waiting = make(map[string][]*billingOp)
	}
	pending, running := q.waiting[key]
	if running {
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
	err := s.DB.QueryRow(ctx, sql, args...).Scan(dest...)
	s.nextBillingBatch(key)
	return err
}

func (s *Store) nextBillingBatch(key string) {
	q := &s.billing
	q.mu.Lock()
	pending := q.waiting[key]
	if len(pending) == 0 {
		delete(q.waiting, key)
		q.mu.Unlock()
		return
	}
	n := min(len(pending), 16)
	q.waiting[key] = pending[n:]
	// Cap the slice so additional enqueues cannot overwrite the active batch.
	group := pending[:n:n]
	q.mu.Unlock()
	go func() {
		defer s.nextBillingBatch(key)
		s.commitBills(group)
	}()
}

func (s *Store) commitBills(group []*billingOp) {
	defer clear(group)
	batch := &pgx.Batch{}
	live := group[:0]
	for _, op := range group {
		if op == nil {
			continue
		}
		if err := op.ctx.Err(); err != nil {
			op.done <- err
			continue
		}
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
		results := s.DB.SendBatch(ctx, batch)
		scanErrors := make([]error, len(live))
		for i, op := range live {
			scanErrors[i] = results.QueryRow().Scan(op.dest...)
		}
		err := results.Close()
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
		op.done <- s.DB.QueryRow(op.ctx, op.sql, op.args...).Scan(op.dest...)
	}
}
