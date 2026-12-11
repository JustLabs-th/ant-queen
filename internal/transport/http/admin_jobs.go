package httptransport

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/store"
)

// The Admin side of worker jobs (docs/worker-jobs.md): every job, whoever owns it. People make and run their own
// in Drones; Admins see them all and can pause or remove any.

// Jobs lists every job, newest first.
func (a *Admin) Jobs(w http.ResponseWriter, r *http.Request) {
	list, e := a.Store.Jobs(r.Context(), "")
	if e != nil {
		http.Error(w, "jobs unavailable", http.StatusServiceUnavailable)
		return
	}
	respond(w, jobViewsOf(list))
}

// PauseJob stops a job's runs (Admin). Its owner can resume it.
func (a *Admin) PauseJob(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "job.pause", "job:"+id) {
		return
	}
	job, e := a.Store.SetJobEnabled(r.Context(), id, false, time.Now())
	switch {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case e != nil:
		http.Error(w, "the job could not be paused", http.StatusServiceUnavailable)
	default:
		respond(w, jobViewOf(job))
	}
}

// DeleteJob removes a job and its runs (Admin).
func (a *Admin) DeleteJob(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "job.delete", "job:"+id) {
		return
	}
	switch e := a.Store.DeleteJob(r.Context(), id); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case e != nil:
		http.Error(w, "the job could not be removed", http.StatusServiceUnavailable)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
