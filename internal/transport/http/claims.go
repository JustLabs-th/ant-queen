package httptransport

import (
	"encoding/json"
	"net/http"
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
