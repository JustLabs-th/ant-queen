package store

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func scheduledJob() Job {
	return Job{Name: " Nightly build ", WorkerID: "wk_1", OwnerID: "u_1", Trigger: JobOnSchedule, Schedule: "0  8 * * 1-5", Prompt: " Build and report. "}
}

func TestAJobGetsItsDefaultsAndIsTrimmed(t *testing.T) {
	got, err := NormalizeJob(scheduledJob())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Nightly build" || got.Prompt != "Build and report." || got.Schedule != "0 8 * * 1-5" ||
		got.TimeZone != DefaultJobTimeZone || got.TimeLimit != DefaultJobTimeLimit || got.Notify != "failure" {
		t.Fatalf("normalized = %+v", got)
	}
	webhook := scheduledJob()
	webhook.Trigger, webhook.Schedule = JobOnWebhook, ""
	if got, err := NormalizeJob(webhook); err != nil || got.TimeZone != "" {
		t.Fatalf("a webhook job has no time zone to default: %+v %v", got, err)
	}
}

func TestAJobThatCannotRunIsRefusedWithWhy(t *testing.T) {
	for name, change := range map[string]func(*Job){
		"no name":                     func(j *Job) { j.Name = " " },
		"no prompt":                   func(j *Job) { j.Prompt = "" },
		"no worker":                   func(j *Job) { j.WorkerID = "" },
		"prompt too long":             func(j *Job) { j.Prompt = strings.Repeat("ก", MaxJobPrompt+1) },
		"time limit over two hours":   func(j *Job) { j.TimeLimit = 3 * time.Hour },
		"time limit under one minute": func(j *Job) { j.TimeLimit = time.Second },
		"unknown notify":              func(j *Job) { j.Notify = "sometimes" },
		"unknown trigger":             func(j *Job) { j.Trigger = "queue" },
		"not cron":                    func(j *Job) { j.Schedule = "every morning" },
		"seconds":                     func(j *Job) { j.Schedule = "@every 10s" },
		"time zone inside":            func(j *Job) { j.Schedule = "CRON_TZ=UTC 0 8 * * *" },
		"unknown time zone":           func(j *Job) { j.TimeZone = "Mars/Olympus" },
		"a day that never comes":      func(j *Job) { j.Schedule = "0 0 30 2 *" },
		"webhook with a schedule":     func(j *Job) { j.Trigger = JobOnWebhook },
		"folder with a NUL":           func(j *Job) { j.Folder = "/srv\x00/x" },
	} {
		j := scheduledJob()
		change(&j)
		if _, err := NormalizeJob(j); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheNextRunIsReadInTheJobsTimeZone(t *testing.T) {
	// 07:00 in Bangkok is 00:00 UTC; "8 in the morning" is the next 08:00 Bangkok, 01:00 UTC.
	after := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	next, err := NextJobRun("0 8 * * *", "Asia/Bangkok", after)
	if err != nil || !next.Equal(time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("next = %v %v", next, err)
	}
	// Friday evening: the next weekday run is Monday.
	friday := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	next, _ = NextJobRun("0 8 * * 1-5", "Asia/Bangkok", friday)
	if next.In(time.UTC) != time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC) {
		t.Fatalf("weekday next = %v", next)
	}
	// A zone with daylight saving: 08:00 in New York is 13:00 UTC in winter and 12:00 in summer.
	winter, _ := NextJobRun("0 8 * * *", "America/New_York", time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC))
	summer, _ := NextJobRun("0 8 * * *", "America/New_York", time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC))
	if winter.UTC().Hour() != 13 || summer.UTC().Hour() != 12 {
		t.Fatalf("winter %v summer %v", winter.UTC(), summer.UTC())
	}
	// The last day of a short month.
	next, _ = NextJobRun("0 0 31 * *", "UTC", time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	if next != time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("31st next = %v", next)
	}
}

