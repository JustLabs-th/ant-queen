package integration

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The PKCE verifier proves who started a personal-connector sign-in when the authorization code is
// redeemed, so it must not sit readable in the database while the code is in flight.
func TestPKCEVerifierIsSealedAtRest(t *testing.T) {
	m := newOIDCMock(t)
	f := mcpFixture(t, m)
	ctx := context.Background()
	p := newFakeOAuth(t)
	p.accounts["alice"] = "alice@example.test"
	var calls atomic.Int64
	git := httptest.NewServer(personalMCP(p, &calls))
	t.Cleanup(git.Close)

	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	alice := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "email_verified": true, "azp": "ant-code", "groups": []string{"/llm-users"}})
	if status, b, _ := f.call("PUT", "/admin/api/connectors/git", owner, `{"url":"`+git.URL+`/mcp","auth":"per_user","oauth_issuer":"`+p.server.URL+`","oauth_client_id":"ant-queen-client","oauth_scopes":"read:repository","credential":"`+oauthClientSecret+`"}`, true); status != 200 {
		t.Fatalf("connector: %d %s", status, b)
	}
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":["git"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}

	// Alice starts to connect; the gateway sends her to the provider and keeps the verifier for later.
	status, b, _ := f.call("GET", "/v1/connectors", alice, "", false)
	var listed struct {
		Connectors []map[string]any `json:"connectors"`
	}
	if status != 200 || json.Unmarshal(b, &listed) != nil || len(listed.Connectors) != 1 {
		t.Fatalf("connections: %d %s", status, b)
	}
	link, _ := url.Parse(listed.Connectors[0]["connect_url"].(string))
	resp := noRedirect(t, f.server.URL+link.RequestURI())
	if resp.StatusCode != 302 {
		t.Fatalf("connect: %d", resp.StatusCode)
	}
	to, _ := url.Parse(resp.Header.Get("Location"))
	state, challenge, redirect := to.Query().Get("state"), to.Query().Get("code_challenge"), to.Query().Get("redirect_uri")

	var stored string
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT verifier FROM connector_oauth_states`).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	// code_challenge = base64url(sha256(verifier)): if the row held the verifier, hashing it would match.
	sum := sha256.Sum256([]byte(stored))
	if base64.RawURLEncoding.EncodeToString(sum[:]) == challenge {
		t.Fatal("the PKCE verifier is stored in the clear")
	}
	if len(stored) < 80 { // a 43-character verifier plus nonce and tag, encoded
		t.Fatalf("the stored verifier does not look sealed: %q", stored)
	}

	var aliceID string
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT id FROM users WHERE subject='alice'`).Scan(&aliceID); e != nil {
		t.Fatal(e)
	}
	callback := func(state, code string) (int, string) {
		status, b, _ := f.call("GET", "/connectors/oauth/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), "", "", false)
		return status, string(b)
	}

	// A sealed verifier copied under another state does not open: it is bound to its own row.
	if e := f.rt.Store.CreateConnectorOAuthState(ctx, "other-state", "git", aliceID, stored, 10*time.Minute); e != nil {
		t.Fatal(e)
	}
	if status, page := callback("other-state", "any"); status != 400 || !strings.Contains(page, "has expired") {
		t.Fatalf("moved verifier: %d %s", status, page)
	}
	// So does one an older version left in the clear.
	if e := f.rt.Store.CreateConnectorOAuthState(ctx, "legacy-state", "git", aliceID, "Zm9vYmFyLXBsYWluLXZlcmlmaWVyLXZhbHVlLXN0b3JlZC1pbi10aGUtY2xlYXI", 10*time.Minute); e != nil {
		t.Fatal(e)
	}
	if status, page := callback("legacy-state", "any"); status != 400 || !strings.Contains(page, "has expired") {
		t.Fatalf("plaintext verifier: %d %s", status, page)
	}

	// The real sign-in still completes: the verifier the provider checks is the one that was sealed.
	code := "code-alice-pkce"
	p.mu.Lock()
	p.codes[code] = oauthGrant{"alice", challenge, redirect}
	p.mu.Unlock()
	if status, page := callback(state, code); status != 200 || !strings.Contains(page, "is connected") {
		t.Fatalf("callback: %d %s", status, page)
	}
	var left int
	_ = f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM connector_oauth_states`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d sign-in states left after use", left)
	}
}
