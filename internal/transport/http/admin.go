package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"ant-queen/internal/capture"
	"ant-queen/internal/config"
	"ant-queen/internal/gateway"
	"ant-queen/internal/identity"
	"ant-queen/internal/link"
	"ant-queen/internal/store"
)

type Admin struct {
	Store   *store.Store
	Config  config.Config
	Archive capture.Archive
	// Mail is the gateway's, so what is saved here is what the email tool uses.
	Mail *gateway.MailSource
	// Link is the worker relay, which knows which workers are connected.
	Link *link.Handler
	// Auth is the sign-in side; the SSO settings page reads and tests the live connection through it.
	Auth *identity.Auth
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
	v, e := a.Store.Keys(r.Context(), r.URL.Query().Get("include_removed") == "1")
	if e != nil {
		http.Error(w, "keys unavailable", 503)
		return
	}
	respond(w, v)
}
func (a *Admin) CreateKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PolicyName  string   `json:"policy_name"`
		Name        string   `json:"name"`
		Models      []string `json:"allowed_models"`
		RPM         int      `json:"rpm"`
		Concurrency int      `json:"concurrency"`
		Budget      int64    `json:"monthly_budget_microusd"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.PolicyName != "" && (in.Models != nil || in.RPM != 0 || in.Concurrency != 0 || in.Budget != 0) {
		http.Error(w, "Choose a policy or custom limits, not both.", 400)
		return
	}
	if in.Name == "" || len(in.Name) > 120 || (in.PolicyName == "" && (len(in.Models) == 0 || in.RPM < 1 || in.RPM > 100000 || in.Concurrency < 1 || in.Concurrency > 10000 || in.Budget < 0)) {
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
	k, token, e := a.Store.CreateKey(r.Context(), store.Key{PolicyName: in.PolicyName, Name: in.Name, Models: in.Models, RPM: in.RPM, Concurrency: in.Concurrency, Budget: in.Budget, Owner: owner})
	if errors.Is(e, store.ErrNoPolicy) {
		http.Error(w, "Policy no longer exists. Refresh and choose another.", 409)
		return
	}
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

// PutPolicy creates or replaces a named policy: models and limits that roles give, or that a service client
// ("client:ai-service") has.
func (a *Admin) PutPolicy(w http.ResponseWriter, r *http.Request) {
	var in store.Policy
	if !decode(w, r, &in) {
		return
	}
	if !a.validatePolicy(w, r, &in) {
		return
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

func (a *Admin) validatePolicy(w http.ResponseWriter, r *http.Request, in *store.Policy) bool {
	in.Name = strings.TrimPrefix(strings.TrimSpace(in.Name), "/")
	if in.Name == "" || len(in.Name) > 200 || len(in.Models) == 0 || in.RPM < 1 || in.RPM > 100000 || in.Concurrency < 1 || in.Concurrency > 10000 || in.Budget < 0 {
		http.Error(w, "invalid policy settings", 400)
		return false
	}
	for _, m := range in.Models {
		if _, e := a.Store.Model(r.Context(), m); e != nil {
			http.Error(w, "unknown model alias", 400)
			return false
		}
	}
	if len(in.Connectors) > 100 {
		http.Error(w, "too many connectors", 400)
		return false
	}
	for _, c := range in.Connectors {
		if slices.Contains(gateway.BuiltinConnectors, c) {
			continue // provided by the gateway itself; it works once the configuration enables it
		}
		if _, e := a.Store.Connector(r.Context(), c); e != nil {
			http.Error(w, "unknown connector", 400)
			return false
		}
	}
	return true
}

func (a *Admin) PreviewPolicy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Draft store.Policy `json:"draft"`
		Include []string `json:"include"`
	}
	if !decode(w, r, &in) || !a.validatePolicy(w, r, &in.Draft) {
		return
	}
	all, err := a.Store.Policies(r.Context())
	if err != nil {
		http.Error(w, "Policies unavailable.", 503)
		return
	}
	sources := []store.Policy{in.Draft}
	for _, p := range all {
		if p.Name != in.Draft.Name && slices.Contains(in.Include, p.Name) {
			sources = append(sources, p)
		}
	}
	if len(sources) != len(in.Include)+1 {
		http.Error(w, "Policy selection changed. Refresh and try again.", 409)
		return
	}
	effective, err := store.MergePolicies(sources)
	if err != nil {
		http.Error(w, "Could not combine policies.", 400)
		return
	}
	respond(w, map[string]any{"effective": effective, "sources": sources})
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
	case errors.Is(e, store.ErrInUse):
		http.Error(w, "This policy is linked to active API keys. Replace and revoke those keys first.", 409)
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
// RemoveKey takes a revoked key off the list; its requests stay in the logs.
func (a *Admin) RemoveKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "key.remove_attempt", id) {
		return
	}
	switch e := a.Store.RemoveKey(r.Context(), id); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(e, store.ErrInUse):
		http.Error(w, "revoke the key before removing it", 409)
	case e != nil:
		http.Error(w, "remove failed", 503)
	default:
		w.WriteHeader(204)
	}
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
		if p.EngineKind!="" {view[p.Name]["engine_kind"],view[p.Name]["engine_node"]=p.EngineKind,p.EngineNode}
	}
	return full, view, nil
}
func (a *Admin) Models(w http.ResponseWriter, r *http.Request, g *gateway.Gateway) {
	m, e := a.Store.Models(r.Context())
	if e != nil {
		http.Error(w, "catalog unavailable", 503)
		return
	}
	full, providers, e := a.providerMap(r.Context())
	if e != nil {
		http.Error(w, "providers unavailable", 503)
		return
	}
	health, err := g.CatalogHealth(r.Context(), m, full)
	if err != nil {
		http.Error(w, "routing state unavailable", 503)
		return
	}
	respond(w, map[string]any{"models": m, "providers": providers, "route_health": health})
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
	if e := a.Store.PutUIProvider(r.Context(), name, in.Type, in.BaseURL, in.APIKey); errors.Is(e,store.ErrInUse) {
		http.Error(w,"registered engine origin and protocol are immutable; register a new engine instead",409)
		return
	} else if e != nil {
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

// connectorName is the provider rule without "." and "__": a connector name prefixes its tool
// names as <connector>__<tool>, which must stay unambiguous and survive clients that keep only
// [A-Za-z0-9_-] in tool names.
var connectorName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

var headerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// validAuthHeader accepts a header name for a shared credential, except those the gateway or the
// HTTP transport set themselves.
func validAuthHeader(h string) bool {
	if !headerName.MatchString(h) {
		return false
	}
	switch strings.ToLower(h) {
	case "host", "content-length", "content-type", "transfer-encoding", "connection", "upgrade", "te", "trailer",
		"keep-alive", "accept", "accept-encoding", "cookie", "mcp-session-id", "mcp-protocol-version", "user-agent":
		return false
	}
	return !strings.HasPrefix(strings.ToLower(h), "proxy-")
}

func validConnectorName(n string) bool {
	return !slices.Contains(gateway.BuiltinConnectors, strings.ToLower(n)) && connectorName.MatchString(n) && !strings.Contains(n, "__") && !strings.HasSuffix(n, "_")
}

// BuiltinConnectors lists the connectors the gateway provides itself, so a policy can grant them,
// and whether the configuration has turned each on.
func (a *Admin) BuiltinConnectors(w http.ResponseWriter, r *http.Request) {
	respond(w, []map[string]any{{"name": gateway.EmailConnector, "configured": a.Mail.Current(r.Context()).Mailer != nil}})
}

func (a *Admin) Connectors(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.Connectors(r.Context())
	if e != nil {
		http.Error(w, "connectors unavailable", 503)
		return
	}
	respond(w, v)
}

// PutConnector creates or changes a connector (Owner). The credential is sealed and never
// returned: omit it to keep the stored one, send "" to remove it.
func (a *Admin) PutConnector(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var in struct {
		Kind          string  `json:"kind"`
		URL           string  `json:"url"`
		Enabled       *bool   `json:"enabled"`
		Credential    *string `json:"credential"`
		Auth          string  `json:"auth"`
		OAuthIssuer   string  `json:"oauth_issuer"`
		OAuthClientID string  `json:"oauth_client_id"`
		OAuthScopes   string  `json:"oauth_scopes"`
		AuthHeader    string  `json:"auth_header"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Kind == "" {
		in.Kind = "remote_mcp"
	}
	if in.Auth == "" {
		in.Auth = store.ConnectorShared
	}
	in.URL = strings.TrimSpace(in.URL)
	in.OAuthIssuer = strings.TrimSuffix(strings.TrimSpace(in.OAuthIssuer), "/")
	in.OAuthClientID = strings.TrimSpace(in.OAuthClientID)
	in.OAuthScopes = strings.Join(strings.Fields(in.OAuthScopes), " ")
	in.AuthHeader = strings.TrimSpace(in.AuthHeader)
	if strings.EqualFold(in.AuthHeader, "Authorization") {
		in.AuthHeader = "" // the default, sent as Bearer
	}
	if in.Auth == store.ConnectorShared {
		in.OAuthIssuer, in.OAuthClientID, in.OAuthScopes = "", "", ""
	} else {
		in.AuthHeader = ""
	}
	switch {
	case in.AuthHeader != "" && !validAuthHeader(in.AuthHeader):
		http.Error(w, "invalid auth header: a header name (letters, digits and -) other than one the gateway sets itself", 400)
		return
	case in.Auth != store.ConnectorShared && in.Auth != store.ConnectorPerUser:
		http.Error(w, "invalid auth: shared or per_user", 400)
		return
	case in.Auth == store.ConnectorPerUser && (in.OAuthClientID == "" || len(in.OAuthClientID) > 256 || len(in.OAuthScopes) > 1024):
		http.Error(w, "per_user needs an OAuth client ID (max 256 characters) and at most 1024 characters of scopes", 400)
		return
	case !validConnectorName(name):
		http.Error(w, "invalid connector name: letters, digits, - and _ (max 64), no \"__\", not ending in _", 400)
		return
	case in.Kind != "remote_mcp":
		http.Error(w, "invalid connector kind: remote_mcp is the only kind", 400)
		return
	case in.Credential != nil && len(*in.Credential) > 8192:
		http.Error(w, "credential too long", 400)
		return
	}
	if e := gateway.NewConnectorNet(a.Config.Connectors).CheckURL(in.URL); e != nil {
		http.Error(w, "invalid connector URL: "+e.Error(), 400)
		return
	}
	if in.Auth == store.ConnectorPerUser {
		if e := gateway.NewConnectorNet(a.Config.Connectors).CheckURL(in.OAuthIssuer); e != nil {
			http.Error(w, "invalid OAuth issuer: "+e.Error(), 400)
			return
		}
	}
	enabled := in.Enabled == nil || *in.Enabled
	// The credential means something else in each mode (a bearer token or an OAuth client secret),
	// so switching modes without a new one removes the old one rather than reuse it.
	if old, e := a.Store.Connector(r.Context(), name); e == nil && old.Auth != in.Auth && in.Credential == nil {
		empty := ""
		in.Credential = &empty
	}
	credential := "kept"
	if in.Credential != nil {
		credential = "set"
		if *in.Credential == "" {
			credential = "removed"
		}
	}
	if !a.audit(w, r, "connector.put", fmt.Sprintf("%s enabled=%t auth=%s header=%s credential=%s", name, enabled, in.Auth, firstNonEmpty(in.AuthHeader, "Authorization"), credential)) {
		return
	}
	if e := a.Store.PutConnector(r.Context(), store.Connector{Name: name, Kind: in.Kind, URL: in.URL, Enabled: enabled, Auth: in.Auth, OAuthIssuer: in.OAuthIssuer, OAuthClientID: in.OAuthClientID, OAuthScopes: in.OAuthScopes, AuthHeader: in.AuthHeader}, in.Credential); e != nil {
		http.Error(w, "connector update failed", 503)
		return
	}
	c, e := a.Store.Connector(r.Context(), name)
	if e != nil {
		http.Error(w, "connector update failed", 503)
		return
	}
	respond(w, c)
}

