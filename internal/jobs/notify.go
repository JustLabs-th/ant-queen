package jobs

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"ant-queen/internal/store"
)

// maxMailAnswer is how much of a run's answer an e-mail carries; the rest is in the run's thread on the worker.
const maxMailAnswer = 4000 // characters

// notifies says whether a job whose owner chose `notify` (never, failure or always) sends an e-mail after a run that
// ended as `status` (docs/worker-jobs.md, decision 10).
func notifies(notify, status string) bool {
	switch notify {
	case "always":
		return true
	case "failure":
		return status != statusCompleted
	default:
		return false
	}
}

// runMail is the e-mail a job's owner gets after a run.
func runMail(job store.Job, run store.JobRun, status, errText, answer string) (subject, body string) {
	outcome := map[string]string{
		statusCompleted: "completed", statusFailed: "failed", statusInterrupted: "was interrupted",
		statusTimedOut: "reached its time limit", statusWorkerOffline: "did not run: the worker was offline",
		statusRefused: "was refused, and the job is paused",
	}[status]
	if outcome == "" {
		outcome = "ended as " + status
	}
	subject = fmt.Sprintf("Job %q %s", job.Name, outcome)
	var b strings.Builder
	fmt.Fprintf(&b, "Your job %q on worker %s %s.\n\nRun: %s (%s)\n", job.Name, job.WorkerID, outcome, run.ID, run.Trigger)
	if errText != "" {
		fmt.Fprintf(&b, "Why: %s\n", errText)
	}
	if answer != "" {
		if utf8.RuneCountInString(answer) > maxMailAnswer {
			answer = string([]rune(answer)[:maxMailAnswer]) + "\n…(the rest is in the run's thread on the worker)"
		}
		fmt.Fprintf(&b, "\nThe agent's answer:\n\n%s\n", answer)
	}
	return subject, b.String()
}