func TestARunNeverAsksAndWorksOnlyInTheWorkspaceWithoutDeleting(t *testing.T) {
	session := CodexPolicy{
		Version: CodexPolicyVersion, Sandbox: "read-only", Approvals: "on-request", WritableRoots: []string{"/srv/cache"},
		Network:   CodexNetworkPolicy{Enabled: true},
		Commands:  CodexCommandPolicy{Enabled: false, Rules: []CodexCommandRule{{Prefix: []string{"git", "push"}, Decision: "forbidden"}}},
		WebSearch: "cached", Instructions: "Company\n\nBuild server",
	}
	run := JobCodexPolicy(session)
	if run.Approvals != "never" || run.Sandbox != "workspace-write" || !run.Commands.Enabled {
		t.Fatalf("a run never waits and works in the workspace: %+v", run)
	}
	if !run.Network.Enabled || run.WebSearch != "cached" || run.Instructions != session.Instructions ||
		!slices.Equal(run.WritableRoots, []string{"/srv/cache"}) {
		t.Fatalf("network, web search, roots and instructions stay: %+v", run)
	}
	if err := run.validate(); err != nil {
		t.Fatalf("a run's policy is a valid Codex policy: %v", err)
	}
	forbidden := func(command ...string) bool {
		for _, rule := range run.Commands.Rules {
			if rule.Decision == "forbidden" && len(rule.Prefix) <= len(command) && slices.Equal(rule.Prefix, command[:len(rule.Prefix)]) {
				return true
			}
		}
		return false
	}
	for _, command := range [][]string{
		{"git", "push", "origin", "main"}, {"rm", "-rf", "build"}, {"rm", "-r", "x"}, {"rmdir", "x"},
		{"git", "reset", "--hard", "HEAD~1"}, {"git", "clean", "-fdx"}, {"git", "push", "--force"}, {"git", "branch", "-D", "x"},
	} {
		if !forbidden(command...) {
			t.Errorf("%v is not forbidden in a run", command)
		}
	}
	for _, command := range [][]string{{"git", "commit", "-m", "x"}, {"rm", "build.log"}, {"go", "test", "./..."}} {
		if forbidden(command...) {
			t.Errorf("%v is forbidden, but a run may do anything in the workspace that does not delete or discard", command)
		}
	}
	if len(session.Commands.Rules) != 1 {
		t.Fatal("the session's own policy is not changed")
	}
}

func TestAnEditChangesWhatTheOwnerMayChangeAndKeepsTheRest(t *testing.T) {
	current, err := NormalizeJob(scheduledJob())
	if err != nil {
		t.Fatal(err)
	}
	current.ID, current.Enabled = "job_1", true
	edited, err := EditJob(current, JobEdit{Name: " Evening ", Schedule: "0 18 * * *", Prompt: "Report again.", TimeLimit: 10 * time.Minute, Notify: "always"})
	if err != nil {
		t.Fatal(err)
	}
	if edited.Name != "Evening" || edited.Schedule != "0 18 * * *" || edited.TimeZone != DefaultJobTimeZone || edited.TimeLimit != 10*time.Minute ||
		edited.Notify != "always" || edited.Prompt != "Report again." {
		t.Fatalf("edited = %+v", edited)
	}
	if edited.ID != "job_1" || edited.WorkerID != current.WorkerID || edited.OwnerID != current.OwnerID || edited.Trigger != JobOnSchedule || !edited.Enabled {
		t.Fatalf("what the edit does not cover stays: %+v", edited)
	}
	if _, err := EditJob(current, JobEdit{Name: "x", Schedule: "soon", Prompt: "x"}); err == nil {
		t.Fatal("an edit that cannot run is refused")
	}
	webhook := current
	webhook.Trigger, webhook.Schedule, webhook.TimeZone = JobOnWebhook, "", ""
	if got, err := EditJob(webhook, JobEdit{Name: "x", Schedule: "0 8 * * *", TimeZone: "UTC", Prompt: "x"}); err != nil || got.Schedule != "" || got.TimeZone != "" {
		t.Fatalf("a webhook job gets no schedule from an edit: %+v %v", got, err)
	}
}
