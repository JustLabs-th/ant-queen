package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"testing"
	"time"

	"ant-queen/internal/store"
)

// signInTool signs user-1 in through the browser and approves a tool sign-in, as ant-drones does. It returns
// the browser (holding a console session) and the tool's tokens.
func signInTool(t *testing.T, f *fixture, m *oidcMock) (browser *http.Client, access, refresh string) {
	t.Helper()
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"finance","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	m.setGroups("/finance")
	device, user := startDevice(t, f)
	browser, page := signInThroughVerify(t, f, m, user)
	csrf := regexp.MustCompile(`name="csrf" value="([0-9a-f]+)"`).FindStringSubmatch(page)
	if csrf == nil {
		t.Fatalf("approval page: %s", page)
	}
	if code, body := postForm(t, browser, f.server.URL+"/auth/device/decision", url.Values{"user_code": {user}, "csrf": {csrf[1]}, "decision": {"approve"}}); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	code, out := pollDevice(t, f, device)
	if code != 200 {
		t.Fatalf("token: %d %v", code, out)
	}
	return browser, out["access_token"].(string), out["refresh_token"].(string)
}

func refreshTool(t *testing.T, f *fixture, refresh string) int {
	t.Helper()
	code, _ := postForm(t, http.DefaultClient, f.server.URL+"/auth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {"ant-code"}})
	return code
}

func consoleStatus(t *testing.T, f *fixture, browser *http.Client) int {
	t.Helper()
	resp, e := browser.Get(f.server.URL + "/admin/api/me")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// When the identity provider logs someone out (they left, or their account was disabled), their tools are
// signed out too, not only their browser.
func TestBackchannelLogoutEndsToolSignIns(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	_, access, refresh := signInTool(t, f, m)
	if code, _, _ := f.call("GET", "/v1/client-config", access, "", false); code != 200 {
		t.Fatalf("tool token before logout: %d", code)
	}
	logout := m.sign(t, map[string]any{"sub": "user-1", "jti": fmt.Sprintf("j-%d", time.Now().UnixNano()), "events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}})
	if code, body := postForm(t, http.DefaultClient, f.server.URL+"/auth/backchannel-logout", url.Values{"logout_token": {logout}}); code != 200 {
		t.Fatalf("backchannel logout: %d %s", code, body)
	}
	if code, _, _ := f.call("GET", "/v1/client-config", access, "", false); code != 401 {
		t.Fatalf("tool access token after logout: %d", code)
	}
	if code, _, _ := f.call("POST", "/v1/chat/completions", access, chat("fast", false), false); code != 401 {
		t.Fatalf("model call after logout: %d", code)
	}
	if code := refreshTool(t, f, refresh); code != 400 {
		t.Fatalf("refresh after logout: %d", code)
	}
}

// Refreshing keeps a tool signed in only up to store.LoginMaxAge from approval; then the person signs in again.
func TestToolSignInEndsAtMaxAge(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	ctx := context.Background()
	_, _, refresh := signInTool(t, f, m)

	// A day before the limit, refreshing works, but the new refresh token lasts only until the limit.
	if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE login_tokens SET created_at = now() - make_interval(secs=>$1) + interval '1 day'`, store.LoginMaxAge.Seconds()); e != nil {
		t.Fatal(e)
	}
	code, body := postForm(t, http.DefaultClient, f.server.URL+"/auth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {"ant-code"}})
	if code != 200 {
		t.Fatalf("refresh within the limit: %d %s", code, body)
	}
	var withinLimit bool
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT refresh_expires_at <= created_at + make_interval(secs=>$1) FROM login_tokens`, store.LoginMaxAge.Seconds()).Scan(&withinLimit); e != nil || !withinLimit {
		t.Fatalf("a refresh must not reach past the limit: %v %v", withinLimit, e)
	}
	var out map[string]any
	_ = json.Unmarshal([]byte(body), &out)

	// Past the limit, the sign-in is over however fresh its refresh token is.
	if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE login_tokens SET created_at = now() - make_interval(secs=>$1) - interval '1 minute', refresh_expires_at = now() + interval '1 day'`, store.LoginMaxAge.Seconds()); e != nil {
		t.Fatal(e)
	}
	if code := refreshTool(t, f, out["refresh_token"].(string)); code != 400 {
		t.Fatalf("refresh past the limit: %d", code)
	}
}

// An Owner can sign a person out of everything at once: their console session and every tool.
func TestOwnerSignsPersonOutEverywhere(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	browser, access, refresh := signInTool(t, f, m)
	if code := consoleStatus(t, f, browser); code != 200 {
		t.Fatalf("console before sign-out: %d", code)
	}
	var userID string
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE subject='user-1'`).Scan(&userID); e != nil {
		t.Fatal(e)
	}
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
	notOwner := m.sign(t, map[string]any{"sub": "victor", "email": "victor@example.test", "groups": []string{"/finance"}})
	if code, _, _ := f.call("POST", "/admin/api/users/"+userID+"/sign-out", notOwner, "", false); code != 403 {
		t.Fatalf("a non-owner must not sign people out: %d", code)
	}
	if code, b, _ := f.call("POST", "/admin/api/users/"+userID+"/sign-out", owner, "", false); code != 204 {
		t.Fatalf("sign-out: %d %s", code, b)
	}
	if code := consoleStatus(t, f, browser); code != 401 {
		t.Fatalf("console session after sign-out: %d", code)
	}
	if code, _, _ := f.call("GET", "/v1/client-config", access, "", false); code != 401 {
		t.Fatalf("tool token after sign-out: %d", code)
	}
	if code := refreshTool(t, f, refresh); code != 400 {
		t.Fatalf("refresh after sign-out: %d", code)
	}
	if code, _, _ := f.call("POST", "/admin/api/users/no-such-person/sign-out", owner, "", false); code != 404 {
		t.Fatalf("unknown person: %d", code)
	}
}
