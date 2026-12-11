package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ant-queen/internal/store"
)

// Signing in to a tool (ant-drones, ant-worker, Ant Code) through queen, with the device-code flow of
// RFC 8628. The tool never talks to the identity provider: the person signs in at queen in a browser,
// queen applies its own rules, and the tool receives queen's tokens. docs/login-broker.md has the design.

// safeNext keeps a post-login redirect on this site: a path, never a URL to somewhere else.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return ""
	}
	return next
}

// sessionUser is the person signed in to the browser session, and the session cookie's value.
func (a *Auth) sessionUser(r *http.Request) (userID, cookie string, ok bool) {
	c, e := r.Cookie("gateway_session")
	if e != nil {
		return "", "", false
	}
	if e = a.Store.DB.QueryRow(r.Context(), `SELECT user_id FROM sessions WHERE token_hash=$1 AND expires_at>now()`, store.Hash(c.Value)).Scan(&userID); e != nil {
		return "", "", false
	}
	return userID, c.Value, true
}

func deviceCSRF(sessionCookie, userCode string) string {
	return store.Hash("device-approval|" + sessionCookie + "|" + userCode)
}

type devicePage struct {
	Title, Message, Code, CSRF string
	Approve                    bool
}

var devicePageTemplate = template.Must(template.New("device").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>
:root{color-scheme:light dark;font-family:system-ui,sans-serif}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:Canvas;color:CanvasText}
main{max-width:26rem;padding:2rem;border:1px solid color-mix(in srgb,CanvasText 20%,transparent);border-radius:12px}
h1{font-size:1.25rem;margin:0 0 .75rem}
.code{font:600 1.75rem ui-monospace,monospace;letter-spacing:.15em;margin:1rem 0}
button{font:inherit;padding:.5rem 1rem;border-radius:8px;border:1px solid color-mix(in srgb,CanvasText 30%,transparent);background:transparent;color:inherit;cursor:pointer}
button.primary{background:#1f7a4d;border-color:#1f7a4d;color:#fff}
form{display:flex;gap:.5rem;margin-top:1rem}
</style></head><body><main>
<h1>{{.Title}}</h1>
<p>{{.Message}}</p>
{{if .Code}}<p class="code">{{.Code}}</p>{{end}}
{{if .Approve}}
<p>Approve only if this code is the one your app is showing, and you started the sign-in yourself.</p>
<form method="post" action="/auth/device/decision">
<input type="hidden" name="user_code" value="{{.Code}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<button class="primary" name="decision" value="approve">Approve</button>
<button name="decision" value="deny">Deny</button>
</form>
{{end}}
</main></body></html>`))

func (a *Auth) page(w http.ResponseWriter, status int, p devicePage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	w.WriteHeader(status)
	_ = devicePageTemplate.Execute(w, p)
}

func (a *Auth) deviceClient(r *http.Request, id string) bool {
	return id != "" && id == a.Effective(r.Context()).DeviceClientID
}

func oauthError(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": detail})
}

// DeviceStart is POST /auth/device: a tool asks to sign someone in.
func (a *Auth) DeviceStart(w http.ResponseWriter, r *http.Request) {
	if a.Config.Auth.Mode != "oidc" {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() != nil || !a.deviceClient(r, r.PostForm.Get("client_id")) {
		oauthError(w, http.StatusBadRequest, "invalid_client", "unknown client_id")
		return
	}
	device, user, _, e := a.Store.CreateDeviceGrant(r.Context(), r.PostForm.Get("client_id"))
	if e != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "sign-in is unavailable")
		return
	}
	base := strings.TrimRight(a.Config.PublicURL, "/") + "/auth/device/verify"
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"device_code": device, "user_code": user,
		"verification_uri": base, "verification_uri_complete": base + "?user_code=" + url.QueryEscape(user),
		"expires_in": int(store.DeviceGrantTTL.Seconds()), "interval": 5,
	})
}

// DeviceVerify is GET /auth/device/verify: the person opens the link, signs in if needed, and sees the code.
func (a *Auth) DeviceVerify(w http.ResponseWriter, r *http.Request) {
	if a.Config.Auth.Mode != "oidc" {
		http.NotFound(w, r)
		return
	}
	code := store.NormalizeUserCode(r.URL.Query().Get("user_code"))
	if code == "" {
		a.page(w, http.StatusOK, devicePage{Title: "Sign in to your app", Message: "Open this page from the link your app shows, or add ?user_code=XXXX-XXXX to the address."})
		return
	}
	uid, cookie, ok := a.sessionUser(r)
	if !ok {
		http.Redirect(w, r, "/auth/login?next="+url.QueryEscape("/auth/device/verify?user_code="+code), http.StatusFound)
		return
	}
	g, e := a.Store.DeviceGrantByUserCode(r.Context(), code)
	if errors.Is(e, store.ErrNotFound) || (e == nil && (g.Status != "pending" || g.Expires.Before(time.Now()))) {
		a.page(w, http.StatusNotFound, devicePage{Title: "This code does not work", Message: "It was not found, has expired or was already used. Start the sign-in again in your app."})
		return
	}
	if e != nil {
		a.page(w, http.StatusServiceUnavailable, devicePage{Title: "Try again", Message: "Sign-in is unavailable right now."})
		return
	}
	a.page(w, http.StatusOK, devicePage{Title: "Sign in to your app?", Message: "You are signed in to queen. An app is asking to sign in as you.", Code: g.UserCode, CSRF: deviceCSRF(cookie, g.UserCode), Approve: true})
	_ = uid
}

// DeviceDecision is POST /auth/device/decision: approve or deny. Approval applies queen's rule: at least one
// of the person's roles must have a tool set (see mayUseTools).
func (a *Auth) DeviceDecision(w http.ResponseWriter, r *http.Request) {
	if a.Config.Auth.Mode != "oidc" {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	uid, cookie, ok := a.sessionUser(r)
	code := store.NormalizeUserCode(r.PostForm.Get("user_code"))
	if !ok || code == "" || r.PostForm.Get("csrf") != deviceCSRF(cookie, code) {
		a.page(w, http.StatusForbidden, devicePage{Title: "Sign in again", Message: "This page expired. Start the sign-in again in your app."})
		return
	}
	if r.PostForm.Get("decision") != "approve" {
		if a.Store.DecideDevice(r.Context(), code, uid, false, nil, "denied by the person") != nil {
			a.page(w, http.StatusNotFound, devicePage{Title: "This code does not work", Message: "It has expired or was already used."})
			return
		}
		_ = a.Store.Audit(r.Context(), uid, "auth.device_denied", code, store.ID())
		a.page(w, http.StatusOK, devicePage{Title: "Denied", Message: "The app was not signed in."})
		return
	}
	groups := a.groupsOf(r.Context(), uid)
	if reason, e := a.mayUseTools(r.Context(), uid, groups); e != nil {
		a.page(w, http.StatusServiceUnavailable, devicePage{Title: "Try again", Message: "Sign-in is unavailable right now."})
		return
	} else if reason != "" {
		_ = a.Store.DecideDevice(r.Context(), code, uid, false, groups, reason)
		_ = a.Store.Audit(r.Context(), uid, "auth.device_refused", code, store.ID())
		a.page(w, http.StatusOK, devicePage{Title: "Not allowed", Message: reason + " Ask an administrator to give you a role with a tool set."})
		return
	}
	if e := a.Store.DecideDevice(r.Context(), code, uid, true, groups, ""); e != nil {
		a.page(w, http.StatusNotFound, devicePage{Title: "This code does not work", Message: "It has expired or was already used."})
		return
	}
	if a.Store.Audit(r.Context(), uid, "auth.device_approved", code, store.ID()) != nil {
		a.page(w, http.StatusServiceUnavailable, devicePage{Title: "Try again", Message: "Sign-in is unavailable right now."})
		return
	}
	a.page(w, http.StatusOK, devicePage{Title: "Signed in", Message: "You can go back to your app. You can close this page."})
}

// PrincipalOfUser is the person `userID` as queen acts for them with nobody signed in (a worker job's run): their
// row, and the groups their identity provider gave at their last browser sign-in, as a device sign-in takes them.
// Someone moved out of a group since then keeps it here until they sign in again.
func (a *Auth) PrincipalOfUser(ctx context.Context, userID string) (Principal, error) {
	id, e := a.Store.UserIdentity(ctx, userID)
	if e != nil {
		return Principal{}, e
	}
	return Principal{ID: id.UserID, Email: id.Email, Role: id.Role, CanReadPayload: id.CanReadPayload, AuthMode: a.Config.Auth.Mode,
		Groups: a.groupsOf(ctx, userID), subject: id.Subject}, nil
}

// groupsOf is the groups the identity provider gave at the person's last browser sign-in.
func (a *Auth) groupsOf(ctx context.Context, userID string) []string {
	raw, _, e := a.Store.LastClaims(ctx, userID)
	if e != nil || len(raw) == 0 {
		return nil
	}
	var snap struct {
		Groups []string `json:"groups"`
	}
	_ = json.Unmarshal(raw, &snap)
	return snap.Groups
}

// Token is POST /auth/token: the tool polls for its tokens, or trades a refresh token for new ones.
func (a *Auth) Token(w http.ResponseWriter, r *http.Request) {
	if a.Config.Auth.Mode != "oidc" {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() != nil || !a.deviceClient(r, r.PostForm.Get("client_id")) {
		oauthError(w, http.StatusBadRequest, "invalid_client", "unknown client_id")
		return
	}
	client := r.PostForm.Get("client_id")
	var t store.LoginTokens
	var e error
	switch r.PostForm.Get("grant_type") {
	case "urn:ietf:params:oauth:grant-type:device_code":
		t, e = a.Store.ExchangeDevice(r.Context(), r.PostForm.Get("device_code"), client)
	case "refresh_token":
		t, e = a.Store.RefreshLogin(r.Context(), r.PostForm.Get("refresh_token"), client)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use the device code or refresh token grant")
		return
	}
	switch {
	case e == nil:
	case errors.Is(e, store.ErrAuthorizationPending), errors.Is(e, store.ErrSlowDown), errors.Is(e, store.ErrAccessDenied), errors.Is(e, store.ErrExpiredToken), errors.Is(e, store.ErrInvalidGrant):
		oauthError(w, http.StatusBadRequest, e.Error(), tokenErrorDescription(e))
		return
	default:
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "sign-in is unavailable")
		return
	}
	out := map[string]any{
		"access_token": t.Access, "token_type": "Bearer", "expires_in": int(store.AccessTokenTTL.Seconds()),
		"refresh_token": t.Refresh, "refresh_expires_in": int(store.RefreshTokenTTL.Seconds()), "scope": "openid profile email",
	}
	// At sign-in the tool also learns who the person is: the claims the identity provider sent (name, e-mail,
	// groups ...), so it can greet them. Tokens are opaque and carry no claims of their own.
	if r.PostForm.Get("grant_type") != "refresh_token" {
		if claims := a.claimsOf(r, t.UserID); claims != nil {
			out["claims"] = claims
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

// tokenErrorDescription says why the token endpoint issued no tokens, in words the tool can show the person: they
// see it as the reason their sign-in did not work or ended.
func tokenErrorDescription(e error) string {
	var denied store.DeniedError
	switch {
	case errors.As(e, &denied) && denied.Reason != "":
		return denied.Reason
	case errors.Is(e, store.ErrAccessDenied):
		return "The sign-in was denied or refused."
	case errors.Is(e, store.ErrInvalidGrant):
		return fmt.Sprintf("This sign-in is no longer valid: it was signed out, replaced by a newer one, or reached its %d-day limit.", int(store.LoginMaxAge.Hours()/24))
	case errors.Is(e, store.ErrExpiredToken):
		return "The sign-in code expired before it was approved. Start the sign-in again."
	case errors.Is(e, store.ErrSlowDown):
		return "Asking too often; wait longer between requests."
	case errors.Is(e, store.ErrAuthorizationPending):
		return "Waiting for the person to approve the sign-in in their browser."
	}
	return ""
}

// Revoke is POST /auth/revoke: a tool signs itself out. It answers 200 whether or not the token was known.
func (a *Auth) Revoke(w http.ResponseWriter, r *http.Request) {
	if a.Config.Auth.Mode != "oidc" {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() == nil {
		if tok := r.PostForm.Get("token"); tok != "" {
			_ = a.Store.RevokeLogin(r.Context(), tok)
		}
	}
	w.WriteHeader(http.StatusOK)
}

// claimsOf flattens the person's last sign-in snapshot to claim name and value.
func (a *Auth) claimsOf(r *http.Request, userID string) map[string]json.RawMessage {
	raw, _, e := a.Store.LastClaims(r.Context(), userID)
	if e != nil || len(raw) == 0 {
		return nil
	}
	var snap ClaimsSnapshot
	if json.Unmarshal(raw, &snap) != nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(snap.Claims))
	for name, c := range snap.Claims {
		out[name] = c.Value
	}
	return out
}
