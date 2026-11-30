package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/config"
)

func deviceFixture(t *testing.T, m *oidcMock) *fixture {
	return newFixture(t, func(c *config.Config) {
		c.Auth = config.Auth{Mode: "oidc", Issuer: m.server.URL, ClientID: "gateway-test", ClientSecret: "secret", GroupsClaim: "groups", ServiceAudience: "gateway-test", DeviceClientID: "ant-code", OwnerGroups: []string{"org-owners"}, ServiceClients: []string{"ai-service"}}
	})
}

func postForm(t *testing.T, c *http.Client, u string, v url.Values) (int, string) {
	t.Helper()
	resp, e := c.PostForm(u, v)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// signInThroughVerify does what a person does: opens the link from the app, signs in with the identity
// provider when asked, and lands back on the approval page.
func signInThroughVerify(t *testing.T, f *fixture, m *oidcMock, userCode string) (*http.Client, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	verify := f.server.URL + "/auth/device/verify?user_code=" + userCode
	resp, e := c.Get(verify)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 || !strings.HasPrefix(resp.Header.Get("Location"), "/auth/login?next=") {
		t.Fatalf("not signed in must go to the login: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, e = c.Get(f.server.URL + resp.Header.Get("Location"))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	authorization, _ := url.Parse(resp.Header.Get("Location"))
	q := authorization.Query()
	m.mu.Lock()
	m.nonce, m.challenge = q.Get("nonce"), q.Get("code_challenge")
	m.mu.Unlock()
	resp, e = c.Get(f.server.URL + "/auth/callback?code=test-code&state=" + url.QueryEscape(q.Get("state")))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/auth/device/verify?user_code="+userCode {
		t.Fatalf("sign-in must return to the approval page: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, e = c.Get(verify)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return c, string(b)
}

// allowPoll lets the next poll through: the test does not wait out the polling interval.
func allowPoll(t *testing.T, f *fixture) {
	t.Helper()
	if _, e := f.rt.Store.DB.Exec(context.Background(), `UPDATE device_grants SET last_polled_at = now() - interval '1 minute', interval_seconds = 5`); e != nil {
		t.Fatal(e)
	}
}

func startDevice(t *testing.T, f *fixture) (device, user string) {
	t.Helper()
	code, body := postForm(t, http.DefaultClient, f.server.URL+"/auth/device", url.Values{"client_id": {"ant-code"}})
	if code != 200 {
		t.Fatalf("start: %d %s", code, body)
	}
	var d struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		URI        string `json:"verification_uri_complete"`
	}
	if e := json.Unmarshal([]byte(body), &d); e != nil || d.DeviceCode == "" || !regexp.MustCompile(`^[A-Z]{4}-[A-Z]{4}$`).MatchString(d.UserCode) || !strings.Contains(d.URI, d.UserCode) {
		t.Fatalf("start body: %s", body)
	}
	return d.DeviceCode, d.UserCode
}

func pollDevice(t *testing.T, f *fixture, device string) (int, map[string]any) {
	t.Helper()
	allowPoll(t, f)
	code, body := postForm(t, http.DefaultClient, f.server.URL+"/auth/token", url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {device}, "client_id": {"ant-code"}})
	var out map[string]any
	_ = json.Unmarshal([]byte(body), &out)
	return code, out
}

// A tool signs in through queen: the person approves in a browser, the tool gets queen's own tokens, and
// those work on /v1 under the person's policy, refresh, and can be revoked.
func TestDeviceLoginThroughQueen(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"finance","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	m.setGroups("/finance")

	device, user := startDevice(t, f)
	if code, out := pollDevice(t, f, device); code != 400 || out["error"] != "authorization_pending" {
		t.Fatalf("before approval: %d %v", code, out)
	}
	// Polling again at once is told to slow down.
	if _, e := f.rt.Store.DB.Exec(context.Background(), `UPDATE device_grants SET last_polled_at = now()`); e != nil {
		t.Fatal(e)
	}
	if code, body := postForm(t, http.DefaultClient, f.server.URL+"/auth/token", url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {device}, "client_id": {"ant-code"}}); code != 400 || !strings.Contains(body, "slow_down") {
		t.Fatalf("fast polling: %d %s", code, body)
	}

	browser, page := signInThroughVerify(t, f, m, user)
	csrf := regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`).FindStringSubmatch(page)
	if csrf == nil || !strings.Contains(page, user) {
		t.Fatalf("approval page: %s", page)
	}
	// A wrong form token is refused.
	if code, _ := postForm(t, browser, f.server.URL+"/auth/device/decision", url.Values{"user_code": {user}, "csrf": {"nope"}, "decision": {"approve"}}); code != 403 {
		t.Fatalf("bad csrf: %d", code)
	}
	if code, body := postForm(t, browser, f.server.URL+"/auth/device/decision", url.Values{"user_code": {user}, "csrf": {csrf[1]}, "decision": {"approve"}}); code != 200 || !strings.Contains(body, "Signed in") {
		t.Fatalf("approve: %d %s", code, body)
	}

	code, out := pollDevice(t, f, device)
	if code != 200 {
		t.Fatalf("after approval: %d %v", code, out)
	}
	access, refresh := out["access_token"].(string), out["refresh_token"].(string)
	if !strings.HasPrefix(access, "qa_") || !strings.HasPrefix(refresh, "qr_") {
		t.Fatalf("tokens: %v", out)
	}
	// The tool also learns who signed in, since its tokens carry no claims of their own.
	if claims, _ := out["claims"].(map[string]any); claims["email"] != "user@example.test" {
		t.Fatalf("claims: %v", out["claims"])
	}
	// The grant is single use.
	if code, out := pollDevice(t, f, device); code != 400 || out["error"] != "invalid_grant" && out["error"] != "access_denied" {
		t.Fatalf("second exchange: %d %v", code, out)
	}

	// The token is who it says: an ordinary person, so a Viewer in the Admin UI, and a model user under the policy.
	if code, body, _ := f.call("GET", "/admin/api/me", access, "", false); code != 200 || !strings.Contains(string(body), `"role":"viewer"`) {
		t.Fatalf("me: %d %s", code, body)
	}
	if code, body, _ := f.call("POST", "/v1/chat/completions", access, chat("fast", false), false); code != 200 {
		t.Fatalf("model call with a queen token: %d %s", code, body)
	}
	if code, _, _ := f.call("POST", "/v1/chat/completions", access, chat("quality", false), false); code == 200 {
		t.Fatal("a model outside the policy must be refused")
	}

	// Refreshing replaces both tokens; the old ones stop working.
	refreshed := func(tok string) (int, map[string]any) {
		c, body := postForm(t, http.DefaultClient, f.server.URL+"/auth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok}, "client_id": {"ant-code"}})
		var o map[string]any
		_ = json.Unmarshal([]byte(body), &o)
		return c, o
	}
	code, out = refreshed(refresh)
	if code != 200 {
		t.Fatalf("refresh: %d %v", code, out)
	}
	access2 := out["access_token"].(string)
	if code, _, _ := f.call("GET", "/admin/api/me", access, "", false); code != 401 {
		t.Fatalf("old access token after refresh: %d", code)
	}
	if code, _ := refreshed(refresh); code != 400 {
		t.Fatalf("old refresh token after refresh: %d", code)
	}
	if code, _, _ := f.call("GET", "/admin/api/me", access2, "", false); code != 200 {
		t.Fatalf("new access token: %d", code)
	}

	// Signing out revokes at once.
	if code, _ := postForm(t, http.DefaultClient, f.server.URL+"/auth/revoke", url.Values{"token": {access2}}); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _, _ := f.call("GET", "/admin/api/me", access2, "", false); code != 401 {
		t.Fatalf("revoked token: %d", code)
	}
	// An expired token is refused too.
	code, out = refreshed(out["refresh_token"].(string))
	if code != 400 {
		t.Fatalf("a revoked sign-in must not refresh: %d %v", code, out)
	}
	_ = time.Now
}

// Someone whose groups match no policy cannot sign a tool in, and is told why.
func TestDeviceLoginRefusedWithoutPolicy(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	m.setGroups("/nobody")
	device, user := startDevice(t, f)
	browser, page := signInThroughVerify(t, f, m, user)
	csrf := regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`).FindStringSubmatch(page)
	if csrf == nil {
		t.Fatalf("approval page: %s", page)
	}
	if code, body := postForm(t, browser, f.server.URL+"/auth/device/decision", url.Values{"user_code": {user}, "csrf": {csrf[1]}, "decision": {"approve"}}); code != 200 || !strings.Contains(body, "Not allowed") {
		t.Fatalf("refusal page: %d %s", code, body)
	}
	if code, out := pollDevice(t, f, device); code != 400 || out["error"] != "access_denied" {
		t.Fatalf("poll after refusal: %d %v", code, out)
	}
}

