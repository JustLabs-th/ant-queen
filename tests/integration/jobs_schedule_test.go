package integration

import (
	"context"
	"testing"
	"time"

	"ant-queen/internal/jobs"
	"ant-queen/internal/store"
)

// The scheduler takes a job when it is due, once, and moves its next run on; a run missed while queen was down
// is not made up; an offline worker gives worker_offline; a refused run pauses its job (docs/worker-jobs.md).
func TestTheSchedulerRunsDueJobsOnceAndPausesARefusedOne(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store
	publishDronesPolicy(t, s, workspacePolicy())
	owner, e := s.UpsertSSOUser(ctx, "https://idp.test", "olivia", "o@example.test", "viewer", false, false, true)
	if e != nil {
		t.Fatal(e)
	}
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	scheduler := &jobs.Scheduler{Store: s, Runner: f.jobs}
	created := time.Date(2026, 12, 11, 0, 30, 0, 0, time.UTC) // 07:30 in Bangkok; due at 08:00, 01:00 UTC
	due := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)
	job, e := s.CreateJob(ctx, store.Job{Name: "Morning", WorkerID: wk.ID, OwnerID: owner.ID, Trigger: store.JobOnSchedule,
		Schedule: "0 8 * * *", Prompt: "Report."}, created)
	if e != nil {
		t.Fatal(e)
	}

	if claimed, _ := s.ClaimDueJobs(ctx, due.Add(-time.Minute)); len(claimed) != 0 {
		t.Fatalf("not due yet: %+v", claimed)
	}
	// Missed while queen was down: claimed and moved on, but no run.
	scheduler.Tick(ctx, due.Add(time.Hour))
	if runs, _ := s.JobRuns(ctx, job.ID, 10); len(runs) != 0 {
		t.Fatalf("a missed run is not made up: %+v", runs)
	}
	if again, _ := s.Job(ctx, job.ID); again.NextRunAt == nil || !again.NextRunAt.Equal(due.Add(24*time.Hour)) {
		t.Fatalf("next run moved to tomorrow: %v", again.NextRunAt)
	}

	// On time, with access but the worker offline.
	if _, e := s.GrantAccess(ctx, "user", owner.ID, &wk.ID, nil, nil, ""); e != nil {
		t.Fatal(e)
	}
	tomorrow := due.Add(24*time.Hour + 10*time.Second)
	scheduler.Tick(ctx, tomorrow)
	if run := lastRun(t, s, job.ID); run.Status != "worker_offline" || run.Trigger != "schedule" {
		t.Fatalf("offline worker: %+v", run)
	}
	scheduler.Tick(ctx, tomorrow)
	if runs, _ := s.JobRuns(ctx, job.ID, 10); len(runs) != 1 {
		t.Fatalf("one run per due time: %d", len(runs))
	}

	// The owner loses access: the next run is refused and the job pauses.
	access, _ := s.AccessList(ctx)
	for _, a := range access {
		if e := s.RevokeAccess(ctx, a.ID); e != nil {
			t.Fatal(e)
		}
	}
	scheduler.Tick(ctx, due.Add(48*time.Hour+10*time.Second))
	if run := lastRun(t, s, job.ID); run.Status != "refused" {
		t.Fatalf("no access: %+v", run)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		paused, _ := s.Job(ctx, job.ID)
		if !paused.Enabled && paused.NextRunAt == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a refused job pauses: %+v", paused)
		}
	}
}
