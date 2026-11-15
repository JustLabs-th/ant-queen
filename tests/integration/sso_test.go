package integration

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/config"
)

func ssoFixture(t *testing.T, m *oidcMock) *fixture {
	return newFixture(t, func(c *config.Config) {
		c.Auth = config.Auth{Mode: "oidc", Issuer: m.server.URL, ClientID: "gateway-test", ClientSecret: "secret", GroupsClaim: "groups", ServiceAudience: "gateway-test", OwnerGroups: []string{"org-owners"}, AdminGroups: []string{"org-admins"}, PayloadGroups: []string{"auditors"}, ServiceClients: []string{"ai-service"}}
	})
}

func me(t *testing.T, f *fixture, c *http.Client) (int, string) {
	t.Helper()
	resp, e := c.Get(f.server.URL + "/admin/api/me")
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSSOGroupsDriveRoleAndAreRefreshedOnLogin(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)

	m.setGroups("/org-admins")
	client, status := oidcLogin(t, f, m)
	if status != 303 {
		t.Fatal("login", status)
	}
	if code, body := me(t, f, client); code != 200 || !strings.Contains(body, `"role":"admin"`) || !strings.Contains(body, `"can_read_payload":true`) {
		t.Fatalf("admin group: %d %s", code, body)
	}

	// Removed from the group at the IdP: the next login demotes the stored user.
	m.setGroups("/llm-users")
	client, status = oidcLogin(t, f, m)
	if status != 303 {
		t.Fatal("login", status)
	}
	if code, body := me(t, f, client); code != 200 || !strings.Contains(body, `"role":"viewer"`) || !strings.Contains(body, `"can_read_payload":false`) {
		t.Fatalf("demoted: %d %s", code, body)
	}

	// Payload group alone grants payload read without admin.
	m.setGroups("/auditors")
	client, _ = oidcLogin(t, f, m)
	if _, body := me(t, f, client); !strings.Contains(body, `"role":"viewer"`) || !strings.Contains(body, `"can_read_payload":true`) {
		t.Fatalf("auditor: %s", body)
	}
}

func TestSSOOwnersAloneChangeProvidersAndRoles(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	send := func(c *http.Client, method, path, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
		req.Header.Set("X-Gateway-Admin", "1")
		resp, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	provider := `{"type":"openai","base_url":"https://upstream.test/v1","api_key":"sk-test"}`

	// user-2 signs in first so there is someone whose role can be changed.
	m.setSubject("user-2")
	m.setGroups("/llm-users")
	if _, status := oidcLogin(t, f, m); status != 303 {
		t.Fatal("login", status)
	}
	var other string
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE subject='user-2'`).Scan(&other); e != nil {
		t.Fatal(e)
	}

	m.setSubject("user-1")
	m.setGroups("/org-admins")
	admin, _ := oidcLogin(t, f, m)
	if _, body := me(t, f, admin); !strings.Contains(body, `"role":"admin"`) {
		t.Fatalf("admin group: %s", body)
	}
	if code := send(admin, "GET", "/admin/api/keys", ""); code != 200 {
		t.Errorf("admin reads keys: %d", code)
	}
	if code := send(admin, "PUT", "/admin/api/providers/extra", provider); code != 403 {
		t.Errorf("admin changes a provider: want 403, got %d", code)
	}
	if code := send(admin, "PATCH", "/admin/api/users/"+other, `{"role":"owner","can_read_payload":true}`); code != 403 {
		t.Errorf("admin changes a role: want 403, got %d", code)
	}

	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	if _, body := me(t, f, owner); !strings.Contains(body, `"role":"owner"`) || !strings.Contains(body, `"can_read_payload":true`) {
		t.Fatalf("owner group: %s", body)
	}
	if code := send(owner, "PUT", "/admin/api/providers/extra", provider); code != 204 && code != 200 {
		t.Errorf("owner changes a provider: %d", code)
	}
	if code := send(owner, "PATCH", "/admin/api/users/"+other, `{"role":"admin","can_read_payload":false}`); code != 204 {
		t.Errorf("owner changes a role: %d", code)
	}
}

func TestSSOServiceTokenManagesKeysWithoutCSRFOrOwner(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})

	status, body, _ := f.call("POST", "/admin/api/keys", svc, `{"name":"edge-7","allowed_models":["fast"],"rpm":30,"concurrency":2,"monthly_budget_microusd":0}`, false)
	if status != 200 || !strings.Contains(string(body), `"token"`) {
		t.Fatalf("service key creation: %d %s", status, body)
	}
	status, body, _ = f.call("GET", "/admin/api/keys", svc, "", false)
	if status != 200 || !strings.Contains(string(body), "edge-7") {
		t.Fatalf("service key list: %d %s", status, body)
	}

	for name, tok := range map[string]string{
		"unlisted client": m.sign(t, map[string]any{"sub": "x", "azp": "someone-else"}),
		"wrong audience":  m.sign(t, map[string]any{"sub": "x", "azp": "ai-service", "aud": "other"}),
		"expired":         m.sign(t, map[string]any{"sub": "x", "azp": "ai-service", "exp": time.Now().Add(-time.Minute).Unix()}),
		"malformed":       "garbage",
	} {
		status, _, _ = f.call("GET", "/admin/api/keys", tok, "", false)
		if name == "unlisted client" {
			if status != 403 {
				t.Errorf("%s: want 403 (valid token, no admin rights), got %d", name, status)
			}
			continue
		}
		if status != 401 {
			t.Errorf("%s: want 401, got %d", name, status)
		}
	}
}

func TestSSOBackchannelLogoutEndsSessions(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	m.setGroups("/org-admins")
	client, status := oidcLogin(t, f, m)
	if status != 303 {
		t.Fatal("login", status)
	}
	if code, _ := me(t, f, client); code != 200 {
		t.Fatal("session should be valid before logout", code)
	}

	jti := fmt.Sprintf("j-%d", time.Now().UnixNano())
	logout := m.sign(t, map[string]any{"sub": "user-1", "jti": jti, "events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}})
	resp, e := http.PostForm(f.server.URL+"/auth/backchannel-logout", url.Values{"logout_token": {logout}})
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("backchannel logout: %d", resp.StatusCode)
	}
	if code, _ := me(t, f, client); code != 401 {
		t.Fatalf("session must be gone after back-channel logout, got %d", code)
	}

	// The same token again is a replay: refused, and the user's new session survives.
	client, status = oidcLogin(t, f, m)
	if status != 303 {
		t.Fatal("second login", status)
	}
	resp, e = http.PostForm(f.server.URL+"/auth/backchannel-logout", url.Values{"logout_token": {logout}})
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("replayed logout token must be 400, got %d", resp.StatusCode)
	}
	if code, _ := me(t, f, client); code != 200 {
		t.Fatalf("a replay must not end the new session, got %d", code)
	}

	resp, e = http.PostForm(f.server.URL+"/auth/backchannel-logout", url.Values{"logout_token": {"garbage"}})
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("forged logout token must be 400, got %d", resp.StatusCode)
	}
}