func TestDeviceLoginRejectsOtherClientsAndOpenRedirects(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	if code, _ := postForm(t, http.DefaultClient, f.server.URL+"/auth/device", url.Values{"client_id": {"someone-else"}}); code != 400 {
		t.Fatalf("unknown client: %d", code)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := c.Get(f.server.URL + "/auth/login?next=" + url.QueryEscape("https://evil.example/"))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	authorization, _ := url.Parse(resp.Header.Get("Location"))
	m.mu.Lock()
	m.nonce, m.challenge = authorization.Query().Get("nonce"), authorization.Query().Get("code_challenge")
	m.mu.Unlock()
	jar, _ := cookiejar.New(nil)
	c.Jar = jar
	// Redo with a jar so the sealed login cookie comes back.
	resp, _ = c.Get(f.server.URL + "/auth/login?next=" + url.QueryEscape("//evil.example"))
	resp.Body.Close()
	authorization, _ = url.Parse(resp.Header.Get("Location"))
	m.mu.Lock()
	m.nonce, m.challenge = authorization.Query().Get("nonce"), authorization.Query().Get("code_challenge")
	m.mu.Unlock()
	resp, _ = c.Get(f.server.URL + "/auth/callback?code=test-code&state=" + url.QueryEscape(authorization.Query().Get("state")))
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/admin" {
		t.Fatalf("an off-site next must be ignored, got %q", loc)
	}
}

