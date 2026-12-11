package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"ant-queen/internal/store"
)

// A job is stored as NormalizeJob leaves it, with its first run in its own time zone, and pausing and resuming
// it moves its next run past the pause (docs/worker-jobs.md).
func TestAJobIsStoredReadyToRunAndPausesWithoutMakingUp(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store
	owner, e := s.UpsertSSOUser(ctx, "https://idp.test", "olivia", "olivia@example.test", "viewer", false, false, true)
	if e != nil {
		t.Fatal(e)
	}
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	now := time.Date(2026, 12, 11, 0, 30, 0, 0, time.UTC) // 07:30 in Bangkok
	job, e := s.CreateJob(ctx, store.Job{Name: "Morning report", WorkerID: wk.ID, OwnerID: owner.ID, Trigger: store.JobOnSchedule,
		Schedule: "0 8 * * *", Prompt: "Summarise yesterday's build logs."}, now)
	if e != nil {
		t.Fatal(e)
	}
	if !job.Enabled || job.TimeZone != "Asia/Bangkok" || job.TimeLimit != 30*time.Minute || job.NextRunAt == nil ||
		!job.NextRunAt.Equal(time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("stored job = %+v next=%v", job, job.NextRunAt)
	}
	if _, e := s.CreateJob(ctx, store.Job{Name: "x", WorkerID: wk.ID, OwnerID: owner.ID, Trigger: store.JobOnSchedule,
		Schedule: "now", Prompt: "x"}, now); e == nil {
		t.Fatal("a job that cannot run is not stored")
	}

	paused, e := s.SetJobEnabled(ctx, job.ID, false, now)
	if e != nil || paused.Enabled || paused.NextRunAt != nil {
		t.Fatalf("paused = %+v %v", paused, e)
	}
	later := now.Add(48 * time.Hour)
	resumed, e := s.SetJobEnabled(ctx, job.ID, true, later)
	if e != nil || !resumed.Enabled || resumed.NextRunAt == nil || !resumed.NextRunAt.Equal(time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("resumed = %+v %v", resumed, e)
	}

	webhook, e := s.CreateJob(ctx, store.Job{Name: "On PR", WorkerID: wk.ID, OwnerID: owner.ID, Trigger: store.JobOnWebhook,
		Prompt: "Review the pull request in {{payload}}."}, now)
	if e != nil || webhook.NextRunAt != nil {
		t.Fatalf("a webhook job has no next run: %+v %v", webhook, e)
	}
	mine, e := s.Jobs(ctx, owner.ID)
	if e != nil || len(mine) != 2 {
		t.Fatalf("owner's jobs = %d %v", len(mine), e)
	}
	if others, _ := s.Jobs(ctx, "u_nobody"); len(others) != 0 {
		t.Fatalf("someone else's jobs = %d", len(others))
	}
	if e := s.DeleteJob(ctx, job.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Job(ctx, job.ID); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("deleted job = %v", e)
	}
	if e := s.DeleteJob(ctx, job.ID); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("deleting twice = %v", e)
	}
}
