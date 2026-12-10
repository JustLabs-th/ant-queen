package identity

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
)

// bearerToken returns the token of an "Authorization: Bearer" header.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:]), true
	}
	return "", false
}

// groupsFrom reads a string-array claim, for example Keycloak group paths such as
// "/org-admins". name may be a dotted path into nested objects, such as
// "realm_access.roles". An exact top-level claim name wins over the dotted reading.
func groupsFrom(claims map[string]json.RawMessage, name string) []string {
	raw, ok := claims[name]
	if !ok {
		raw = nested(claims, strings.Split(name, "."))
	}
	var values []string
	if raw == nil || json.Unmarshal(raw, &values) != nil {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, g := range values {
		out = append(out, strings.TrimPrefix(g, "/"))
	}
	return out
}

// claimTrue reports whether a claim says "true": the JSON value true, or the text "true" that some
// identity providers send. Absent, false, or anything else is not verified.
func claimTrue(raw json.RawMessage) bool {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var s string
	return json.Unmarshal(raw, &s) == nil && strings.EqualFold(strings.TrimSpace(s), "true")
}

func nested(claims map[string]json.RawMessage, path []string) json.RawMessage {
	raw, ok := claims[path[0]]
	if !ok {
		return nil
	}
	if len(path) == 1 {
		return raw
	}
	var inner map[string]json.RawMessage
	if json.Unmarshal(raw, &inner) != nil {
		return nil
	}
	return nested(inner, path[1:])
}

func anyIn(have, want []string) bool {
	for _, w := range want {
		if slices.Contains(have, strings.TrimPrefix(w, "/")) {
			return true
		}
	}
	return false
}

// RolesFor derives the gateway role from the subject and IdP groups using the operator
// config only. managed is true when group mapping is configured, so the IdP stays
// authoritative and roles are rewritten on each login instead of only on first sign-in.
func (a *Auth) RolesFor(subject string, groups []string) (role string, payload, managed bool) {
	return rolesFor(a.Config.Auth, subject, groups)
}

// effective is the auth config plus the service clients an Owner added in the Admin UI. UI values only add to
// the config, so config entries (owner_subjects in particular) keep working whatever is set in the UI. Who may
// enter the console and use tools is decided by roles (access.go), not by lists here. If the settings cannot be
// read, the config alone applies.
func (a *Auth) effective(ctx context.Context) config.Auth {
	c := a.Config.Auth
	if a.Store == nil || a.Store.DB == nil {
		return c
	}
	s, e := a.Store.Settings(ctx)
	if e != nil {
		slog.Warn("settings unavailable; using the config role mapping only", "error", e)
		return c
	}
	c.ServiceClients = union(c.ServiceClients, s.ServiceClients)
	return c
}

// union returns a new slice with the entries of a, then those of b not already present.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, v := range b {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func rolesFor(c config.Auth, subject string, groups []string) (role string, payload, managed bool) {
	split := len(c.OwnerSubjects) > 0 || len(c.OwnerGroups) > 0
	isAdmin := slices.Contains(c.AdminSubjects, subject) || anyIn(groups, c.AdminGroups)
	switch {
	case slices.Contains(c.OwnerSubjects, subject) || anyIn(groups, c.OwnerGroups) || (isAdmin && !split):
		role = RoleOwner
	case isAdmin:
		role = RoleAdmin
	default:
		role = RoleViewer
	}
	payload = role != RoleViewer || slices.Contains(c.PayloadSubjects, subject) || anyIn(groups, c.PayloadGroups)
	managed = len(c.OwnerGroups) > 0 || len(c.AdminGroups) > 0 || len(c.PayloadGroups) > 0
	return role, payload, managed
}

// BearerPrincipal authenticates an OAuth access token issued by the IdP.
// Tokens from an allow-listed service client (client credentials) act as Admin;
// other tokens (e.g. a CLI user via device code) get roles from their groups.
func (a *Auth) BearerPrincipal(ctx context.Context, raw string) (Principal, error) {
	if strings.HasPrefix(raw, store.AccessTokenPrefix) && a.Store != nil && a.Store.DB != nil {
		// A token queen issued itself (the device-code sign-in): look it up, no identity provider involved.
		t, e := a.Store.LoginFor(ctx, raw)
		if e != nil {
			return Principal{}, errors.New("invalid or expired token")
		}
		return Principal{ID: t.UserID, Email: t.Email, Role: t.Role, CanReadPayload: t.CanReadPayload, AuthMode: a.Config.Auth.Mode, Groups: t.Groups, subject: t.Subject}, nil
	}
	cfg, prov, _ := a.conn(ctx)
	if prov == nil {
		return Principal{}, errors.New("bearer tokens need auth.mode oidc")
	}
	tok, e := prov.Verifier(&oidc.Config{SkipClientIDCheck: true}).Verify(ctx, raw)
	if e != nil {
		return Principal{}, e
	}
	aud := cfg.ServiceAudience
	if aud == "" || !slices.Contains(tok.Audience, aud) {
		return Principal{}, errors.New("token audience not accepted")
	}
	var all map[string]json.RawMessage
	if e = tok.Claims(&all); e != nil {
		return Principal{}, e
	}
	var azp, email string
	_ = json.Unmarshal(all["azp"], &azp)
	_ = json.Unmarshal(all["email"], &email)
	groups := groupsFrom(all, cfg.GroupsClaim)
	p := Principal{Email: email, AuthMode: cfg.Mode, External: true, Groups: groups, expires: tok.Expiry}
	c := a.effective(ctx)
	if azp != "" && slices.Contains(c.ServiceClients, azp) {
		p.ID, p.Role, p.Client = "svc:"+azp, RoleAdmin, azp
		return p, nil
	}
	role, payload, managed := rolesFor(c, tok.Subject, groups)
	p.ID, p.Role, p.CanReadPayload = "sub:"+tok.Subject, role, payload
	p.subject = tok.Subject
	if a.Store != nil && a.Store.DB != nil {
		var err error
		if role, payload, managed, err = a.consoleFor(ctx, c, tok.Issuer, tok.Subject, groups); err != nil {
			return Principal{}, err
		}
		u, err := a.Store.UpsertSSOUser(ctx, tok.Issuer, tok.Subject, email, role, payload, managed, claimTrue(all["email_verified"]))
		if err != nil {
			return Principal{}, err
		}
		p.ID, p.Role, p.CanReadPayload = u.ID, u.Role, u.CanReadPayload
		p.External = false
	}
	return p, nil
}

