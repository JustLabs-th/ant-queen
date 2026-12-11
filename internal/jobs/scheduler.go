package jobs

import (
	"context"
	"log/slog"
	"time"

	"ant-queen/internal/store"
)

// How often the scheduler looks for due jobs, and how late a run may still start. A run due longer ago than that
// was missed while queen was down; it is not made up (docs/worker-jobs.md, decision 6).
const (
	tickEvery = 15 * time.Second
	lateBy    = 5 * time.Minute
)

// onTime says whether a run due at `due` may still start at `now`.
func onTime(due, now time.Time) bool { return now.Sub(due) <= lateBy }

// Scheduler starts the runs of scheduled jobs when they come due. It runs in the gateway, beside the worker link.
type Scheduler struct {
	Store  *store.Store
	Runner *Runner
}

// Run looks for due jobs until `ctx` ends.
func (s *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	for {
		s.Tick(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Tick starts a run of each job due at `now`. A run already going makes this one skipped, and an offline worker
// makes it worker_offline; both are recorded by the runner.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) {
	due, err := s.Store.ClaimDueJobs(ctx, now)
	if err != nil {
		slog.Error("due jobs could not be read", "error", err)
		return
	}
	for _, d := range due {
		if !onTime(d.Due, now) {
			slog.Info("job run missed while queen was down", "job", d.ID, "due", d.Due)
			continue
		}
		if _, err := s.Runner.Start(ctx, d.Job, Trigger{Kind: store.JobOnSchedule}); err != nil {
			slog.Error("job run could not start", "job", d.ID, "error", err)
		}
	}
}
