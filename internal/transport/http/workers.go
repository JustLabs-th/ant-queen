package httptransport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

// The Admin side of the worker link (docs/worker-link.md): enrolled machines, enrollment tokens and who
// may drive what. Reading is for Admins; adding access and enrolling are for Owners.

// workerView is a worker as the Admin UI shows it: the stored row plus whether it is connected now.
type workerView struct {
	store.Worker
	Online   bool `json:"online"`
	Sessions int  `json:"sessions"`
}

// Workers lists every worker with its live state.
func (a *Admin) Workers(w http.ResponseWriter, r *http.Request) {
	list, e := a.Store.Workers(r.Context())
	if e != nil {
		http.Error(w, "workers unavailable", 503)
		return
	}
	out := make([]workerView, 0, len(list))
	for _, wk := range list {
		v := workerView{Worker: wk}
		if a.Link != nil {
			v.Online, v.Sessions = a.Link.Hub.Online(wk.ID), a.Link.Hub.SessionCount(wk.ID)
		}
		out = append(out, v)
	}
	respond(w, out)
}

// CreateEnrollment makes a one-time token for a new worker (Owner). The token is shown once.
func (a *Admin) CreateEnrollment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Label     string  `json:"label"`
		AgentRole *string `json:"agent_role"`
		TTLHours  int     `json:"ttl_hours"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Label = strings.TrimSpace(in.Label)
	if !store.ValidLabel(in.Label) || in.TTLHours < 0 || in.TTLHours > 24*30 {
		http.Error(w, "label is letters, digits, dot, dash and underscore; ttl_hours is up to 720", 400)
		return
	}
	ttl := store.EnrollmentTTL
	if in.TTLHours > 0 {
		ttl = time.Duration(in.TTLHours) * time.Hour
	}
	if !a.audit(w, r, "worker.enrollment_create", "label:"+in.Label) {
		return
	}
	token, expires, e := a.Store.CreateEnrollment(r.Context(), in.Label, in.AgentRole, identity.From(r.Context()).ID, ttl)
	if e != nil {
		http.Error(w, "enrollment unavailable", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]any{"token": token, "expires_at": expires, "label": in.Label})
}

// PutWorkerInstructions replaces what a worker is for (Admin). Wrapped in rechecking, so the sessions open on it,
// which run under the old instructions, end and are opened again under the new ones.
func (a *Admin) PutWorkerInstructions(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Instructions string `json:"instructions"`
	}
	if !decode(w, r, &in) {
		return
	}
	if e := store.ValidWorkerInstructions(in.Instructions); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if !a.audit(w, r, "worker.instructions", "worker:"+id) {
		return
	}
	switch e := a.Store.SetWorkerInstructions(r.Context(), id, in.Instructions); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case e != nil:
		http.Error(w, "instructions could not be saved", 503)
	default:
		w.WriteHeader(204)
	}
}

// RevokeWorker ends a worker's right to connect and drops its connection and sessions (Owner).
func (a *Admin) RevokeWorker(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "worker.revoke", "worker:"+id) {
		return
	}
	switch e := a.Store.RevokeWorker(r.Context(), id); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case e != nil:
		http.Error(w, "revoke failed", 503)
		return
	}
	if a.Link != nil {
		a.Link.Hub.DisconnectWorker(id, "worker revoked")
	}
	w.WriteHeader(204)
}

// WorkerAccess lists who may drive which worker.
func (a *Admin) WorkerAccess(w http.ResponseWriter, r *http.Request) {
	list, e := a.Store.AccessList(r.Context())
	if e != nil {
		http.Error(w, "access unavailable", 503)
		return
	}
	respond(w, list)
}

// GrantWorkerAccess lets a person, group or service client drive a worker or a label (Owner).
func (a *Admin) GrantWorkerAccess(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind    string  `json:"kind"`
		Subject string  `json:"subject"`
		Worker  *string `json:"worker"`
		Label   *string `json:"label"`
		Role    *string `json:"role"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Subject = strings.TrimSpace(in.Subject)
	if in.Kind != "group" && in.Kind != "user" && in.Kind != "client" || in.Subject == "" || len(in.Subject) > 200 || (in.Worker == nil) == (in.Label == nil) {
		http.Error(w, "give kind (group, user or client), a subject, and exactly one of worker or label", 400)
		return
	}
	if in.Label != nil && !store.ValidLabel(*in.Label) {
		http.Error(w, "invalid label", 400)
		return
	}
	if in.Worker != nil {
		if _, e := a.Store.Worker(r.Context(), *in.Worker); errors.Is(e, store.ErrNotFound) {
			http.Error(w, "no such worker", 400)
			return
		}
	}
	if in.Kind == "user" {
		// A user grant names a person who exists: users.id, not an address.
		var one int
		if e := a.Store.DB.QueryRow(r.Context(), `SELECT 1 FROM users WHERE id = $1`, in.Subject).Scan(&one); e != nil {
			http.Error(w, "no such user (use the user's id from People)", 400)
			return
		}
	}
	target := in.Kind + ":" + in.Subject + " -> "
	if in.Worker != nil {
		target += "worker:" + *in.Worker
	} else {
		target += "label:" + *in.Label
	}
	if in.Role != nil {
		target += " role:" + *in.Role
	}
	if !a.audit(w, r, "worker.access_grant", target) {
		return
	}
	acc, e := a.Store.GrantAccess(r.Context(), in.Kind, in.Subject, in.Worker, in.Label, in.Role, identity.From(r.Context()).ID)
	if e != nil {
		http.Error(w, "grant failed", 503)
		return
	}
	respond(w, acc)
}

// RevokeWorkerAccess removes one grant (Admin). Sessions it allowed end at once (rechecking in the router).
func (a *Admin) RevokeWorkerAccess(w http.ResponseWriter, r *http.Request) {
	id, e := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if e != nil {
		http.Error(w, "invalid id", 400)
		return
	}
	if !a.audit(w, r, "worker.access_revoke", "access:"+strconv.FormatInt(id, 10)) {
		return
	}
	switch e := a.Store.RevokeAccess(r.Context(), id); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case e != nil:
		http.Error(w, "revoke failed", 503)
	default:
		w.WriteHeader(204)
	}
}
