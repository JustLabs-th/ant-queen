package httptransport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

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

// ownedJob is the job named in the path when the caller's bearer token is its owner's. Someone else's job is a
// 404, so it is not shown to exist.
func (a jobsAPI) ownedJob(w http.ResponseWriter, r *http.Request) (store.Job, bool) {
	raw, ok := identity.BearerToken(r)
	if !ok {
		http.Error(w, "sign in to use your jobs", http.StatusUnauthorized)
		return store.Job{}, false
	}
	who, e := a.auth.BearerPrincipal(r.Context(), raw)
	if e != nil {
		http.Error(w, "sign in to use your jobs", http.StatusUnauthorized)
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