// LooksLikeJWT tells an IdP access token from a gateway API key ("gw_...").
func LooksLikeJWT(raw string) bool {
	return strings.Count(raw, ".") == 2 && strings.HasPrefix(raw, "ey")
}

// KeyForToken authenticates an IdP access token presented on /v1 and returns the accounting
// key of that identity, limited by the merged policy of its groups (and "client:<azp>" for
// service clients). Identities matching no policy are refused.
func (a *Auth) KeyForToken(ctx context.Context, raw string) (store.Key, error) {
	// queen's own tokens are looked up every time, so signing someone out applies at once.
	cacheable := !strings.HasPrefix(raw, store.AccessTokenPrefix)
	if cacheable {
		if id, ok := a.keys.get(raw, time.Now()); ok {
			// Read the key itself each time, so revoking it applies at once. A key gone since is resolved again.
			if k, e := a.Store.KeyByID(ctx, id); !errors.Is(e, store.ErrNotFound) {
				return k, e
			}
		}
	}
	k, tokenExpires, e := a.resolveKey(ctx, raw)
	if e == nil && cacheable {
		a.keys.put(raw, k.ID, tokenExpires, time.Now())
	}
	return k, e
}

// resolveKey works out the accounting key of a bearer token (who it is, their roles and the policy those
// give) and when the token ends.
func (a *Auth) resolveKey(ctx context.Context, raw string) (store.Key, time.Time, error) {
	p, e := a.BearerPrincipal(ctx, raw)
	if e != nil {
		return store.Key{}, time.Time{}, e
	}
	k, e := a.KeyForPrincipal(ctx, p)
	return k, p.expires, e
}

// KeyForPrincipal is the accounting key of someone already authenticated: who they are, their roles and the policy
// those give. A worker session's model calls use the key of the person who opened it.
func (a *Auth) KeyForPrincipal(ctx context.Context, p Principal) (store.Key, error) {
	// The models a person may call come from their roles; a service client has its own "client:<azp>" policy.
	userID := ""
	if !p.External && p.Client == "" {
		userID = p.ID
	}
	acc, e := a.Store.ResolveAccess(ctx, userID, p.Groups)
	if e != nil {
		return store.Key{}, e
	}
	names := slices.Clone(acc.Policies)
	if p.Client != "" {
		names = append(names, "client:"+p.Client)
	}
	pol, e := a.Store.ResolvePolicy(ctx, names)
	if e != nil {
		return store.Key{}, e
	}
	// Preserve accounting IDs used before bearer users were persisted in People.
	accountingID := p.ID
	var owner *string
	if p.Client == "" {
		accountingID = "sub:" + p.subject
		if !p.External {
			owner = &p.ID
		}
	}
	label := accountingID
	if p.Email != "" {
		label = p.Email
	}
	return a.Store.IdentityKey(ctx, "sso_"+store.Hash(a.Effective(ctx).Issuer + "|" + accountingID)[:24], "sso: "+label, owner, pol)
}

const backchannelEvent = "http://schemas.openid.net/event/backchannel-logout"

// BackchannelLogout implements OIDC Back-Channel Logout: the IdP posts a signed
// logout_token and every local session of that user ends immediately.
func (a *Auth) BackchannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.Config.Auth.Mode != "oidc" || r.ParseForm() != nil {
		http.NotFound(w, r)
		return
	}
	cfg, prov, _ := a.conn(r.Context())
	tok, e := prov.Verifier(&oidc.Config{ClientID: cfg.ClientID, SkipExpiryCheck: true}).Verify(r.Context(), r.PostForm.Get("logout_token"))
	if e != nil {
		http.Error(w, "invalid logout token", 400)
		return
	}
	var c struct {
		Events map[string]json.RawMessage `json:"events"`
		Nonce  *string                    `json:"nonce"`
		IAT    int64                      `json:"iat"`
		JTI    string                     `json:"jti"`
	}
	if tok.Claims(&c) != nil || c.Nonce != nil || tok.Subject == "" || c.JTI == "" {
		http.Error(w, "invalid logout token", 400)
		return
	}
	if _, ok := c.Events[backchannelEvent]; !ok || time.Since(time.Unix(c.IAT, 0)).Abs() > 5*time.Minute {
		http.Error(w, "invalid logout token", 400)
		return
	}
	replayed, e := a.Store.LogoutSubject(r.Context(), tok.Issuer, tok.Subject, store.Hash(tok.Issuer+"|"+c.JTI))
	if e != nil {
		http.Error(w, "logout unavailable", 503)
		return
	}
	if replayed {
		http.Error(w, "logout token already used", 400)
		return
	}
	_ = a.Store.Audit(r.Context(), "idp", "auth.backchannel_logout", store.Hash(tok.Subject)[:12], store.ID())
	w.WriteHeader(http.StatusOK)
}
