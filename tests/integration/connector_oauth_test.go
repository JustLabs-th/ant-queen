package integration

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const oauthClientSecret = "client-secret-must-not-leak"

// fakeOAuth is a per_user connector's OAuth provider (like Gitea): it issues codes for a chosen
// account, checks PKCE and the client, rotates refresh tokens, and can revoke them.
type fakeOAuth struct {
	server    *httptest.Server
	mu        sync.Mutex
	codes     map[string]oauthGrant // code -> grant
	access    map[string]string     // access token -> account
	refresh   map[string]string     // refresh token -> account
	accounts  map[string]string     // account -> e-mail
	expiresIn int64                 // for the next issued access token
	// emailVerified is what userinfo says about the address: "" (nothing), "true" or "false".
	emailVerified string
	refreshes     atomic.Int64
	n             int
}

type oauthGrant struct{ account, challenge, redirect string }

func newFakeOAuth(t *testing.T) *fakeOAuth {
	p := &fakeOAuth{codes: map[string]oauthGrant{}, access: map[string]string{}, refresh: map[string]string{}, accounts: map[string]string{}, expiresIn: 3600}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize", "token_endpoint": p.server.URL + "/token", "userinfo_endpoint": p.server.URL + "/userinfo"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fail := func(code string) {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
		}
		if r.PostForm.Get("client_id") != "ant-queen-client" || r.PostForm.Get("client_secret") != oauthClientSecret {
			fail("invalid_client")
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		var account string
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			g, ok := p.codes[r.PostForm.Get("code")]
			delete(p.codes, r.PostForm.Get("code"))
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
				fail("invalid_grant")
				return
			}
			account = g.account
		case "refresh_token":
			a, ok := p.refresh[r.PostForm.Get("refresh_token")]
			if !ok {
				fail("invalid_grant")
				return
			}
			delete(p.refresh, r.PostForm.Get("refresh_token")) // rotation: the old one stops working
			p.refreshes.Add(1)
			account = a
		default:
			fail("unsupported_grant_type")
			return
		}
		p.n++
		at, rt := fmt.Sprintf("at-%s-%d", account, p.n), fmt.Sprintf("rt-%s-%d", account, p.n)
		p.access[at], p.refresh[rt] = account, account
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": at, "refresh_token": rt, "token_type": "bearer", "expires_in": p.expiresIn})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		a, ok := p.valid(r)
		if !ok {
			w.WriteHeader(401)
			return
		}
		p.mu.Lock()
		email := p.accounts[a]
		p.mu.Unlock()
		info := map[string]any{"sub": "id-" + a, "preferred_username": a, "email": email}
		p.mu.Lock()
		verified := p.emailVerified
		p.mu.Unlock()
		if verified != "" {
			info["email_verified"] = verified == "true"
		}
		_ = json.NewEncoder(w).Encode(info)
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *fakeOAuth) valid(r *http.Request) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	return a, ok
}

// revoke ends an account's tokens at the provider, as when a person revokes the app.
func (p *fakeOAuth) revoke(account string, refreshToo bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range p.access {
		if v == account {
			delete(p.access, k)
		}
	}
	if refreshToo {
		for k, v := range p.refresh {
			if v == account {
				delete(p.refresh, k)
			}
		}
	}
}

// personalMCP answers as the account whose token it receives; nothing without one.
func personalMCP(p *fakeOAuth, calls *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			return
		}
		account, ok := p.valid(r)
		if !ok {
			http.Error(w, "unauthorized", 401)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "git"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "whoami", "inputSchema": map[string]any{"type": "object"}}, {"name": "search", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			calls.Add(1)
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "you are " + account}}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	})
}

func noRedirect(t *testing.T, target string) *http.Response {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := c.Get(target)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	return resp
}

