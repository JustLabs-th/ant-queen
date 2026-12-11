package jobs

import (
	"testing"
	"time"
)

func TestARunMissedWhileQueenWasDownIsNotMadeUp(t *testing.T) {
	due := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)
	for late, want := range map[time.Duration]bool{0: true, 20 * time.Second: true, lateBy: true, lateBy + time.Second: false, 6 * time.Hour: false} {
		if got := onTime(due, due.Add(late)); got != want {
			t.Errorf("%s late: on time = %v", late, got)
		}
	}
}

func TestOnlyARefusedRunPausesItsJob(t *testing.T) {
	for _, status := range []string{statusCompleted, statusFailed, statusInterrupted, statusTimedOut, statusWorkerOffline} {
		if pausesJob(status) {
			t.Errorf("%s pauses the job, but the next trigger may well succeed", status)
		}
	}
	if !pausesJob(statusRefused) {
		t.Error("a refused run fails the same way next time")
	}
}
