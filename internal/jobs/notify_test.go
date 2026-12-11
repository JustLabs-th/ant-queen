package jobs

import (
	"strings"
	"testing"

	"ant-queen/internal/store"
)

func TestTheOwnerIsMailedAsTheyChose(t *testing.T) {
	for _, c := range []struct {
		notify, status string
		mail           bool
	}{
		{"never", statusFailed, false}, {"failure", statusCompleted, false}, {"failure", statusFailed, true},
		{"failure", statusWorkerOffline, true}, {"failure", statusTimedOut, true}, {"always", statusCompleted, true},
	} {
		if notifies(c.notify, c.status) != c.mail {
			t.Errorf("notify %s, run %s: mail = %v", c.notify, c.status, !c.mail)
		}
	}
}

func TestTheMailSaysHowTheRunEndedAndCutsALongAnswer(t *testing.T) {
	job := store.Job{Name: "Nightly", WorkerID: "wk_1"}
	run := store.JobRun{ID: "run_1", Trigger: "schedule"}
	subject, body := runMail(job, run, statusRefused, "the job's owner may no longer drive this worker", strings.Repeat("ก", maxMailAnswer+10))
	if subject != `Job "Nightly" was refused, and the job is paused` {
		t.Fatalf("subject = %q", subject)
	}
	if !strings.Contains(body, "Why: the job's owner may no longer drive this worker") || !strings.Contains(body, "run_1 (schedule)") ||
		strings.Count(body, "ก") != maxMailAnswer || !strings.Contains(body, "the rest is in the run's thread") {
		t.Fatalf("body = %q", body[:200])
	}
}
