package httptransport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/identity"
	"ant-queen/internal/jobs"
	"ant-queen/internal/store"
)

// jobsAPI is a person's side of worker jobs (docs/worker-jobs.md), with their bearer token as on /v1/link/*, and
// the webhook other systems call.
type jobsAPI struct {
	store  *store.Store
	auth   *identity.Auth
	runner *jobs.Runner
}

// person is the caller of /v1/jobs, from their bearer token. A job belongs to a person with a row in users, so a
// service client gets none.
func (a jobsAPI) person(w http.ResponseWriter, r *http.Request) (identity.Principal, bool) {
	raw, ok := identity.BearerToken(r)
	if !ok {
		http.Error(w, "sign in to use your jobs", http.StatusUnauthorized)
		return identity.Principal{}, false
	}
	who, e := a.auth.BearerPrincipal(r.Context(), raw)
	if e != nil {
		http.Error(w, "sign in to use your jobs", http.StatusUnauthorized)
		return identity.Principal{}, false
	}
	if who.External {
		http.Error(w, "jobs belong to people who sign in, not to service clients", http.StatusForbidden)
		return identity.Principal{}, false
	}
	return who, true
}

// ownedJob is the job named in the path when the caller is its owner. Someone else's job is a 404, so it is not
// shown to exist.
func (a jobsAPI) ownedJob(w http.ResponseWriter, r *http.Request) (store.Job, bool) {
	who, ok := a.person(w, r)
	if !ok {
		return store.Job{}, false
	}
	job, e := a.store.Job(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(e, store.ErrNotFound) || e == nil && job.OwnerID != who.ID:
		http.NotFound(w, r)
		return store.Job{}, false
	case e != nil:
		http.Error(w, "jobs unavailable", http.StatusServiceUnavailable)
		return store.Job{}, false
	}
	return job, true
}

// RunNow is POST /v1/jobs/{id}/run: the job's owner starts a run now. 202 with the run; it goes on in the
// background, and a run already going is recorded as skipped.
func (a jobsAPI) RunNow(w http.ResponseWriter, r *http.Request) {
	job, ok := a.ownedJob(w, r)
	if !ok {
		return
	}
	a.start(w, r, job, jobs.Trigger{Kind: "manual"})
}

// WebhookSecret is POST /v1/jobs/{id}/webhook-secret: the owner of a webhook job gets a new secret, shown once; the
// old one stops working.
func (a jobsAPI) WebhookSecret(w http.ResponseWriter, r *http.Request) {
	job, ok := a.ownedJob(w, r)
	if !ok {
		return
	}
	secret, e := a.store.NewJobWebhookSecret(r.Context(), job.ID)
	switch {
	case errors.Is(e, store.ErrNotFound):
		http.Error(w, "only a webhook job has a secret", http.StatusConflict)
		return
	case e != nil:
		http.Error(w, "the secret could not be made", http.StatusServiceUnavailable)
		return
	}
	_ = a.store.Audit(r.Context(), job.OwnerID, "job.webhook_secret", "job:"+job.ID, r.Header.Get("X-Request-ID"))
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]string{"secret": secret, "url": "/v1/jobs/" + job.ID + "/hook"})
}

// Hook is POST /v1/jobs/{id}/hook: another system calls a webhook job. The signature is checked before anything
// else; a call that is not signed with the job's secret, or names no webhook job, is a 404 alike.
func (a jobsAPI) Hook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, jobs.MaxWebhookPayload))
	if e != nil {
		http.Error(w, "the body is larger than 64 KiB", http.StatusRequestEntityTooLarge)
		return
	}
	secret, e := a.store.JobWebhookSecret(r.Context(), id)
	if e != nil && !errors.Is(e, store.ErrNotFound) {
		http.Error(w, "jobs unavailable", http.StatusServiceUnavailable)
		return
	}
	if !jobs.SignedBy(secret, body, r.Header.Get("X-Hub-Signature-256")) {
		_ = a.store.Audit(r.Context(), "", "job.webhook_refused", "job:"+id, r.Header.Get("X-Request-ID"))
		http.NotFound(w, r)
		return
	}
	job, e := a.store.Job(r.Context(), id)
	if e != nil {
		http.Error(w, "jobs unavailable", http.StatusServiceUnavailable)
		return
	}
	if !job.Enabled {
		http.Error(w, "this job is paused", http.StatusConflict)
		return
	}
	a.start(w, r, job, jobs.Trigger{Kind: store.JobOnWebhook, Payload: body, Delivery: delivery(r)})
}

