package identity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
)

type Principal struct {
	ID             string `json:"id"`
	Email          string `json:"email"`
	Role           string `json:"role"`
	CanReadPayload bool   `json:"can_read_payload"`
	AuthMode       string `json:"auth_mode"`
	// External marks a principal with no row in users (such as a service token).
	External bool      `json:"-"`
	Groups   []string  `json:"-"`
	Client   string    `json:"-"` // OAuth client ("azp") of a service token
	subject  string    // stable IdP identity for accounting, independent of users.id
	expires  time.Time // when an identity provider's token ends; zero for other credentials
}
type contextKey struct{}

func From(ctx context.Context) Principal { p, _ := ctx.Value(contextKey{}).(Principal); return p }

type Auth struct {
	Config   config.Config
	Store    *store.Store
	Provider *oidc.Provider
	OAuth    oauth2.Config

	// live is the connection built from the settings saved in the Admin UI (see conn).
	live atomic.Pointer[liveConn]
	mu   sync.Mutex
	// keys caches what identity provider tokens resolved to on /v1 (see KeyForToken).
	keys keyCache
}

func New(ctx context.Context, c config.Config, s *store.Store) (*Auth, error) {
	a := &Auth{Config: c, Store: s}
	if c.Auth.Mode == "disabled" {
		return a, nil
	}
	p, e := oidc.NewProvider(ctx, c.Auth.Issuer)
	if e != nil {
		return nil, e
	}
	a.Provider = p
	a.OAuth = oauth2.Config{ClientID: c.Auth.ClientID, ClientSecret: c.Auth.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: c.PublicURL + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, "email", "profile"}}
	return a, nil
}
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p := Principal{ID: "anonymous", Role: RoleOwner, CanReadPayload: true, AuthMode: a.Config.Auth.Mode}
		if raw, ok := bearerToken(r); ok && a.Config.Auth.Mode == "oidc" {
			// A tool's sign-in (ant-drones, ant-worker) is for models and the worker link. Kept in a desktop
			// keychain, it must not also open the console, where an Owner's could change providers and roles.
			if strings.HasPrefix(raw, store.AccessTokenPrefix) {
				http.Error(w, "an app's sign-in cannot open the admin console; sign in with a browser", http.StatusForbidden)
				return
			}
			bp, e := a.BearerPrincipal(r.Context(), raw)
			if e != nil {
				http.Error(w, "invalid bearer token", 401)
				return
			}
			p = bp
		} else if a.Config.Auth.Mode == "oidc" {
			c, e := r.Cookie("gateway_session")
			if e != nil {
				http.Error(w, "authentication required", 401)
				return
			}
			e = a.Store.DB.QueryRow(r.Context(), `SELECT u.id,u.email,u.role,u.can_read_payload FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=$1 AND s.expires_at>now()`, store.Hash(c.Value)).Scan(&p.ID, &p.Email, &p.Role, &p.CanReadPayload)
			if e != nil {
				http.Error(w, "invalid or expired session", 401)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, p)))
	})
}

// Roles, from most to least access. Owner is Admin plus providers (upstream
// credentials) and people's roles.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleViewer = "viewer"
	// RoleNone is a person who is known to queen and has no access to the console, for example someone who
	// only uses tools.
	RoleNone = "none"
)