func (a *Admin) DeleteConnector(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !a.audit(w, r, "connector.delete", name) {
		return
	}
	switch e := a.Store.DeleteConnector(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(e, store.ErrInUse):
		http.Error(w, "connector is granted by a policy or an API key; remove it there first", 409)
	case e != nil:
		http.Error(w, "connector delete failed", 503)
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
	providers, _, e := a.providerMap(r.Context())
	if e != nil {
		http.Error(w, "providers unavailable", 503)
		return
	}
	if config.ValidateModel(name, m, providers) != nil {
		http.Error(w, "invalid model configuration", 400)
		return
	}
	for _, f := range m.Fallbacks {
		target, err := a.Store.Model(r.Context(), f.Alias)
		if err != nil || target.Provider != f.Provider {
			http.Error(w, "Fallback unavailable or provider changed. Refresh and select it again.", 409)
			return
		}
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
// DeleteModel removes an alias added in the admin UI. One the operator config defines would come back at the next
// start, so it is refused.
func (a *Admin) DeleteModel(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if _, ok := a.Config.Models[name]; ok {
		http.Error(w, "model alias is defined in operator config; remove it there", 409)
		return
	}
	if !a.audit(w, r, "model.delete_attempt", name) {
		return
	}
	switch e := a.Store.DeleteModel(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(e, store.ErrInUse):
		http.Error(w, "Remove this alias from policies and fallback lists before deleting it.", 409)
	case e != nil:
		http.Error(w, "model delete failed", 503)
	default:
		w.WriteHeader(204)
	}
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
	if in.Role != identity.RoleOwner && in.Role != identity.RoleAdmin && in.Role != identity.RoleViewer && in.Role != identity.RoleNone {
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

// SignOutUser ends every sign-in of a person, browser and tools alike, for when someone leaves or a device is lost.
func (a *Admin) SignOutUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !a.audit(w, r, "user.sign_out", id) {
		return
	}
	switch e := a.Store.SignOut(r.Context(), id); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
	case e != nil:
		http.Error(w, "sign-out failed; try again", 503)
	default:
		w.WriteHeader(204)
	}
}

// Settings returns the gateway-wide settings: the values set in the Admin UI next to the
// operator config they add to, which the UI shows read-only.
func (a *Admin) Settings(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.Settings(r.Context())
	if e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	respond(w, a.settingsView(r.Context(), v))
}

func (a *Admin) settingsView(ctx context.Context, v store.Settings) map[string]any {
	c := a.Config.Auth
	eff := c
	if a.Auth != nil {
		eff = a.Auth.Effective(ctx)
	}
	list := func(l []string) []string {
		if l == nil {
			return []string{}
		}
		return l
	}
	return map[string]any{
		"capture_encryption": v.CaptureEncryption,
		"connector_capture":  v.ConnectorCapture,
		"retention_days":     v.RetentionDays,
		"service_clients":    list(v.ServiceClients),
		"client":             clientView(v.Client),
		"config": map[string]any{
			"auth_mode":       c.Mode,
			"groups_claim":    eff.GroupsClaim,
			"retention_days":  a.Config.Capture.RetentionDays,
			"owner_groups":    list(c.OwnerGroups),
			"admin_groups":    list(c.AdminGroups),
			"payload_groups":  list(c.PayloadGroups),
			"service_clients": list(c.ServiceClients),
			// Only how many: subjects are personal identifiers.
			"owner_subjects": len(c.OwnerSubjects),
			"admin_subjects": len(c.AdminSubjects),
			// How queen connects to the identity provider: what is in force now, and which values an
			// Owner set here instead of in the config file. The client secret is never sent, only
			// whether one is set.
			"sso": map[string]any{
				"issuer":                 eff.Issuer,
				"client_id":              eff.ClientID,
				"client_secret_set":      c.ClientSecret != "" || v.SSO.ClientSecretSeal != "",
				"service_audience":       eff.ServiceAudience,
				"device_client_id":       eff.DeviceClientID,
				"groups_claim":           eff.GroupsClaim,
				"allow_unverified_email": c.AllowUnverifiedEmail,
				"redirect_uri":           strings.TrimRight(a.Config.PublicURL, "/") + "/auth/callback",
				"login_url":              strings.TrimRight(a.Config.PublicURL, "/") + "/auth/login",
				"discovery_url":          strings.TrimRight(a.Config.PublicURL, "/") + "/.well-known/ant-queen",
				"set_here": map[string]bool{
					"issuer":           v.SSO.Issuer != "",
					"client_id":        v.SSO.ClientID != "",
					"client_secret":    v.SSO.ClientSecretSeal != "",
					"service_audience": v.SSO.ServiceAudience != "",
					"device_client_id": v.SSO.DeviceClientID != "",
					"groups_claim":     v.SSO.GroupsClaim != "",
				},
				"in_config": map[string]string{
					"issuer":           c.Issuer,
					"client_id":        c.ClientID,
					"service_audience": c.ServiceAudience,
					"device_client_id": c.DeviceClientID,
					"groups_claim":     c.GroupsClaim,
				},
			},
		},
	}
}

func clientView(c store.ClientSettings) store.ClientSettings {
	if c.DenyRules == nil {
		c.DenyRules = []string{}
	}
	return c
}

// connectorRule is the shape of a connector deny rule; mcpDenied in the gateway reads the pattern.
var connectorRule = regexp.MustCompile(`^mcp\(.+\)$`)

// cleanClient validates and tidies the settings for apps.
func (a *Admin) cleanClient(ctx context.Context, c store.ClientSettings) (store.ClientSettings, error) {
	c.DefaultModel = strings.TrimSpace(c.DefaultModel)
	if c.DefaultModel != "" {
		if _, e := a.Store.Model(ctx, c.DefaultModel); e != nil {
			return c, fmt.Errorf("client.default_model: no model alias %q", c.DefaultModel)
		}
	}
	if len(c.DenyRules) > 100 {
		return c, errors.New("client.deny_rules: at most 100 rules")
	}
	rules := []string{}
	for _, r := range c.DenyRules {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if len(r) > 500 || !connectorRule.MatchString(r) {
			return c, fmt.Errorf("client.deny_rules: %q is not a connector rule like mcp(<server>) or mcp(<server>__<tool>); what Codex may do is set on Drones Policy", r)
		}
		if !slices.Contains(rules, r) {
			rules = append(rules, r)
		}
	}
	c.DenyRules = rules
	c.Notice = strings.TrimSpace(c.Notice)
	if len(c.Notice) > 4000 {
		return c, errors.New("client.notice: at most 4000 characters")
	}
	return c, nil
}

// cleanNames trims entries, drops a leading "/" (Keycloak group paths), and rejects empty,
// overlong, duplicated or too many names.
func cleanNames(field string, in []string) ([]string, error) {
	if len(in) > 100 {
		return nil, fmt.Errorf("%s: at most 100 entries", field)
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimPrefix(strings.TrimSpace(v), "/")
		switch {
		case v == "":
			return nil, fmt.Errorf("%s: empty entry", field)
		case len(v) > 200:
			return nil, fmt.Errorf("%s: entries are at most 200 characters", field)
		case strings.ContainsAny(v, ",\r\n"):
			return nil, fmt.Errorf("%s: an entry cannot contain a comma or a line break", field)
		case slices.Contains(out, v):
			return nil, fmt.Errorf("%s: %q is listed twice", field, v)
		}
		out = append(out, v)
	}
	return out, nil
}

// PutSettings changes the fields present in the body (Owner only). Each change is audited with
// its new value. Capture encryption and retention apply to requests that start afterwards;
// role mapping applies at each person's next sign-in, and to SSO tokens on their next request.
func (a *Admin) PutSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaptureEncryption *bool                 `json:"capture_encryption"`
		RetentionDays     *int                  `json:"retention_days"`
		ServiceClients    *[]string             `json:"service_clients"`
		Client            *store.ClientSettings `json:"client"`
		ConnectorCapture  *bool                 `json:"connector_capture"`
		DefaultDriveLabel *string               `json:"default_drive_label"`
	}
	if !decode(w, r, &in) {
		return
	}
	type change struct {
		key, action, shown string
		value              any
	}
	var changes []change
	if in.CaptureEncryption != nil {
		action := "settings.capture_encryption_off"
		if *in.CaptureEncryption {
			action = "settings.capture_encryption_on"
		}
		changes = append(changes, change{store.CaptureEncryptionKey, action, fmt.Sprint(*in.CaptureEncryption), *in.CaptureEncryption})
	}
	if in.RetentionDays != nil {
		d := *in.RetentionDays
		if d < 0 || d > 3650 {
			http.Error(w, "retention_days must be 1 to 3650, or 0 for the config value", 400)
			return
		}
		var v any = d
		if d == 0 {
			v = nil
		}
		changes = append(changes, change{store.RetentionDaysKey, "settings.retention_days", fmt.Sprint(d), v})
	}
	for _, l := range []struct {
		key string
		in  *[]string
	}{{store.ServiceClientsKey, in.ServiceClients}} {
		if l.in == nil {
			continue
		}
		names, e := cleanNames(l.key, *l.in)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		var v any = names
		if len(names) == 0 {
			v = nil
		}
		changes = append(changes, change{l.key, "settings." + l.key, strings.Join(names, ","), v})
	}
	if in.ConnectorCapture != nil {
		action := "settings.connector_capture_off"
		if *in.ConnectorCapture {
			action = "settings.connector_capture_on"
		}
		changes = append(changes, change{store.ConnectorCaptureKey, action, fmt.Sprint(*in.ConnectorCapture), *in.ConnectorCapture})
	}
	if in.DefaultDriveLabel != nil {
		label := strings.TrimSpace(*in.DefaultDriveLabel)
		var v any = label
		if label == "" {
			v = nil
		} else if !store.ValidLabel(label) {
			http.Error(w, "default_drive_label is a worker label: letters, digits, dot, dash and underscore", 400)
			return
		}
		changes = append(changes, change{store.DefaultDriveLabelKey, "settings.default_drive_label", label, v})
	}
	if in.Client != nil {
		c, e := a.cleanClient(r.Context(), *in.Client)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		changes = append(changes, change{store.ClientKey, "settings.client", "default_model:" + c.DefaultModel + fmt.Sprintf(" deny_rules:%d", len(c.DenyRules)), c})
	}
	if len(changes) == 0 {
		http.Error(w, "no settings given", 400)
		return
	}
	for _, c := range changes {
		target := c.key + "=" + c.shown
		if len(target) > 500 {
			target = target[:500]
		}
		if !a.audit(w, r, c.action, target) {
			return
		}
		if e := a.Store.SetSetting(r.Context(), c.key, c.value); e != nil {
			http.Error(w, "settings unavailable", 503)
			return
		}
	}
	v, e := a.Store.Settings(r.Context())
	if e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	respond(w, a.settingsView(r.Context(), v))
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
