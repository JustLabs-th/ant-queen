package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"ant-queen/internal/config"
)

type idp struct {
	server *httptest.Server
	signer jose.Signer
	public jose.JSONWebKey
}

func newIDP(t *testing.T) *idp {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	signer, e := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if e != nil {
		t.Fatal(e)
	}
	p := &idp{signer: signer, public: jose.JSONWebKey{Key: &key.PublicKey, KeyID: "k1", Algorithm: "ES256", Use: "sig"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": p.server.URL, "jwks_uri": p.server.URL + "/jwks", "authorization_endpoint": p.server.URL + "/auth", "token_endpoint": p.server.URL + "/token", "id_token_signing_alg_values_supported": []string{"ES256"}})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{p.public}})
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *idp) token(t *testing.T, claims map[string]any) string {
	t.Helper()
	base := map[string]any{"iss": p.server.URL, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
	for k, v := range claims {
		base[k] = v
	}
	s, e := jwt.Signed(p.signer).Claims(base).Serialize()
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func newAuth(t *testing.T, p *idp, mutate func(*config.Auth)) *Auth {
	t.Helper()
	c := config.Config{Auth: config.Auth{Mode: "oidc", Issuer: p.server.URL, ClientID: "ant-queen", ServiceAudience: "ant-queen", GroupsClaim: "groups"}}
	if mutate != nil {
		mutate(&c.Auth)
	}
	prov, e := oidc.NewProvider(context.Background(), p.server.URL)
	if e != nil {
		t.Fatal(e)
	}
	return &Auth{Config: c, Provider: prov}
}

func TestRolesForGroups(t *testing.T) {
	a := &Auth{Config: config.Config{Auth: config.Auth{OwnerGroups: []string{"/org-owners"}, AdminGroups: []string{"org-admins"}, PayloadGroups: []string{"auditors"}, OwnerSubjects: []string{"boot"}, AdminSubjects: []string{"ops"}}}}
	cases := []struct {
		name            string
		sub             string
		groups          []string
		role            string
		payload, manage bool
	}{
		{"plain user is viewer", "u1", []string{"llm-users"}, "viewer", false, true},
		{"admin group", "u2", []string{"org-admins"}, "admin", true, true},
		{"owner group with slash in config", "u3", []string{"org-owners"}, "owner", true, true},
		{"owner wins over admin", "u5", []string{"org-admins", "org-owners"}, "owner", true, true},
		{"payload group only", "u4", []string{"auditors"}, "viewer", true, true},
		{"bootstrap subject is owner", "boot", nil, "owner", true, true},
		{"admin subject", "ops", nil, "admin", true, true},
	}
	for _, c := range cases {
		role, payload, managed := a.RolesFor(c.sub, c.groups)
		if role != c.role || payload != c.payload || managed != c.manage {
			t.Errorf("%s: got %s/%v/%v", c.name, role, payload, managed)
		}
	}
	// Before owner_groups/owner_subjects existed, admin config meant full access: keep that.
	legacy := &Auth{Config: config.Config{Auth: config.Auth{AdminGroups: []string{"org-owners", "org-admins"}, AdminSubjects: []string{"boot"}}}}
	for _, sub := range []string{"boot", "u1"} {
		if role, _, _ := legacy.RolesFor(sub, []string{"org-admins"}); role != "owner" {
			t.Errorf("legacy admin config %s: want owner, got %s", sub, role)
		}
	}
	unmanaged := &Auth{Config: config.Config{Auth: config.Auth{AdminSubjects: []string{"boot"}}}}
	if _, _, managed := unmanaged.RolesFor("x", []string{"org-admins"}); managed {
		t.Error("without group config the database stays authoritative")
	}
}

func TestGroupsFromStripsKeycloakPaths(t *testing.T) {
	got := groupsFrom(map[string]json.RawMessage{"groups": json.RawMessage(`["/org-admins","llm-users"]`)}, "groups")
	if len(got) != 2 || got[0] != "org-admins" || got[1] != "llm-users" {
		t.Fatalf("got %v", got)
	}
	if groupsFrom(map[string]json.RawMessage{"groups": json.RawMessage(`"not-an-array"`)}, "groups") != nil {
		t.Error("a malformed claim must yield no groups")
	}
}

func TestGroupsFromNestedPath(t *testing.T) {
	claims := map[string]json.RawMessage{
		"realm_access":    json.RawMessage(`{"roles":["llm-admin","offline_access"]}`),
		"resource_access": json.RawMessage(`{"ant-queen":{"roles":["viewer-plus"]}}`),
		"a.b":             json.RawMessage(`["literal"]`),
	}
	if got := groupsFrom(claims, "realm_access.roles"); strings.Join(got, ",") != "llm-admin,offline_access" {
		t.Fatalf("realm roles: %v", got)
	}
	if got := groupsFrom(claims, "resource_access.ant-queen.roles"); strings.Join(got, ",") != "viewer-plus" {
		t.Fatalf("client roles: %v", got)
	}
	if got := groupsFrom(claims, "a.b"); strings.Join(got, ",") != "literal" {
		t.Fatalf("exact top-level name must win: %v", got)
	}
	for _, name := range []string{"realm_access.missing", "missing.roles", "realm_access.roles.x", "realm_access"} {
		if groupsFrom(claims, name) != nil {
			t.Fatalf("%s should yield nothing", name)
		}
	}
}

func TestBearerPrincipal(t *testing.T) {
	p := newIDP(t)
	a := newAuth(t, p, func(c *config.Auth) {
		c.ServiceClients = []string{"ant-queen-svc"}
		c.AdminGroups = []string{"org-admins"}
	})
	ctx := context.Background()

	svc, e := a.BearerPrincipal(ctx, p.token(t, map[string]any{"sub": "sa-1", "aud": "ant-queen", "azp": "ant-queen-svc"}))
	if e != nil || svc.Role != "admin" || svc.ID != "svc:ant-queen-svc" || !svc.External {
		t.Fatalf("service client: %+v %v", svc, e)
	}
	if svc.CanReadPayload {
		t.Error("service tokens must not read payloads")
	}
	adm, e := a.BearerPrincipal(ctx, p.token(t, map[string]any{"sub": "u1", "aud": []string{"ant-queen", "account"}, "azp": "ant-code", "groups": []string{"/org-admins"}}))
	if e != nil || adm.Role != "owner" || adm.ID != "sub:u1" {
		t.Fatalf("admin via group: %+v %v", adm, e)
	}
	usr, e := a.BearerPrincipal(ctx, p.token(t, map[string]any{"sub": "u2", "aud": "ant-queen", "azp": "ant-code", "groups": []string{"/llm-users"}}))
	if e != nil || usr.Role != "viewer" {
		t.Fatalf("plain user must be viewer: %+v %v", usr, e)
	}

	bad := map[string]string{
		"wrong audience":      p.token(t, map[string]any{"sub": "x", "aud": "other", "azp": "ant-queen-svc"}),
		"expired":             p.token(t, map[string]any{"sub": "x", "aud": "ant-queen", "azp": "ant-queen-svc", "exp": time.Now().Add(-time.Hour).Unix()}),
		"foreign issuer":      p.token(t, map[string]any{"sub": "x", "aud": "ant-queen", "iss": "https://evil.test"}),
		"garbage":             "not.a.jwt",
		"unlisted azp+nogrps": "",
	}
	delete(bad, "unlisted azp+nogrps")
	for name, tok := range bad {
		if _, e := a.BearerPrincipal(ctx, tok); e == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
	// Unsigned token (alg none) must never verify.
	if _, e := a.BearerPrincipal(ctx, "eyJhbGciOiJub25lIn0.eyJzdWIiOiJ4In0."); e == nil {
		t.Error("alg none must be rejected")
	}
}

func TestMiddlewareBearerSkipsCSRFAndRejectsBadToken(t *testing.T) {
	p := newIDP(t)
	a := newAuth(t, p, func(c *config.Auth) {
		c.ServiceClients = []string{"ant-queen-svc"}
	})
	a.Config.PublicURL = "https://queen.test"
	h := a.Middleware(a.CSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(From(r.Context()).ID))
	})))

	good := p.token(t, map[string]any{"sub": "sa", "aud": "ant-queen", "azp": "ant-queen-svc"})
	req := httptest.NewRequest("POST", "/admin/api/keys", nil)
	req.Header.Set("Authorization", "Bearer "+good)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "svc:ant-queen-svc" {
		t.Fatalf("service POST without CSRF header: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("POST", "/admin/api/keys", nil)
	req.Header.Set("Authorization", "Bearer garbage")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("bad bearer must be 401, got %d", rec.Code)
	}
}

func logoutToken(t *testing.T, p *idp, claims map[string]any) string {
	base := map[string]any{"aud": "ant-queen", "sub": "u1", "jti": "j1", "events": map[string]any{backchannelEvent: map[string]any{}}}
	for k, v := range claims {
		base[k] = v
	}
	return p.token(t, base)
}

func TestBackchannelLogoutRejectsInvalidTokens(t *testing.T) {
	p := newIDP(t)
	a := newAuth(t, p, nil) // Store is nil: every case below must fail before touching the database
	post := func(tok string) int {
		req := httptest.NewRequest("POST", "/auth/backchannel-logout", strings.NewReader(url.Values{"logout_token": {tok}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		a.BackchannelLogout(rec, req)
		return rec.Code
	}
	cases := map[string]string{
		"missing token":   "",
		"no events claim": logoutToken(t, p, map[string]any{"events": map[string]any{}}),
		"has nonce":       logoutToken(t, p, map[string]any{"nonce": "n"}),
		"no subject":      logoutToken(t, p, map[string]any{"sub": ""}),
		"no jti":          logoutToken(t, p, map[string]any{"jti": ""}),
		"wrong audience":  logoutToken(t, p, map[string]any{"aud": "other"}),
		"stale iat":       logoutToken(t, p, map[string]any{"iat": time.Now().Add(-time.Hour).Unix()}),
		"foreign issuer":  logoutToken(t, p, map[string]any{"iss": "https://evil.test"}),
	}
	for name, tok := range cases {
		if code := post(tok); code != 400 {
			t.Errorf("%s: want 400, got %d", name, code)
		}
	}
}