// Console lets a person with any console access through. A person with none may only ask who they are
// (/admin/api/me), so the console can say so instead of failing.
func Console(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if From(r.Context()).Role == RoleNone && !strings.HasSuffix(r.URL.Path, "/admin/api/me") {
			http.Error(w, "your roles give you no access to the console", 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Admin lets Admins and Owners through.
func Admin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if role := From(r.Context()).Role; role != RoleAdmin && role != RoleOwner {
			http.Error(w, "admin permission required", 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Owner lets only Owners through.
func Owner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if From(r.Context()).Role != RoleOwner {
			http.Error(w, "owner permission required", 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (a *Auth) CSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, bearer := bearerToken(r); !bearer && r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
			origin := r.Header.Get("Origin")
			if (origin != "" && origin != a.Config.PublicURL) || r.Header.Get("X-Gateway-Admin") != "1" {
				http.Error(w, "same-origin admin request required", 403)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func (a *Auth) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: len(a.Config.PublicURL) >= 8 && a.Config.PublicURL[:8] == "https://", SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

type loginState struct {
	State, Nonce, Verifier string
	Expires                int64
	// Next is the page to return to after sign-in (a path on this site); empty means the Admin UI.
	Next string
}

func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	if a.Config.Auth.Mode == "disabled" {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	_, _, oc := a.conn(r.Context())
	v := loginState{store.ID(), store.ID(), oauth2.GenerateVerifier(), time.Now().Add(10 * time.Minute).Unix(), safeNext(r.URL.Query().Get("next"))}
	b, _ := json.Marshal(v)
	sealed, e := a.Store.Cipher.Seal(b, "oidc-login")
	if e != nil {
		http.Error(w, "login unavailable", 503)
		return
	}
	http.SetCookie(w, a.cookie("gateway_oidc", base64.RawURLEncoding.EncodeToString(sealed), 600))
	http.Redirect(w, r, oc.AuthCodeURL(v.State, oidc.Nonce(v.Nonce), oauth2.S256ChallengeOption(v.Verifier)), http.StatusFound)
}
func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	if a.Config.Auth.Mode != "oidc" {
		http.NotFound(w, r)
		return
	}
	cfg, prov, oc := a.conn(r.Context())
	cookie, e := r.Cookie("gateway_oidc")
	if e != nil {
		http.Error(w, "missing login state", 400)
		return
	}
	http.SetCookie(w, a.cookie("gateway_oidc", "", -1))
	b, e := base64.RawURLEncoding.DecodeString(cookie.Value)
	if e != nil {
		http.Error(w, "invalid login state", 400)
		return
	}
	b, e = a.Store.Cipher.Open(b, "oidc-login")
	if e != nil {
		http.Error(w, "invalid login state", 400)
		return
	}
	var v loginState
	if json.Unmarshal(b, &v) != nil || v.Expires < time.Now().Unix() || v.State == "" || v.State != r.URL.Query().Get("state") {
		http.Error(w, "invalid login state", 400)
		return
	}
	tok, e := oc.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(v.Verifier))
	if e != nil {
		http.Error(w, "SSO exchange failed", 401)
		return
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		http.Error(w, "ID token missing", 401)
		return
	}
	id, e := prov.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(r.Context(), raw)
	if e != nil || id.Nonce != v.Nonce {
		http.Error(w, "invalid ID token", 401)
		return
	}
	var claims struct {
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"`
	}
	var all map[string]json.RawMessage
	if id.Claims(&claims) != nil || id.Claims(&all) != nil {
		http.Error(w, "invalid claims", 401)
		return
	}
	groups := groupsFrom(all, cfg.GroupsClaim)
	// Keycloak puts realm_access / resource_access roles in the access token, not the ID token.
	// The access token comes straight from the token endpoint; verify it anyway before trusting it.
	var atClaims map[string]json.RawMessage
	if at, e := prov.Verifier(&oidc.Config{SkipClientIDCheck: true}).Verify(r.Context(), tok.AccessToken); e == nil {
		if at.Subject == id.Subject && at.Claims(&atClaims) == nil {
			for _, g := range groupsFrom(atClaims, cfg.GroupsClaim) {
				if !slices.Contains(groups, g) {
					groups = append(groups, g)
				}
			}
		}
	}
	role, payload, managed, e := a.consoleFor(r.Context(), a.effective(r.Context()), id.Issuer, id.Subject, groups)
	if e != nil {
		http.Error(w, "session unavailable", 503)
		return
	}
	u, e := a.Store.UpsertSSOUser(r.Context(), id.Issuer, id.Subject, claims.Email, role, payload, managed, claimTrue(claims.EmailVerified))
	if e != nil {
		http.Error(w, "session unavailable", 503)
		return
	}
	uid := u.ID
	// Best effort: a snapshot that cannot be saved must not stop anyone signing in.
	if e := a.Store.SaveClaims(r.Context(), uid, snapshot(all, atClaims, groups, cfg.GroupsClaim)); e != nil {
		slog.Warn("could not save the sign-in claims", "error", e)
	}
	session := store.ID() + store.ID()
	_, e = a.Store.DB.Exec(r.Context(), `INSERT INTO sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '8 hours')`, store.Hash(session), uid)
	if e != nil {
		http.Error(w, "session unavailable", 503)
		return
	}
	if a.Store.Audit(r.Context(), uid, "auth.login", uid, store.ID()) != nil {
		_, _ = a.Store.DB.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash=$1`, store.Hash(session))
		http.Error(w, "audit unavailable", 503)
		return
	}
	http.SetCookie(w, a.cookie("gateway_session", session, 8*3600))
	next := v.Next
	if next == "" && role == RoleNone {
		// Signed in, but nothing here is for this person: say so, rather than send them to a console that refuses.
		a.page(w, http.StatusOK, devicePage{Title: "Signed in", Message: "You are signed in, but your roles give you no access to the admin console. If you came to sign in an app such as ant-drones, go back to that app and start the sign-in there."})
		return
	}
	if next == "" {
		next = "/admin"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	c, e := r.Cookie("gateway_session")
	if e == nil {
		if _, e = a.Store.DB.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash=$1`, store.Hash(c.Value)); e != nil {
			http.Error(w, "logout unavailable", 503)
			return
		}
	}
	http.SetCookie(w, a.cookie("gateway_session", "", -1))
	w.WriteHeader(http.StatusNoContent)
}
