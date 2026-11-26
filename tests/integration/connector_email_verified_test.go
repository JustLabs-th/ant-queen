package integration

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ant-queen/internal/config"
)

// linkRig is a gateway with SSO, a personal connector and a provider to link accounts at.
type linkRig struct {
	m *oidcMock
	f *fixture
	p *fakeOAuth
}

func newLinkRig(t *testing.T, adjust func(*config.Auth)) *linkRig {
	t.Helper()
	m := newOIDCMock(t)
	f := newFixture(t, func(c *config.Config) {
		c.Auth = config.Auth{Mode: "oidc", Issuer: m.server.URL, ClientID: "gateway-test", ClientSecret: "secret", GroupsClaim: "groups", ServiceAudience: "gateway-test", OwnerGroups: []string{"org-owners"}, AdminGroups: []string{"org-admins"}, ServiceClients: []string{"ai-service"}}
		if adjust != nil {
			adjust(&c.Auth)
		}
		c.Connectors = config.Connectors{AllowInsecureLocalhost: true, Timeout: time.Second, MaxResponseBytes: 64 << 10}
	})
	p := newFakeOAuth(t)
	var calls atomic.Int64
	git := httptest.NewServer(personalMCP(p, &calls))
	t.Cleanup(git.Close)
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "email_verified": true, "groups": []string{"org-owners"}})
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/connectors/git", owner, `{"url":"`+git.URL+`/mcp","auth":"per_user","oauth_issuer":"`+p.server.URL+`","oauth_client_id":"ant-queen-client","oauth_scopes":"read:repository","credential":"`+oauthClientSecret+`"}`, true); status != 200 {
		t.Fatalf("connector: %d %s", status, b)
	}
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":["git"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	return &linkRig{m: m, f: f, p: p}
}

