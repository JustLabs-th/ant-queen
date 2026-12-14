package store

import (
	"errors"
	"fmt"
	"strings"
	"time"
	// The gateway's image may have no zoneinfo; a job's time zone must load anyway.
	_ "time/tzdata"
	"unicode/utf8"

	"github.com/robfig/cron/v3"
)

// The rules of a worker job (docs/worker-jobs.md): what a job may say, when a scheduled one runs next, and what a
// run may make Codex do. Plain functions of values; the SQL is in job_store.go.

// Job triggers.
const (
	JobOnSchedule = "schedule"
	JobOnWebhook  = "webhook"
)

// Limits of a job.
const (
	DefaultJobTimeZone  = "Asia/Bangkok"
	DefaultJobTimeLimit = 30 * time.Minute
	MaxJobTimeLimit     = 2 * time.Hour
	MaxJobPrompt        = 20000 // characters
	maxJobName          = 100   // characters
	maxJobDescription   = 1000  // characters
	maxJobFolder        = 1024  // characters
	DefaultJobNotify    = "failure"
	minJobTimeLimit     = time.Minute
)

// Job is work queen sends to one worker by itself, as its owner, on a schedule or when a webhook is called.
type Job struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	WorkerID    string `json:"worker_id"`
	// OwnerID is the person the runs carry: their access, policy, models, limits and request log.
	OwnerID string `json:"owner_id"`
	Trigger string `json:"trigger"`
	// Schedule is a five-field cron expression read in TimeZone; empty for a webhook job.
	Schedule string `json:"schedule"`
	TimeZone string `json:"time_zone"`
	Prompt   string `json:"prompt"`
	// Folder is where the run's thread works on the worker; empty means the worker's own.
	Folder string `json:"folder"`
	// Model is one of the owner's models; empty means the first queen lists for them.
	Model     string        `json:"model"`
	TimeLimit time.Duration `json:"-"`
	// Notify says when the owner gets an e-mail: never, failure or always.
	Notify    string     `json:"notify"`
	Enabled   bool       `json:"enabled"`
	NextRunAt *time.Time `json:"next_run_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// NormalizeJob trims a job, fills in its defaults and checks it, so a stored job is always one that can run.
func NormalizeJob(j Job) (Job, error) {
	j.Name, j.Description = strings.TrimSpace(j.Name), strings.TrimSpace(j.Description)
	j.Prompt, j.Folder, j.Model = strings.TrimSpace(j.Prompt), strings.TrimSpace(j.Folder), strings.TrimSpace(j.Model)
	j.Schedule, j.TimeZone = strings.Join(strings.Fields(j.Schedule), " "), strings.TrimSpace(j.TimeZone)
	if j.TimeLimit == 0 {
		j.TimeLimit = DefaultJobTimeLimit
	}
	if j.Notify == "" {
		j.Notify = DefaultJobNotify
	}
	if j.Trigger == JobOnSchedule && j.TimeZone == "" {
		j.TimeZone = DefaultJobTimeZone
	}
	return j, j.validate()
}

// JobEdit is what an owner may change in a job. The worker and the trigger stay: a job moves to another worker or
// from a schedule to a webhook by being made again, so its secret and its runs stay with what they were for.
type JobEdit struct {
	Name, Description, Schedule, TimeZone, Prompt, Folder, Model, Notify string
	TimeLimit                                                            time.Duration
}

// EditJob applies `edit` to `current` and checks the result as NormalizeJob does. What the edit does not cover (the
// id, worker, owner, trigger, whether it is enabled) stays.
func EditJob(current Job, edit JobEdit) (Job, error) {
	next := current
	next.Name, next.Description, next.Prompt, next.Folder, next.Model = edit.Name, edit.Description, edit.Prompt, edit.Folder, edit.Model
	next.Schedule, next.TimeZone, next.TimeLimit, next.Notify = edit.Schedule, edit.TimeZone, edit.TimeLimit, edit.Notify
	if current.Trigger == JobOnWebhook {
		next.Schedule, next.TimeZone = "", ""
	}
	return NormalizeJob(next)
}

func (j Job) validate() error {
	switch {
	case j.Name == "" || utf8.RuneCountInString(j.Name) > maxJobName:
		return fmt.Errorf("a job needs a name of at most %d characters", maxJobName)
	case utf8.RuneCountInString(j.Description) > maxJobDescription:
		return fmt.Errorf("a job's description is at most %d characters", maxJobDescription)
	case j.WorkerID == "" || j.OwnerID == "":
		return errors.New("a job needs a worker and an owner")
	case j.Prompt == "" || utf8.RuneCountInString(j.Prompt) > MaxJobPrompt:
		return fmt.Errorf("a job needs a prompt of at most %d characters", MaxJobPrompt)
	case utf8.RuneCountInString(j.Folder) > maxJobFolder || strings.ContainsRune(j.Folder, 0):
		return fmt.Errorf("a job's folder is a path of at most %d characters", maxJobFolder)
	case j.TimeLimit < minJobTimeLimit || j.TimeLimit > MaxJobTimeLimit:
		return fmt.Errorf("a job's time limit is between %s and %s", minJobTimeLimit, MaxJobTimeLimit)
	}
	switch j.Notify {
	case "never", "failure", "always":
	default:
		return fmt.Errorf("a job notifies never, on failure or always, not %q", j.Notify)
	}
	switch j.Trigger {
	case JobOnSchedule:
		// Any moment shows whether the schedule ever comes (30 February never does); a fixed one keeps this pure.
		_, err := NextJobRun(j.Schedule, j.TimeZone, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
		return err
	case JobOnWebhook:
		if j.Schedule != "" {
			return errors.New("a webhook job has no schedule")
		}
		return nil
	default:
		return fmt.Errorf("a job runs on a schedule or a webhook, not %q", j.Trigger)
	}
}

// NextJobRun is the first time after `after` that the five-field cron expression `schedule`, read in the IANA time
// zone `timeZone`, names. Seconds, "@every" and a time zone inside the expression are refused: the time zone is the
// job's own field, and a job runs at most once a minute.
func NextJobRun(schedule, timeZone string, after time.Time) (time.Time, error) {
	if strings.Contains(schedule, "TZ=") || strings.HasPrefix(schedule, "@every") {
		return time.Time{}, errors.New("write the schedule as five cron fields (minute hour day month weekday) and the time zone apart")
	}
	location, err := time.LoadLocation(timeZone)
	if err != nil || timeZone == "" {
		return time.Time{}, fmt.Errorf("unknown time zone %q: use a name such as Asia/Bangkok", timeZone)
	}
	parsed, err := cron.ParseStandard(schedule)
	if err != nil {
		return time.Time{}, fmt.Errorf("the schedule %q is not a cron expression: %w", schedule, err)
	}
	next := parsed.Next(after.In(location))
	if next.IsZero() {
		return time.Time{}, fmt.Errorf("the schedule %q never comes", schedule)
	}
	return next, nil
}

// jobCommandRules forbid, in a run, the commands that delete or throw work away: a person driving the worker would
// have been asked, and nobody is there to ask. They read the command text; they are not a sandbox, so a script that
// deletes files itself is not caught (docs/worker-jobs.md, section 4a).
var jobCommandRules = []CodexCommandRule{
	{Prefix: []string{"rm", "-r"}, Decision: "forbidden", Justification: "A job does not delete folders."},
	{Prefix: []string{"rm", "-rf"}, Decision: "forbidden", Justification: "A job does not delete folders."},
	{Prefix: []string{"rm", "-fr"}, Decision: "forbidden", Justification: "A job does not delete folders."},
	{Prefix: []string{"rm", "-R"}, Decision: "forbidden", Justification: "A job does not delete folders."},
	{Prefix: []string{"rmdir"}, Decision: "forbidden", Justification: "A job does not delete folders."},
	{Prefix: []string{"git", "reset", "--hard"}, Decision: "forbidden", Justification: "A job does not throw work away."},
	{Prefix: []string{"git", "clean"}, Decision: "forbidden", Justification: "A job does not throw work away."},
	{Prefix: []string{"git", "checkout", "--", "."}, Decision: "forbidden", Justification: "A job does not throw work away."},
	{Prefix: []string{"git", "restore", "."}, Decision: "forbidden", Justification: "A job does not throw work away."},
	{Prefix: []string{"git", "push", "--force"}, Decision: "forbidden", Justification: "A job does not rewrite history."},
	{Prefix: []string{"git", "push", "-f"}, Decision: "forbidden", Justification: "A job does not rewrite history."},
	{Prefix: []string{"git", "branch", "-D"}, Decision: "forbidden", Justification: "A job does not remove branches."},
}

// JobCodexPolicy is what a job's run may make Codex do: the policy a session of its owner on that worker would get
// (`session`, from WorkerCodexPolicyFor), made to run unattended. It never asks (approvals `never`), it may do
// anything inside the workspace (`workspace-write`, commands on) and nothing outside it, and the job rules forbid
// deleting and throwing work away. The company's command rules, the network setting and the instructions stay.
func JobCodexPolicy(session CodexPolicy) CodexPolicy {
	run := session
	run.Approvals = "never"
	run.Sandbox = "workspace-write"
	run.Commands.Enabled = true
	run.Commands.Rules = append(append([]CodexCommandRule{}, session.Commands.Rules...), jobCommandRules...)
	run.WritableRoots = append([]string{}, session.WritableRoots...)
	return run
}
