package httptransport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/identity"
	"ant-queen/internal/jobs"
	"ant-queen/internal/store"
)

// jobsAPI is a person's side of worker jobs (docs/worker-jobs.md), with their bearer token as on /v1/link/*.
type jobsAPI struct {
	store  *store.Store
	auth   *identity.Auth
	runner *jobs.Runner
}

// RunNow is POST /v1/jobs/{id}/run: the job's owner starts a run now. 202 with the run; it goes on in the
// background, and a run already going is recorded as skipped.
func (a jobsAPI) RunNow(w http.ResponseWriter, r *http.Request) {
	raw, ok := identity.BearerToken(r)
	if !ok {
		http.Error(w, "sign in to run a job", http.StatusUnauthorized)
		return
	}
	who, e := a.auth.BearerPrincipal(r.Context(), raw)
	if e != nil {
		http.Error(w, "sign in to run a job", http.StatusUnauthorized)
		return
	}
	job, e := a.store.Job(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(e, store.ErrNotFound) || e == nil && job.OwnerID != who.ID:
		http.NotFound(w, r) // someone else's job is not shown to exist
		return
	case e != nil:
		http.Error(w, "jobs unavailable", http.StatusServiceUnavailable)
		return
	}
	run, e := a.runner.Start(r.Context(), job, "manual")
	if e != nil {
		http.Error(w, "the run could not start", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(run)
}