func TestPerUserConnectorOAuth(t *testing.T) {
	m := newOIDCMock(t)
	f := mcpFixture(t, m)
	ctx := context.Background()
	p := newFakeOAuth(t)
	p.accounts["alice"], p.accounts["mallory"] = "alice@example.test", "mallory@example.test"
	var calls atomic.Int64
	git := httptest.NewServer(personalMCP(p, &calls))
	t.Cleanup(git.Close)

	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	alice := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "email_verified": true, "azp": "ant-code", "groups": []string{"/llm-users"}})
	bob := m.sign(t, map[string]any{"sub": "bob", "email": "bob@example.test", "email_verified": true, "azp": "ant-code", "groups": []string{"/llm-users"}})

	// Admin API: per_user needs a client ID and a valid issuer; the secret is never returned.
	put := func(body string) (int, string) {
		status, b, _ := f.call("PUT", "/admin/api/connectors/git", owner, body, true)
		return status, string(b)
	}
	if status, b := put(`{"url":"` + git.URL + `/mcp","auth":"per_user","oauth_issuer":"` + p.server.URL + `"}`); status != 400 {
		t.Fatalf("no client id: %d %s", status, b)
	}
	if status, b := put(`{"url":"` + git.URL + `/mcp","auth":"per_user","oauth_issuer":"https://169.254.169.254","oauth_client_id":"x"}`); status != 400 {
		t.Fatalf("metadata issuer: %d %s", status, b)
	}
	if status, b := put(`{"url":"` + git.URL + `/mcp","auth":"sometimes"}`); status != 400 {
		t.Fatalf("bad auth: %d %s", status, b)
	}
	status, b := put(`{"url":"` + git.URL + `/mcp","auth":"per_user","oauth_issuer":"` + p.server.URL + `/","oauth_client_id":"ant-queen-client","oauth_scopes":"read:repository","credential":"` + oauthClientSecret + `"}`)
	if status != 200 || strings.Contains(b, oauthClientSecret) || !strings.Contains(b, `"auth":"per_user"`) || !strings.Contains(b, `"oauth_issuer":"`+p.server.URL+`"`) {
		t.Fatalf("put: %d %s", status, b)
	}
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":["git"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}

	// Not connected yet: one tool that hands out a link, and nothing reaches the connector.
	_, res, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if names := strings.Join(toolNames(res), ","); names != "git__connect_account" || !strings.Contains(raw, `"ant-queen/needs_connection"`) {
		t.Fatalf("unconnected list: %s", raw)
	}
	if _, _, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"git__search","arguments":{}}}`); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "/connectors/connect?t=") {
		t.Fatalf("unconnected call: %s", raw)
	}
	_, res, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"git__connect_account","arguments":{}}}`)
	if strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "/connectors/connect?t=") {
		t.Fatalf("connect tool: %s", raw)
	}
	if calls.Load() != 0 {
		t.Fatal("a call reached the connector without a personal token")
	}
	// A service token has no person, so it does not see the connector at all.
	if _, res, raw = rpc(t, f, svc, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); len(toolNames(res)) != 0 {
		t.Fatalf("service token: %s", raw)
	}

	// /v1/connectors gives the same link.
	connections := func(tok string) []map[string]any {
		status, b, _ := f.call("GET", "/v1/connectors", tok, "", false)
		var out struct {
			Connectors []map[string]any `json:"connectors"`
		}
		if status != 200 || json.Unmarshal(b, &out) != nil {
			t.Fatalf("connections: %d %s", status, b)
		}
		return out.Connectors
	}
	conn := connections(alice)
	if len(conn) != 1 || conn[0]["connected"] != false || conn[0]["auth"] != "per_user" {
		t.Fatalf("connections: %v", conn)
	}
	link, _ := url.Parse(conn[0]["connect_url"].(string))

	// connect signs in at the provider; callback finishes for the account that signed in.
	connect := func(link *url.URL, account string) (int, string) {
		t.Helper()
		resp := noRedirect(t, f.server.URL+link.RequestURI())
		if resp.StatusCode != 302 {
			return resp.StatusCode, ""
		}
		to, _ := url.Parse(resp.Header.Get("Location"))
		q := to.Query()
		if !strings.HasPrefix(to.String(), p.server.URL+"/authorize?") || q.Get("client_id") != "ant-queen-client" || q.Get("code_challenge_method") != "S256" ||
			q.Get("scope") != "read:repository openid email" || !strings.HasSuffix(q.Get("redirect_uri"), "/connectors/oauth/callback") {
			t.Fatalf("authorize redirect: %s", to)
		}
		code := "code-" + account + "-" + q.Get("state")[:8]
		p.mu.Lock()
		p.codes[code] = oauthGrant{account, q.Get("code_challenge"), q.Get("redirect_uri")}
		p.mu.Unlock()
		status, b, _ := f.call("GET", "/connectors/oauth/callback?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), "", "", false)
		return status, string(b) + "|" + q.Get("state")
	}
	if resp := noRedirect(t, f.server.URL+"/connectors/connect?t=garbage"); resp.StatusCode != 400 {
		t.Fatalf("garbled ticket: %d", resp.StatusCode)
	}
	status, page := connect(link, "alice")
	if status != 200 || !strings.Contains(page, "is connected") || !strings.Contains(page, "alice") {
		t.Fatalf("callback: %d %s", status, page)
	}
	state := page[strings.LastIndex(page, "|")+1:]
	if status, _, _ := f.call("GET", "/connectors/oauth/callback?code=x&state="+url.QueryEscape(state), "", "", false); status != 400 {
		t.Fatalf("state reused: %d", status)
	}

	// Connected: the connector's real tools, run as alice with alice's own token.
	_, res, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)
	if names := strings.Join(toolNames(res), ","); names != "git__whoami,git__search" || strings.Contains(raw, "needs_connection") {
		t.Fatalf("connected list: %s", raw)
	}
	if _, _, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"git__whoami","arguments":{}}}`); !strings.Contains(raw, "you are alice") || strings.Contains(raw, "at-alice") {
		t.Fatalf("whoami: %s", raw)
	}
	if conn = connections(alice); conn[0]["connected"] != true || conn[0]["account"] != "alice" || conn[0]["connect_url"] != nil {
		t.Fatalf("connections after connect: %v", conn)
	}
	var sealed []byte
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT token_sealed FROM connector_tokens WHERE connector='git'`).Scan(&sealed); e != nil || strings.Contains(string(sealed), "at-alice") || strings.Contains(string(sealed), "rt-alice") {
		t.Fatalf("token stored in the clear: %v", e)
	}
	var leaked int
	_ = f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE target LIKE '%'||$1||'%'`, oauthClientSecret).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("client secret in the audit log")
	}

	// Bob is still not connected, and cannot connect someone else's account to his identity.
	if _, res, _ = rpc(t, f, bob, `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`); strings.Join(toolNames(res), ",") != "git__connect_account" {
		t.Fatal("bob sees alice's connection")
	}
	bobLink, _ := url.Parse(connections(bob)[0]["connect_url"].(string))
	if status, page = connect(bobLink, "mallory"); status != 403 || !strings.Contains(page, "same e-mail address") {
		t.Fatalf("mismatched account: %d %s", status, page)
	}
	if connections(bob)[0]["connected"] != false {
		t.Fatal("a mismatched account was saved")
	}

	// An expiring token is refreshed once, even by concurrent calls, and the rotated one is kept.
	p.mu.Lock()
	p.expiresIn = 1
	p.mu.Unlock()
	if status, page = connect(link2(t, f, alice, connections), "alice"); status != 200 {
		t.Fatalf("reconnect: %d %s", status, page)
	}
	p.mu.Lock()
	p.expiresIn = 3600
	p.mu.Unlock()
	before := p.refreshes.Load()
	var wg sync.WaitGroup
	errs := make(chan string, 5)
	for i := range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, raw := rpc(t, f, alice, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"git__whoami","arguments":{}}}`, 10+i)); !strings.Contains(raw, "you are alice") {
				errs <- raw
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("call during refresh: %s", e)
	}
	if n := p.refreshes.Load() - before; n != 1 {
		t.Fatalf("refreshed %d times, want 1", n)
	}

	// The provider rejects the token: the connection ends and the person is asked to reconnect.
	p.revoke("alice", false)
	if _, _, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"git__whoami","arguments":{}}}`); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "/connectors/connect?t=") {
		t.Fatalf("revoked access: %s", raw)
	}
	if connections(alice)[0]["connected"] != false {
		t.Fatal("a rejected connection was kept")
	}
	// A refresh token the provider no longer accepts ends the connection too.
	p.mu.Lock()
	p.expiresIn = 1
	p.mu.Unlock()
	if status, _ = connect(link2(t, f, alice, connections), "alice"); status != 200 {
		t.Fatal("reconnect")
	}
	p.revoke("alice", true)
	if _, _, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"git__whoami","arguments":{}}}`); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "/connectors/connect?t=") {
		t.Fatalf("revoked refresh: %s", raw)
	}
	var notConnected int
	_ = f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM requests WHERE operation='mcp.tools_call' AND error_code IN ('connector_not_connected','connector_unauthorized')`).Scan(&notConnected)
	if notConnected < 3 {
		t.Fatalf("not-connected calls logged: %d", notConnected)
	}

	// A connection that cannot be recorded is not kept, as with a sign-in. Taking the audit table away
	// stands in for an outage.
	if _, e := f.rt.Store.DB.Exec(ctx, `ALTER TABLE audit_events RENAME TO audit_events_off`); e != nil {
		t.Fatal(e)
	}
	status, page = connect(link2(t, f, alice, connections), "alice")
	if _, e := f.rt.Store.DB.Exec(ctx, `ALTER TABLE audit_events_off RENAME TO audit_events`); e != nil {
		t.Fatal(e)
	}
	if status != 503 || !strings.Contains(page, "could not be recorded") {
		t.Fatalf("connect while the audit log is down: %d %s", status, page)
	}
	if connections(alice)[0]["connected"] != false {
		t.Fatal("a connection that could not be recorded was kept")
	}

	// Disconnect, and changing the OAuth client disconnects everyone.
	p.mu.Lock()
	p.expiresIn = 3600
	p.mu.Unlock()
	if status, _ = connect(link2(t, f, alice, connections), "alice"); status != 200 {
		t.Fatal("reconnect")
	}
	if status, _, _ := f.call("DELETE", "/v1/connectors/git/connection", alice, "", false); status != 204 {
		t.Fatalf("disconnect: %d", status)
	}
	if status, _, _ := f.call("DELETE", "/v1/connectors/git/connection", alice, "", false); status != 404 {
		t.Fatalf("disconnect twice: %d", status)
	}
	if status, _ = connect(link2(t, f, alice, connections), "alice"); status != 200 {
		t.Fatal("reconnect")
	}
	if status, b = put(`{"url":"` + git.URL + `/mcp","auth":"per_user","oauth_issuer":"` + p.server.URL + `","oauth_client_id":"another-client"}`); status != 200 || !strings.Contains(b, `"connected_users":0`) {
		t.Fatalf("client change kept connections: %d %s", status, b)
	}
	// Switching to shared without a new credential drops the client secret instead of sending it as a token.
	if status, b = put(`{"url":"` + git.URL + `/mcp","auth":"shared"}`); status != 200 || !strings.Contains(b, `"credential_configured":false`) || !strings.Contains(b, `"oauth_client_id":""`) {
		t.Fatalf("switch to shared: %d %s", status, b)
	}

	// Every link, refusal and end of a personal connection is in the audit log, with the person as actor.
	count := func(action string) (n int) {
		if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action=$1`, action).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	for action, want := range map[string]int{
		"connector.connect":          5, // alice five times, one of them the first
		"connector.connect_refused":  1, // bob with mallory's account
		"connector.disconnect":       2, // link2 while connected, then the explicit DELETE
		"connector.connection_ended": 1, // the provider refused alice's refresh token
	} {
		if got := count(action); got != want {
			t.Errorf("%s recorded %d times, want %d", action, got, want)
		}
	}
	var actor, target, rid string
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT a.actor,a.target,a.request_id FROM audit_events a WHERE a.action='connector.connect' ORDER BY a.id LIMIT 1`).Scan(&actor, &target, &rid); e != nil {
		t.Fatal(e)
	}
	var aliceID, bobID string
	_ = f.rt.Store.DB.QueryRow(ctx, `SELECT id FROM users WHERE subject='alice'`).Scan(&aliceID)
	_ = f.rt.Store.DB.QueryRow(ctx, `SELECT id FROM users WHERE subject='bob'`).Scan(&bobID)
	if actor != aliceID || target != `git account="alice"` || rid == "" {
		t.Errorf("connect audit: actor=%q (alice is %q) target=%q request_id=%q", actor, aliceID, target, rid)
	}
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT actor,target FROM audit_events WHERE action='connector.connect_refused'`).Scan(&actor, &target); e != nil {
		t.Fatal(e)
	}
	if actor != bobID || target != `git reason=email_mismatch account="mallory"` {
		t.Errorf("refusal audit: actor=%q (bob is %q) target=%q", actor, bobID, target)
	}
	// What the audit log holds is names and reasons, never tokens, secrets or e-mail addresses.
	var secrets int
	_ = f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action LIKE 'connector.%' AND (target LIKE '%at-%' OR target LIKE '%rt-%' OR target LIKE '%'||$1||'%' OR target LIKE '%@%')`, oauthClientSecret).Scan(&secrets)
	if secrets != 0 {
		t.Errorf("%d audit entries hold a token, secret or e-mail address", secrets)
	}
}

// link2 disconnects a person (if connected) and fetches a fresh connect link.
func link2(t *testing.T, f *fixture, tok string, connections func(string) []map[string]any) *url.URL {
	t.Helper()
	f.call("DELETE", "/v1/connectors/git/connection", tok, "", false)
	c := connections(tok)
	s, _ := c[0]["connect_url"].(string)
	u, e := url.Parse(s)
	if e != nil || s == "" {
		t.Fatalf("no connect link: %v", c)
	}
	return u
}
