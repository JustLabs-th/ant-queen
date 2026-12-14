package integration

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// People make, run, pause and remove their own jobs for workers they may drive; Admins see and can pause or remove
// every job; the owner is mailed after a run as they chose (docs/worker-jobs.md, slice 5).
func TestPeopleManageTheirJobsAndAreMailedAfterARun(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	ctx := context.Background()
	s := f.rt.Store
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	publishDronesPolicy(t, s, workspacePolicy())
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, _ := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	tok2, _, _ := s.CreateEnrollment(ctx, "secret-lab", nil, "", 0)
	lab, _ := s.Enroll(ctx, tok2, secretHash("other"), "")
	if _, e := s.GrantAccess(ctx, "group", "llm-users", &wk.ID, nil, nil, ""); e != nil {
		t.Fatal(e)
	}
	person := m.sign(t, map[string]any{"sub": "pat", "email": "pat@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	f.call("GET", "/v1/link/workers", person, "", false)
	var owner string
	_ = s.DB.QueryRow(ctx, `SELECT id FROM users WHERE subject='pat'`).Scan(&owner)
	_ = s.SaveClaims(ctx, owner, []byte(`{"groups":["llm-users"]}`))

	var mu sync.Mutex
	var mailed []string
	f.jobs.Mail = func(_ context.Context, to, subject, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		mailed = append(mailed, to+" | "+subject)
		return nil
	}

	create := func(body string) (int, string) {
		status, b, _ := f.call("POST", "/v1/jobs", person, body, false)
		return status, string(b)
	}
	if status, b := create(`{"name":"x","worker_id":"` + lab.ID + `","trigger":"schedule","schedule":"0 8 * * *","prompt":"x"}`); status != 403 {
		t.Fatalf("a worker they may not drive: %d %s", status, b)
	}
	if status, b := create(`{"name":"x","worker_id":"` + wk.ID + `","trigger":"schedule","schedule":"every day","prompt":"x"}`); status != 400 || !strings.Contains(b, "cron") {
		t.Fatalf("a job that cannot run: %d %s", status, b)
	}
	if status, _, _ := f.call("POST", "/v1/jobs", svc, `{"name":"x","worker_id":"`+wk.ID+`","trigger":"webhook","prompt":"x"}`, false); status != 403 {
		t.Fatalf("a service client owns no jobs: %d", status)
	}
	status, b := create(`{"name":"Morning","worker_id":"` + wk.ID + `","trigger":"schedule","schedule":"0 8 * * 1-5","prompt":"Report.","time_limit_minutes":10,"notify":"failure"}`)
	var made struct {
		Job struct {
			ID               string
			TimeLimitMinutes int    `json:"time_limit_minutes"`
			TimeZone         string `json:"time_zone"`
		}
		Secret string
	}
	if e := json.Unmarshal([]byte(b), &made); status != 200 || e != nil || made.Job.TimeLimitMinutes != 10 || made.Job.TimeZone != "Asia/Bangkok" || made.Secret != "" {
		t.Fatalf("scheduled job: %d %s", status, b)
	}
	morning := made.Job.ID
	status, b = create(`{"name":"On PR","worker_id":"` + wk.ID + `","trigger":"webhook","prompt":"Review."}`)
	var hook struct {
		Job    struct{ ID, Hook string }
		Secret string
	}
	if e := json.Unmarshal([]byte(b), &hook); status != 200 || e != nil || !strings.HasPrefix(hook.Secret, "whs_") || hook.Job.Hook != "/v1/jobs/"+hook.Job.ID+"/hook" {
		t.Fatalf("webhook job comes with its secret once: %d %s", status, b)
	}
	status, b2, _ := f.call("GET", "/v1/jobs", person, "", false)
	if status != 200 || strings.Count(string(b2), `"id":"job_`) != 2 || strings.Contains(string(b2), "whs_") {
		t.Fatalf("list: %d %s", status, b2)
	}
	other := m.sign(t, map[string]any{"sub": "sam", "email": "sam@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	if _, b3, _ := f.call("GET", "/v1/jobs", other, "", false); strings.Contains(string(b3), morning) {
		t.Fatalf("someone else does not see them: %s", b3)
	}

	// Run now with the worker offline: the run fails and the owner, who asked for mail on failure, is mailed.
	if status, _, _ := f.call("POST", "/v1/jobs/"+morning+"/run", person, "", false); status != 202 {
		t.Fatalf("run now: %d", status)
	}
	if run := lastRun(t, s, morning); run.Status != "worker_offline" {
		t.Fatalf("run: %+v", run)
	}
	// The run is recorded first and mailed after, so wait for the mail.
	want := `pat@example.test | Job "Morning" did not run: the worker was offline`
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		got := strings.Join(mailed, "\n")
		mu.Unlock()
		if got == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("mail: %q", got)
		}
	}
	if status, b4, _ := f.call("GET", "/v1/jobs/"+morning+"/runs", person, "", false); status != 200 || !strings.Contains(string(b4), `"status":"worker_offline"`) {
		t.Fatalf("runs: %d %s", status, b4)
	}

	if status, b5, _ := f.call("POST", "/v1/jobs/"+morning+"/pause", person, "", false); status != 200 || !strings.Contains(string(b5), `"enabled":false`) {
		t.Fatalf("pause: %d %s", status, b5)
	}
	if status, b6, _ := f.call("POST", "/v1/jobs/"+morning+"/resume", person, "", false); status != 200 || !strings.Contains(string(b6), `"enabled":true`) {
		t.Fatalf("resume: %d %s", status, b6)
	}

	// The owner edits it: what it does and when; the worker and trigger stay. Someone else cannot.
	edit := `{"name":"Evening","schedule":"0 18 * * *","prompt":"Report again.","time_limit_minutes":15,"notify":"always","worker_id":"x"}`
	if status, _, _ := f.call("PUT", "/v1/jobs/"+morning, person, edit, false); status != 400 {
		t.Fatalf("the worker is not part of an edit: %d", status)
	}
	edit = `{"name":"Evening","schedule":"0 18 * * *","prompt":"Report again.","time_limit_minutes":15,"notify":"always"}`
	if status, _, _ := f.call("PUT", "/v1/jobs/"+morning, other, edit, false); status != 404 {
		t.Fatalf("someone else edits it: %d", status)
	}
	if status, b, _ := f.call("PUT", "/v1/jobs/"+morning, person, `{"name":"x","schedule":"later","prompt":"x"}`, false); status != 400 || !strings.Contains(string(b), "cron") {
		t.Fatalf("an edit that cannot run: %d %s", status, b)
	}
	status, b9, _ := f.call("PUT", "/v1/jobs/"+morning, person, edit, false)
	var edited struct {
		Name, Schedule, Prompt, Notify string
		WorkerID                       string `json:"worker_id"`
		Trigger                        string
		TimeLimitMinutes               int        `json:"time_limit_minutes"`
		NextRunAt                      *time.Time `json:"next_run_at"`
	}
	if e := json.Unmarshal(b9, &edited); status != 200 || e != nil || edited.Name != "Evening" || edited.Schedule != "0 18 * * *" ||
		edited.Prompt != "Report again." || edited.Notify != "always" || edited.TimeLimitMinutes != 15 || edited.WorkerID != wk.ID ||
		edited.Trigger != "schedule" || edited.NextRunAt == nil || edited.NextRunAt.UTC().Hour() != 11 {
		t.Fatalf("edit: %d %s", status, b9)
	}

	// Admins see every job and can pause and remove any.
	status, b7, _ := f.call("GET", "/admin/api/jobs", svc, "", false)
	if status != 200 || strings.Count(string(b7), `"id":"job_`) != 2 {
		t.Fatalf("admin list: %d %s", status, b7)
	}
	if status, _, _ := f.call("POST", "/admin/api/jobs/"+hook.Job.ID+"/pause", svc, "", false); status != 200 {
		t.Fatalf("admin pause: %d", status)
	}
	if status, _, _ := f.call("DELETE", "/admin/api/jobs/"+hook.Job.ID, svc, "", false); status != 204 {
		t.Fatalf("admin delete: %d", status)
	}
	if status, _, _ := f.call("DELETE", "/v1/jobs/"+morning, other, "", false); status != 404 {
		t.Fatalf("someone else removes it: %d", status)
	}
	if status, _, _ := f.call("DELETE", "/v1/jobs/"+morning, person, "", false); status != 204 {
		t.Fatalf("owner removes it: %d", status)
	}
	if _, b8, _ := f.call("GET", "/v1/jobs", person, "", false); strings.Contains(string(b8), "job_") {
		t.Fatalf("all gone: %s", b8)
	}
}
