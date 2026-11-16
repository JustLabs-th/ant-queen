package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"ant-queen/internal/capture"
	"ant-queen/internal/config"
	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

type Admin struct {
	Store   *store.Store
	Config  config.Config
	Archive capture.Archive
}

func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON body", 400)
		return false
	}
	return true
}
func (a *Admin) audit(w http.ResponseWriter, r *http.Request, action, target string) bool {
	if e := a.Store.Audit(r.Context(), identity.From(r.Context()).ID, action, target, r.Header.Get("X-Request-ID")); e != nil {
		http.Error(w, "audit unavailable", 503)
		return false
	}
	return true
}
func (a *Admin) Keys(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.Keys(r.Context())
	if e != nil {
		http.Error(w, "keys unavailable", 503)
		return
	}
	respond(w, v)
}
func (a *Admin) CreateKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string   `json:"name"`
		Models      []string `json:"allowed_models"`
		RPM         int      `json:"rpm"`
		Concurrency int      `json:"concurrency"`
		Budget      int64    `json:"monthly_budget_microusd"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == "" || len(in.Name) > 120 || len(in.Models) == 0 || in.RPM < 1 || in.RPM > 100000 || in.Concurrency < 1 || in.Concurrency > 10000 || in.Budget < 0 {
		http.Error(w, "invalid key settings", 400)
		return
	}
	for _, m := range in.Models {
		if _, e := a.Store.Model(r.Context(), m); e != nil {
			http.Error(w, "unknown model alias", 400)
			return
		}
	}
	p := identity.From(r.Context())
	var owner *string
	if p.ID != "anonymous" && !p.External {
		owner = &p.ID
	}
	if !a.audit(w, r, "key.create_attempt", in.Name) {
		return
	}
	k, token, e := a.Store.CreateKey(r.Context(), store.Key{Name: in.Name, Models: in.Models, RPM: in.RPM, Concurrency: in.Concurrency, Budget: in.Budget, Owner: owner})
	if e != nil {
		http.Error(w, "key creation failed", 503)
		return
	}
	respond(w, map[string]any{"key": k, "token": token})
}
func (a *Admin) Policies(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.Policies(r.Context())
	if e != nil {
		http.Error(w, "policies unavailable", 503)
		return
	}
	respond(w, v)
}

// PutPolicy creates or replaces the policy of an IdP group ("org-admins") or service client ("client:ai-service").
func (a *Admin) PutPolicy(w http.ResponseWriter, r *http.Request) {
	var in store.Policy
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimPrefix(strings.TrimSpace(in.Name), "/")
	if in.Name == "" || len(in.Name) > 200 || len(in.Models) == 0 || in.RPM < 1 || in.RPM > 100000 || in.Concurrency < 1 || in.Concurrency > 10000 || in.Budget < 0 {
		http.Error(w, "invalid policy settings", 400)
		return
	}
	for _, m := range in.Models {
		if _, e := a.Store.Model(r.Context(), m); e != nil {
			http.Error(w, "unknown model alias", 400)
			return
		}
	}
	if !a.audit(w, r, "policy.put", in.Name) {
		return
	}
	if a.Store.PutPolicy(r.Context(), in) != nil {
		http.Error(w, "policy update failed", 503)
		return
	}
	respond(w, in)
}
func (a *Admin) DeletePolicy(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Query().Get("name"), "/")
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}
	if !a.audit(w, r, "policy.delete", name) {
		return
	}
	switch e := a.Store.DeletePolicy(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case e != nil:
		http.Error(w, "policy delete failed", 503)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
func (a *Admin) RevokeKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "key.revoke_attempt", id) {
		return
	}
	e := a.Store.Revoke(r.Context(), id)
	if errors.Is(e, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, "revoke failed", 503)
		return
	}
	w.WriteHeader(204)
}
func (a *Admin) RotateKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "key.rotate_attempt", id) {
		return
	}
	token, e := a.Store.Rotate(r.Context(), id)
	if errors.Is(e, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, "rotation failed", 503)
		return
	}
	respond(w, map[string]string{"token": token})
}
// providerMap returns operator-config providers plus those added from the UI, with source and key status only.
func (a *Admin) providerMap(ctx context.Context) (map[string]config.Provider, map[string]map[string]any, error) {
	full := map[string]config.Provider{}
	view := map[string]map[string]any{}
	for n, p := range a.Config.Providers {
		full[n] = p
		view[n] = map[string]any{"type": p.Type, "base_url": p.BaseURL, "configured": p.APIKey != "", "source": "config"}
	}
	ui, e := a.Store.UIProviders(ctx)
	if e != nil {
		return nil, nil, e
	}
	for _, p := range ui {
		if _, dup := full[p.Name]; dup {
			continue
		}
		full[p.Name] = config.Provider{Type: p.Type, BaseURL: p.BaseURL}
		view[p.Name] = map[string]any{"type": p.Type, "base_url": p.BaseURL, "configured": p.Configured, "source": "ui"}
	}
	return full, view, nil
}
func (a *Admin) Models(w http.ResponseWriter, r *http.Request) {
	m, e := a.Store.Models(r.Context())
	if e != nil {
		http.Error(w, "catalog unavailable", 503)
		return
	}
	_, providers, e := a.providerMap(r.Context())
	if e != nil {
		http.Error(w, "providers unavailable", 503)
		return
	}
	respond(w, map[string]any{"models": m, "providers": providers})
}

var providerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func validProviderURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}
func (a *Admin) PutProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var in struct {
		Type    string  `json:"type"`
		BaseURL string  `json:"base_url"`
		APIKey  *string `json:"api_key"`
	}
	if !decode(w, r, &in) {
		return
	}
	switch {
	case !providerName.MatchString(name):
		http.Error(w, "invalid provider name: use letters, digits, '.', '-' or '_' (max 64)", 400)
		return
	case in.Type != "openai" && in.Type != "anthropic":
		http.Error(w, "invalid provider type", 400)
		return
	case !validProviderURL(in.BaseURL):
		http.Error(w, "invalid base URL: use http(s)://host/path without credentials or query", 400)
		return
	}
	if _, ok := a.Config.Providers[name]; ok {
		http.Error(w, "provider is defined in operator config and cannot be changed here", 409)
		return
	}
	in.BaseURL = strings.TrimRight(in.BaseURL, "/")
	if !a.audit(w, r, "provider.update_attempt", name) {
		return
	}
	if e := a.Store.PutUIProvider(r.Context(), name, in.Type, in.BaseURL, in.APIKey); e != nil {
		http.Error(w, "provider update failed", 503)
		return
	}
	w.WriteHeader(204)
}
func (a *Admin) DeleteProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if _, ok := a.Config.Providers[name]; ok {
		http.Error(w, "provider is defined in operator config", 409)
		return
	}
	if !a.audit(w, r, "provider.delete_attempt", name) {
		return
	}
	switch e := a.Store.DeleteUIProvider(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(e, store.ErrInUse):
		http.Error(w, "provider is used by a model alias", 409)
	case e != nil:
		http.Error(w, "provider delete failed", 503)
	default:
		w.WriteHeader(204)
	}
}
func (a *Admin) PutModel(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if len(name) < 1 || len(name) > 120 {
		http.Error(w, "invalid alias", 400)
		return
	}
	var m config.Model
	if !decode(w, r, &m) {
		return
	}
	c := a.Config
	providers, _, e := a.providerMap(r.Context())
	if e != nil {
		http.Error(w, "providers unavailable", 503)
		return
	}
	c.Providers = providers
	c.Models = map[string]config.Model{name: m}
	if c.Validate() != nil || m.MaxInputTokens > 10000000 || m.MaxOutputTokens > 1000000 || m.InputUSDPerMillion > 1000000 || m.OutputUSDPerMillion > 1000000 {
		http.Error(w, "invalid model configuration", 400)
		return
	}
	if !a.audit(w, r, "model.update_attempt", name) {
		return
	}
	if e := a.Store.SetModel(r.Context(), name, m); e != nil {
		http.Error(w, "model update failed", 503)
		return
	}
	respond(w, m)
}
func (a *Admin) Requests(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	status, _ := strconv.Atoi(q.Get("status"))
	if q.Get("after") != "" {
		if _, e := time.Parse(time.RFC3339Nano, q.Get("after")); e != nil {
			http.Error(w, "invalid after timestamp", 400)
			return
		}
	}
	if q.Get("before") != "" {
		if _, e := time.Parse(time.RFC3339Nano, q.Get("before")); e != nil {
			http.Error(w, "invalid before timestamp", 400)
			return
		}
	}
	v, e := a.Store.Requests(r.Context(), store.Filter{Model: q.Get("model"), KeyID: q.Get("key_id"), Owner: q.Get("owner_user_id"), State: q.Get("state"), Status: status, Before: q.Get("before"), After: q.Get("after"), Limit: limit})
	if e != nil {
		http.Error(w, "requests unavailable", 503)
		return
	}
	respond(w, v)
}
func (a *Admin) Request(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	meta, e := a.Store.Request(r.Context(), id)
	if errors.Is(e, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, "request unavailable", 503)
		return
	}
	attempts, e := a.Store.JSONRows(r.Context(), `SELECT row_to_json(t) FROM (SELECT * FROM request_attempts WHERE request_id=$1 ORDER BY ordinal) t`, id)
	if e != nil {
		http.Error(w, "attempts unavailable", 503)
		return
	}
	respond(w, map[string]any{"request": meta, "attempts": attempts})
}
func (a *Admin) Payload(w http.ResponseWriter, r *http.Request) {
	if !identity.From(r.Context()).CanReadPayload {
		http.Error(w, "payload permission required", 403)
		return
	}
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "request.payload_read", id) {
		return
	}
	// Consistent snapshot prevents a concurrent archive from appearing as an empty payload.
	tx, e := a.Store.DB.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if e != nil {
		http.Error(w, "payload unavailable", 503)
		return
	}
	defer tx.Rollback(r.Context())
	var archive *string
	var encrypted bool
	e = tx.QueryRow(r.Context(), `SELECT archive_key, encrypted FROM requests WHERE id=$1`, id).Scan(&archive, &encrypted)
	if errors.Is(e, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, "payload unavailable", 503)
		return
	}
	var events []store.Event
	if archive == nil {
		events, e = store.Events(r.Context(), tx, id)
	} else {
		var b []byte
		b, e = a.Archive.Get(r.Context(), *archive)
		if e == nil {
			e = json.Unmarshal(b, &events)
		}
	}
	if e != nil {
		http.Error(w, "payload unavailable", 503)
		return
	}
	out := []any{}
	for _, v := range events {
		b, e := a.Store.OpenCapture(v.Payload, id, encrypted)
		if e != nil {
			http.Error(w, "payload decryption failed", 503)
			return
		}
		out = append(out, map[string]any{"id": v.ID, "attempt_id": v.AttemptID, "stage": v.Stage, "created_at": v.CreatedAt, "payload_base64": b, "payload_text": string(b)})
	}
	respond(w, out)
}
func (a *Admin) Overview(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.JSONRows(r.Context(), `SELECT row_to_json(t) FROM (SELECT count(*) AS requests,count(*) FILTER(WHERE state='completed') AS completed,COALESCE(sum(input_tokens+output_tokens),0) AS tokens,COALESCE(sum(cost_microusd),0) AS cost_microusd,count(*) FILTER(WHERE usage_status IN ('estimated_unknown','partially_estimated')) AS estimated_requests FROM requests WHERE started_at>=date_trunc('month',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') t`)
	if e != nil {
		http.Error(w, "overview unavailable", 503)
		return
	}
	respond(w, v[0])
}
func (a *Admin) Audit(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.JSONRows(r.Context(), `SELECT row_to_json(t) FROM (SELECT * FROM audit_events ORDER BY id DESC LIMIT 100) t`)
	if e != nil {
		http.Error(w, "audit unavailable", 503)
		return
	}
	respond(w, v)
}
func (a *Admin) Users(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.JSONRows(r.Context(), `SELECT row_to_json(t) FROM (SELECT id,email,subject,role,can_read_payload,created_at FROM users ORDER BY created_at DESC) t`)
	if e != nil {
		http.Error(w, "users unavailable", 503)
		return
	}
	respond(w, v)
}
func (a *Admin) UpdateUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Role    string `json:"role"`
		Payload bool   `json:"can_read_payload"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Role != identity.RoleOwner && in.Role != identity.RoleAdmin && in.Role != identity.RoleViewer {
		http.Error(w, "invalid role", 400)
		return
	}
	id := chi.URLParam(r, "id")
	if id == identity.From(r.Context()).ID {
		http.Error(w, "cannot modify own permissions", 400)
		return
	}
	if !a.audit(w, r, "user.update_attempt", id) {
		return
	}
	tag, e := a.Store.DB.Exec(r.Context(), `UPDATE users SET role=$2,can_read_payload=$3 WHERE id=$1`, id, in.Role, in.Payload)
	if e != nil {
		http.Error(w, "user update failed", 503)
		return
	}
	if tag.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(204)
}

// Settings returns the gateway-wide settings an Owner can change in the UI.
func (a *Admin) Settings(w http.ResponseWriter, r *http.Request) {
	on, e := a.Store.CaptureEncryption(r.Context())
	if e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	respond(w, map[string]any{"capture_encryption": on})
}

// PutSettings changes them. Turning capture encryption off applies to requests that start
// afterwards; captures already stored keep the mode they were written with.
func (a *Admin) PutSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaptureEncryption *bool `json:"capture_encryption"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.CaptureEncryption == nil {
		http.Error(w, "capture_encryption required", 400)
		return
	}
	action := "settings.capture_encryption_off"
	if *in.CaptureEncryption {
		action = "settings.capture_encryption_on"
	}
	if !a.audit(w, r, action, store.CaptureEncryptionKey) {
		return
	}
	if e := a.Store.SetCaptureEncryption(r.Context(), *in.CaptureEncryption); e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	respond(w, map[string]any{"capture_encryption": *in.CaptureEncryption})
}