// link signs in as subject with the given extra claims (email_verified, or none) and goes through the
// connect link and the provider's callback for the account of that name.
func (r *linkRig) link(t *testing.T, subject string, claims map[string]any) (int, string) {
	t.Helper()
	r.p.mu.Lock()
	r.p.accounts[subject] = subject + "@example.test"
	r.p.mu.Unlock()
	all := map[string]any{"sub": subject, "email": subject + "@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}}
	for k, v := range claims {
		all[k] = v
	}
	tok := r.m.sign(t, all)
	status, b, _ := r.f.call("GET", "/v1/connectors", tok, "", false)
	var listed struct {
		Connectors []map[string]any `json:"connectors"`
	}
	if status != 200 || json.Unmarshal(b, &listed) != nil || len(listed.Connectors) != 1 {
		t.Fatalf("connections for %s: %d %s", subject, status, b)
	}
	link, _ := url.Parse(listed.Connectors[0]["connect_url"].(string))
	resp := noRedirect(t, r.f.server.URL+link.RequestURI())
	if resp.StatusCode != 302 {
		t.Fatalf("connect for %s: %d", subject, resp.StatusCode)
	}
	to, _ := url.Parse(resp.Header.Get("Location"))
	q := to.Query()
	code := "code-" + subject
	r.p.mu.Lock()
	r.p.codes[code] = oauthGrant{subject, q.Get("code_challenge"), q.Get("redirect_uri")}
	r.p.mu.Unlock()
	status, b, _ = r.f.call("GET", "/connectors/oauth/callback?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), "", "", false)
	return status, string(b)
}

func (r *linkRig) refusal(t *testing.T, subject string) string {
	t.Helper()
	var target string
	e := r.f.rt.Store.DB.QueryRow(context.Background(), `SELECT target FROM audit_events WHERE action='connector.connect_refused' AND actor=(SELECT id FROM users WHERE subject=$1) ORDER BY id DESC LIMIT 1`, subject).Scan(&target)
	if e != nil {
		t.Fatalf("no refusal recorded for %s: %v", subject, e)
	}
	return target
}

func (r *linkRig) verified(t *testing.T, subject string) bool {
	t.Helper()
	var v bool
	if e := r.f.rt.Store.DB.QueryRow(context.Background(), `SELECT email_verified FROM users WHERE subject=$1`, subject).Scan(&v); e != nil {
		t.Fatal(e)
	}
	return v
}

// The e-mail address is what ties a provider account to a person, so an address nobody has verified
// cannot be used to link one.
func TestLinkingNeedsVerifiedEmailAddresses(t *testing.T) {
	r := newLinkRig(t, nil)

	// Verified at the identity provider: linking works, and the flag is kept with the address.
	if status, page := r.link(t, "vera", map[string]any{"email_verified": true}); status != 200 || !strings.Contains(page, "is connected") {
		t.Fatalf("verified: %d %s", status, page)
	}
	if !r.verified(t, "vera") {
		t.Error("email_verified was not recorded")
	}
	// Some providers send it as text.
	if status, page := r.link(t, "tess", map[string]any{"email_verified": "true"}); status != 200 || !strings.Contains(page, "is connected") {
		t.Fatalf("verified as text: %d %s", status, page)
	}

	// Not verified, said so, or not said at all: refused, and the refusal says why in the audit log.
	for name, claims := range map[string]map[string]any{
		"nina": {"email_verified": false},
		"nora": {},
		"nick": {"email_verified": "no"},
		"nell": {"email_verified": nil},
	} {
		status, page := r.link(t, name, claims)
		if status != 403 || !strings.Contains(page, "no verified e-mail address") {
			t.Errorf("%s: %d %s", name, status, page)
		}
		if got := r.refusal(t, name); !strings.Contains(got, "reason=gateway_email_unverified") {
			t.Errorf("%s: audit says %q", name, got)
		}
		if r.verified(t, name) {
			t.Errorf("%s is marked verified", name)
		}
	}
	var connected int
	_ = r.f.rt.Store.DB.QueryRow(context.Background(), `SELECT count(*) FROM connector_tokens`).Scan(&connected)
	if connected != 2 {
		t.Errorf("%d accounts are linked, want only the two verified people", connected)
	}

	// The provider's address must not be known to be unverified either. A provider that does not send
	// the claim is not held to it (vera and tess above linked through one).
	r.p.mu.Lock()
	r.p.emailVerified = "false"
	r.p.mu.Unlock()
	status, page := r.link(t, "pete", map[string]any{"email_verified": true})
	if status != 403 || !strings.Contains(page, "is not verified at git") {
		t.Errorf("provider says unverified: %d %s", status, page)
	}
	if got := r.refusal(t, "pete"); !strings.Contains(got, "reason=provider_email_unverified") {
		t.Errorf("audit says %q", got)
	}
	r.p.mu.Lock()
	r.p.emailVerified = "true"
	r.p.mu.Unlock()
	if status, page = r.link(t, "pia", map[string]any{"email_verified": true}); status != 200 {
		t.Errorf("provider says verified: %d %s", status, page)
	}

}

// A provider that never sends email_verified can be allowed, knowingly, by the operator.
func TestUnverifiedAddressesCanBeAllowedByConfig(t *testing.T) {
	r := newLinkRig(t, func(a *config.Auth) { a.AllowUnverifiedEmail = true })
	if status, page := r.link(t, "uma", nil); status != 200 || !strings.Contains(page, "is connected") {
		t.Fatalf("allowed by config: %d %s", status, page)
	}
	if r.verified(t, "uma") {
		t.Error("the flag must stay false: the config only chose to accept the address")
	}
	// The provider's own explicit "not verified" still counts.
	r.p.mu.Lock()
	r.p.emailVerified = "false"
	r.p.mu.Unlock()
	if status, page := r.link(t, "ugo", nil); status != 403 || !strings.Contains(page, "is not verified at git") {
		t.Errorf("provider says unverified: %d %s", status, page)
	}
}