func approve(t *testing.T, f *fixture, m *oidcMock, user string) string {
	t.Helper()
	browser, page := signInThroughVerify(t, f, m, user)
	csrf := regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`).FindStringSubmatch(page)
	if csrf == nil {
		t.Fatalf("approval page: %s", page)
	}
	_, body := postForm(t, browser, f.server.URL+"/auth/device/decision", url.Values{"user_code": {user}, "csrf": {csrf[1]}, "decision": {"approve"}})
	return body
}

// Once a group has tool access, that is the rule for signing a tool in: a policy alone is not enough, and a
// person with tool access but no policy can sign in yet cannot call a model. A policy lists the groups it
// applies to, so its name need not match a group.
func TestToolAccessGateAndPolicyGroups(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"engineering","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[],"groups":["finance","ops"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	if code, body := ownerCall(t, f, owner, "PUT", "/admin/api/access", `{"name":"ai-user","tool_access":true}`); code != 200 || !strings.Contains(body, `"configured":true`) {
		t.Fatalf("grant tool access: %d %s", code, body)
	}
	code, body := ownerCall(t, f, owner, "GET", "/admin/api/access", "")
	if code != 200 || !strings.Contains(body, `"name":"ops","tool_access":false,"policies":["engineering"]`) {
		t.Fatalf("the page lists a group a policy names: %d %s", code, body)
	}

	// A policy but no tool access: refused.
	m.setSubject("a")
	m.setGroups("/finance")
	device, user := startDevice(t, f)
	if body := approve(t, f, m, user); !strings.Contains(body, "Not allowed") {
		t.Fatalf("policy without tool access: %s", body)
	}
	if code, out := pollDevice(t, f, device); code != 400 || out["error"] != "access_denied" {
		t.Fatalf("poll: %d %v", code, out)
	}

	// Tool access and a policy through its group list: signed in, and the model works.
	m.setSubject("b")
	m.setGroups("/ai-user", "/ops")
	device, user = startDevice(t, f)
	if body := approve(t, f, m, user); !strings.Contains(body, "Signed in") {
		t.Fatalf("tool access: %s", body)
	}
	code, out := pollDevice(t, f, device)
	if code != 200 {
		t.Fatalf("exchange: %d %v", code, out)
	}
	if code, b, _ := f.call("POST", "/v1/chat/completions", out["access_token"].(string), chat("fast", false), false); code != 200 {
		t.Fatalf("model through the policy's group list: %d %s", code, b)
	}

	// Tool access and no policy: signed in, no model.
	m.setSubject("c")
	m.setGroups("/ai-user")
	device, user = startDevice(t, f)
	if body := approve(t, f, m, user); !strings.Contains(body, "Signed in") {
		t.Fatalf("tool access without policy: %s", body)
	}
	code, out = pollDevice(t, f, device)
	if code != 200 {
		t.Fatalf("exchange: %d %v", code, out)
	}
	if code, _, _ := f.call("POST", "/v1/chat/completions", out["access_token"].(string), chat("fast", false), false); code != 403 {
		t.Fatalf("no policy must mean no model: %d", code)
	}
}