// delivery is the id the caller gave this call (Gitea's or GitHub's delivery header), to find it again.
func delivery(r *http.Request) string {
	for _, name := range []string{"X-Gitea-Delivery", "X-GitHub-Delivery"} {
		if id := r.Header.Get(name); id != "" && len(id) <= 100 {
			return id
		}
	}
	return ""
}

// start starts a run and answers 202 with it.
func (a jobsAPI) start(w http.ResponseWriter, r *http.Request, job store.Job, trigger jobs.Trigger) {
	run, e := a.runner.Start(r.Context(), job, trigger)
	if e != nil {
		http.Error(w, "the run could not start", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(run)
}

// jobView is a job as /v1/jobs and the Admin API show it: its time limit in minutes and, for a webhook job, the path
// other systems call.
type jobView struct {
	store.Job
	TimeLimitMinutes int    `json:"time_limit_minutes"`
	Hook             string `json:"hook,omitempty"`
}

func jobViewOf(j store.Job) jobView {
	v := jobView{Job: j, TimeLimitMinutes: int(j.TimeLimit / time.Minute)}
	if j.Trigger == store.JobOnWebhook {
		v.Hook = "/v1/jobs/" + j.ID + "/hook"
	}
	return v
}

func jobViewsOf(list []store.Job) []jobView {
	out := make([]jobView, len(list))
	for i, j := range list {
		out[i] = jobViewOf(j)
	}
	return out
}

// List is GET /v1/jobs: the caller's jobs.
func (a jobsAPI) List(w http.ResponseWriter, r *http.Request) {
	who, ok := a.person(w, r)
	if !ok {
		return
	}
	list, e := a.store.Jobs(r.Context(), who.ID)
	if e != nil {
		http.Error(w, "jobs unavailable", http.StatusServiceUnavailable)
		return
	}
	respond(w, map[string]any{"jobs": jobViewsOf(list)})
}

// Create is POST /v1/jobs: the caller makes a job for a worker they may drive, and owns it. A webhook job's secret
// comes back once, in `secret`.
func (a jobsAPI) Create(w http.ResponseWriter, r *http.Request) {
	who, ok := a.person(w, r)
	if !ok {
		return
	}
	var in struct {
		Name             string `json:"name"`
		Description      string `json:"description"`
		WorkerID         string `json:"worker_id"`
		Trigger          string `json:"trigger"`
		Schedule         string `json:"schedule"`
		TimeZone         string `json:"time_zone"`
		Prompt           string `json:"prompt"`
		Folder           string `json:"folder"`
		Model            string `json:"model"`
		TimeLimitMinutes int    `json:"time_limit_minutes"`
		Notify           string `json:"notify"`
	}
	if !decode(w, r, &in) {
		return
	}
	wk, e := a.store.Worker(r.Context(), in.WorkerID)
	if e != nil || wk.RevokedAt != nil {
		http.Error(w, "no such worker", http.StatusNotFound)
		return
	}
	grant, e := a.store.MayDrive(r.Context(), store.Subject{UserID: who.ID, Groups: who.Groups}, wk)
	if e != nil {
		http.Error(w, "access could not be checked", http.StatusServiceUnavailable)
		return
	}
	if !grant.Allowed {
		http.Error(w, "you may not drive this worker, so you cannot give it jobs", http.StatusForbidden)
		return
	}
	job, e := a.store.CreateJob(r.Context(), store.Job{
		Name: in.Name, Description: in.Description, WorkerID: wk.ID, OwnerID: who.ID, Trigger: in.Trigger,
		Schedule: in.Schedule, TimeZone: in.TimeZone, Prompt: in.Prompt, Folder: in.Folder, Model: in.Model,
		TimeLimit: time.Duration(in.TimeLimitMinutes) * time.Minute, Notify: in.Notify,
	}, time.Now())
	if e != nil {
		http.Error(w, e.Error(), http.StatusBadRequest)
		return
	}
	out := map[string]any{"job": jobViewOf(job)}
	if job.Trigger == store.JobOnWebhook {
		secret, e := a.store.NewJobWebhookSecret(r.Context(), job.ID)
		if e != nil {
			http.Error(w, "the job was made, but its webhook secret was not; make one again", http.StatusServiceUnavailable)
			return
		}
		out["secret"] = secret
	}
	_ = a.store.Audit(r.Context(), who.ID, "job.create", "job:"+job.ID+" worker:"+wk.ID, r.Header.Get("X-Request-ID"))
	w.Header().Set("Cache-Control", "no-store")
	respond(w, out)
}

// Update is PUT /v1/jobs/{id}: the owner changes what a job does and when (not its worker or trigger: make it again
// for those). Queen checks the job as it does a new one.
func (a jobsAPI) Update(w http.ResponseWriter, r *http.Request) {
	job, ok := a.ownedJob(w, r)
	if !ok {
		return
	}
	var in struct {
		Name             string `json:"name"`
		Description      string `json:"description"`
		Schedule         string `json:"schedule"`
		TimeZone         string `json:"time_zone"`
		Prompt           string `json:"prompt"`
		Folder           string `json:"folder"`
		Model            string `json:"model"`
		TimeLimitMinutes int    `json:"time_limit_minutes"`
		Notify           string `json:"notify"`
	}
	if !decode(w, r, &in) {
		return
	}
	job, e := a.store.UpdateJob(r.Context(), job.ID, store.JobEdit{
		Name: in.Name, Description: in.Description, Schedule: in.Schedule, TimeZone: in.TimeZone, Prompt: in.Prompt,
		Folder: in.Folder, Model: in.Model, TimeLimit: time.Duration(in.TimeLimitMinutes) * time.Minute, Notify: in.Notify,
	}, time.Now())
	if e != nil {
		http.Error(w, e.Error(), http.StatusBadRequest)
		return
	}
	_ = a.store.Audit(r.Context(), job.OwnerID, "job.update", "job:"+job.ID, r.Header.Get("X-Request-ID"))
	respond(w, jobViewOf(job))
}

// Pause is POST /v1/jobs/{id}/pause and Resume /resume: the owner stops or restarts a job's runs. Resuming does not
// make up the runs missed meanwhile.
func (a jobsAPI) Pause(w http.ResponseWriter, r *http.Request)  { a.setEnabled(w, r, false) }
func (a jobsAPI) Resume(w http.ResponseWriter, r *http.Request) { a.setEnabled(w, r, true) }

func (a jobsAPI) setEnabled(w http.ResponseWriter, r *http.Request, enabled bool) {
	job, ok := a.ownedJob(w, r)
	if !ok {
		return
	}
	job, e := a.store.SetJobEnabled(r.Context(), job.ID, enabled, time.Now())
	if e != nil {
		http.Error(w, "the job could not be changed", http.StatusServiceUnavailable)
		return
	}
	respond(w, jobViewOf(job))
}

// Delete is DELETE /v1/jobs/{id}: the owner removes a job and its runs.
func (a jobsAPI) Delete(w http.ResponseWriter, r *http.Request) {
	job, ok := a.ownedJob(w, r)
	if !ok {
		return
	}
	if e := a.store.DeleteJob(r.Context(), job.ID); e != nil {
		http.Error(w, "the job could not be removed", http.StatusServiceUnavailable)
		return
	}
	_ = a.store.Audit(r.Context(), job.OwnerID, "job.delete", "job:"+job.ID, r.Header.Get("X-Request-ID"))
	w.WriteHeader(http.StatusNoContent)
}

// Runs is GET /v1/jobs/{id}/runs: the owner sees the job's latest runs.
func (a jobsAPI) Runs(w http.ResponseWriter, r *http.Request) {
	job, ok := a.ownedJob(w, r)
	if !ok {
		return
	}
	runs, e := a.store.JobRuns(r.Context(), job.ID, 20)
	if e != nil {
		http.Error(w, "runs unavailable", http.StatusServiceUnavailable)
		return
	}
	respond(w, map[string]any{"runs": runs})
}
