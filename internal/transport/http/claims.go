package httptransport

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"ant-queen/internal/identity"
)

// MyClaims returns what the identity provider sent at the caller's last browser sign-in, so the Roles
// page can show which claims and groups exist. It is the caller's own snapshot and nobody else's.
func (a *Admin) MyClaims(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := identity.From(r.Context())
	if a.Auth == nil || a.Config.Auth.Mode != "oidc" || p.External {
		respond(w, map[string]any{"available": false, "reason": "SSO is off, or you are using a service token, so there is no sign-in to show."})
		return
	}
	raw, at, e := a.Store.LastClaims(r.Context(), p.ID)
	if e != nil {
		http.Error(w, "claims unavailable", 503)
		return
	}
	if len(raw) == 0 {
		respond(w, map[string]any{"available": false, "reason": "Sign out and in again; this sign-in was made before claims were kept."})
		return
	}
	var snap json.RawMessage = raw
	var when *time.Time = at
	respond(w, map[string]any{"available": true, "at": when, "snapshot": snap})
}

// PreviewRoles says what role a person with the given groups would get under the mapping in force
// now. Without groups it uses the caller's own groups from their last sign-in. It changes nothing.
func (a *Admin) PreviewRoles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Groups []string `json:"groups"`
	}
	if !decode(w, r, &in) {
		return
	}
	if a.Auth == nil || a.Config.Auth.Mode != "oidc" {
		http.Error(w, "SSO is off, so there is no role mapping to preview", 400)
		return
	}
	if len(in.Groups) > 200 {
		http.Error(w, "too many groups", 400)
		return
	}
	groups := make([]string, 0, len(in.Groups))
	for _, g := range in.Groups {
		if g = strings.TrimPrefix(strings.TrimSpace(g), "/"); g != "" && len(g) <= 300 {
			groups = append(groups, g)
		}
	}
	subject := ""
	if len(in.Groups) == 0 {
		// The caller's own sign-in: their groups and their subject.
		p := identity.From(r.Context())
		raw, _, e := a.Store.LastClaims(r.Context(), p.ID)
		if e != nil {
			http.Error(w, "claims unavailable", 503)
			return
		}
		var snap struct {
			Groups []string `json:"groups"`
		}
		_ = json.Unmarshal(raw, &snap)
		groups = snap.Groups
		_ = a.Store.DB.QueryRow(r.Context(), `SELECT subject FROM users WHERE id=$1`, p.ID).Scan(&subject)
	}
	respond(w, map[string]any{"groups": groups, "result": a.Auth.Preview(r.Context(), subject, groups)})
}
