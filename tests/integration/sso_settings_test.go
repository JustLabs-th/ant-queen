package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func ownerCall(t *testing.T, f *fixture, c *http.Client, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
	req.Header.Set("X-Gateway-Admin", "1")
	resp, e := c.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, e := resp.Body.Read(buf)
		b.Write(buf[:n])
		if e != nil {
			break
		}
	}
	return resp.StatusCode, b.String()
}

// An Owner can point queen at another identity provider from the Admin UI: the connection is checked
// first, the new provider takes over without a restart, and the client secret is never sent back.
func TestSSOSettingsSwitchProviderLive(t *testing.T) {
	m := newOIDCMock(t)
	m2 := newOIDCMock(t)
	f := ssoFixture(t, m)
	m.setGroups("/org-owners")
	owner, status := oidcLogin(t, f, m)
	if status != 303 {
		t.Fatal("login", status)
	}

	// Before: only the config's provider is trusted.
	oldTok := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	newTok := m2.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if code, _, _ := f.call("GET", "/admin/api/keys", oldTok, "", false); code != 200 {
		t.Fatalf("config provider token: %d", code)
	}
	if code, _, _ := f.call("GET", "/admin/api/keys", newTok, "", false); code != 401 {
		t.Fatalf("other provider token before the switch: %d", code)
	}

	// A wrong secret fails the check and saves nothing.
	bad := `{"issuer":"` + m2.server.URL + `","client_secret":"wrong"}`
	code, body := ownerCall(t, f, owner, "PUT", "/admin/api/settings/sso", bad)
	if code != 422 || !strings.Contains(body, "rejected the client") {
		t.Fatalf("wrong secret: %d %s", code, body)
	}
	if code, _, _ := f.call("GET", "/admin/api/keys", newTok, "", false); code != 401 {
		t.Fatalf("a failed save must change nothing: %d", code)
	}

	// An unreachable issuer fails too.
	if code, _ := ownerCall(t, f, owner, "PUT", "/admin/api/settings/sso", `{"issuer":"http://127.0.0.1:1","client_secret":"secret"}`); code != 422 {
		t.Fatalf("unreachable issuer: %d", code)
	}

	// The check alone reports each step and saves nothing.
	code, body = ownerCall(t, f, owner, "POST", "/admin/api/settings/sso/test", `{"issuer":"`+m2.server.URL+`","client_secret":"newsecret"}`)
	if code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("test: %d %s", code, body)
	}

	// A good save takes effect at once.
	good := `{"issuer":"` + m2.server.URL + `","client_secret":"newsecret"}`
	code, body = ownerCall(t, f, owner, "PUT", "/admin/api/settings/sso", good)
	if code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	if strings.Contains(body, "newsecret") || strings.Contains(body, "client_secret_sealed") {
		t.Fatalf("the client secret leaked: %s", body)
	}
	var view struct {
		Config struct {
			SSO struct {
				Issuer          string          `json:"issuer"`
				ClientSecretSet bool            `json:"client_secret_set"`
				SetHere         map[string]bool `json:"set_here"`
			} `json:"sso"`
		} `json:"config"`
	}
	if e := json.Unmarshal([]byte(body), &view); e != nil {
		t.Fatal(e)
	}
	if view.Config.SSO.Issuer != m2.server.URL || !view.Config.SSO.ClientSecretSet || !view.Config.SSO.SetHere["issuer"] || view.Config.SSO.SetHere["client_id"] {
		t.Fatalf("view: %+v", view.Config.SSO)
	}
	if code, _, _ := f.call("GET", "/admin/api/keys", newTok, "", false); code != 200 {
		t.Fatalf("new provider token after the switch: %d", code)
	}
	if code, _, _ := f.call("GET", "/admin/api/keys", oldTok, "", false); code != 401 {
		t.Fatalf("old provider token after the switch: %d", code)
	}
	var stored string
	if e := f.rt.Store.DB.QueryRow(t.Context(), `SELECT value::text FROM settings WHERE key='sso'`).Scan(&stored); e != nil || strings.Contains(stored, "newsecret") {
		t.Fatalf("the secret must be stored sealed: %v %s", e, stored)
	}
	if _, b, _ := f.call("GET", "/.well-known/ant-queen", "", "", false); !strings.Contains(string(b), m2.server.URL) {
		t.Fatalf("discovery still names the old issuer: %s", b)
	}

	// Reset goes back to the config file's provider.
	if code, _ := ownerCall(t, f, owner, "DELETE", "/admin/api/settings/sso", ""); code != 200 {
		t.Fatalf("reset: %d", code)
	}
	if code, _, _ := f.call("GET", "/admin/api/keys", oldTok, "", false); code != 200 {
		t.Fatalf("config provider after reset: %d", code)
	}
}

func TestSSOSettingsAreOwnerOnly(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	m.setGroups("/org-admins")
	admin, _ := oidcLogin(t, f, m)
	for _, c := range []struct{ method, path string }{{"PUT", "/admin/api/settings/sso"}, {"DELETE", "/admin/api/settings/sso"}, {"POST", "/admin/api/settings/sso/test"}} {
		if code, _ := ownerCall(t, f, admin, c.method, c.path, `{}`); code != 403 {
			t.Errorf("%s %s as admin: %d", c.method, c.path, code)
		}
	}
}

// An Owner sees the claims their identity provider sent at sign-in, and can ask what role a set of
// groups would get, before touching the role mapping.
func TestSSOClaimsAndRolePreview(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	m.setGroups("/org-admins", "/finance")
	admin, status := oidcLogin(t, f, m)
	if status != 303 {
		t.Fatal("login", status)
	}

	code, body := ownerCall(t, f, admin, "GET", "/admin/api/me/claims", "")
	if code != 200 || !strings.Contains(body, `"available":true`) {
		t.Fatalf("claims: %d %s", code, body)
	}
	var got struct {
		Snapshot struct {
			GroupsClaim string                    `json:"groups_claim"`
			Groups      []string                  `json:"groups"`
			Claims      map[string]map[string]any `json:"claims"`
			Candidates  []string                  `json:"candidates"`
		} `json:"snapshot"`
	}
	if e := json.Unmarshal([]byte(body), &got); e != nil {
		t.Fatal(e)
	}
	s := got.Snapshot
	if s.GroupsClaim != "groups" || len(s.Groups) != 2 || s.Groups[0] != "org-admins" {
		t.Fatalf("groups: %+v", s)
	}
	if _, ok := s.Claims["email"]; !ok {
		t.Errorf("email claim missing: %v", s.Claims)
	}
	for _, noisy := range []string{"nonce", "exp", "iat"} {
		if _, ok := s.Claims[noisy]; ok {
			t.Errorf("%s should be left out", noisy)
		}
	}
	if len(s.Candidates) != 1 || s.Candidates[0] != "groups" {
		t.Errorf("candidates: %v", s.Candidates)
	}

	// Own groups, no body: an Admin group member is an Admin.
	code, body = ownerCall(t, f, admin, "POST", "/admin/api/roles/preview", `{}`)
	if code != 200 || !strings.Contains(body, `"role":"admin"`) || !strings.Contains(body, `"admin_matches":["org-admins"]`) {
		t.Fatalf("own preview: %d %s", code, body)
	}
	// Typed groups.
	code, body = ownerCall(t, f, admin, "POST", "/admin/api/roles/preview", `{"groups":["/org-owners"]}`)
	if code != 200 || !strings.Contains(body, `"role":"owner"`) {
		t.Fatalf("owner preview: %d %s", code, body)
	}
	code, body = ownerCall(t, f, admin, "POST", "/admin/api/roles/preview", `{"groups":["nobody"]}`)
	if code != 200 || !strings.Contains(body, `"role":"viewer"`) || !strings.Contains(body, `"can_read_payload":false`) {
		t.Fatalf("viewer preview: %d %s", code, body)
	}
}

// The four steps of setting up roles for tools: make a role, map a group to it (optional), give groups tool
// access, choose the defaults. A person may also be given roles by hand.
func TestUserRolesSetupFlow(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	call := func(method, path, body string) (int, string) { return ownerCall(t, f, owner, method, path, body) }

	// The ready-made roles exist and cannot be changed.
	code, body := call("GET", "/admin/api/user-roles", "")
	if code != 200 || !strings.Contains(body, `"name":"reader"`) || !strings.Contains(body, `"name":"developer"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, _ := call("PUT", "/admin/api/user-roles/reader", `{"description":"x","spec":{}}`); code != 409 {
		t.Fatalf("a ready-made role must not change: %d", code)
	}

	// 1. Make a role. Bad input is refused.
	if code, _ := call("PUT", "/admin/api/user-roles/support", `{"description":"x","spec":{"rules":{"deny":["rm -rf"]}}}`); code != 400 {
		t.Fatalf("a bad rule: %d", code)
	}
	spec := `{"description":"Front desk","spec":{"tools":{"allow":["read_file","grep"],"deny":["shell"]},"mode":{"default":"plan","max":"default"},"limits":{"max_steps":20}}}`
	if code, body := call("PUT", "/admin/api/user-roles/support", spec); code != 200 || !strings.Contains(body, `"name":"support"`) {
		t.Fatalf("make a role: %d %s", code, body)
	}

	// 2. Map a group to it (optional), and 3. give groups tool access.
	if code, body := call("PUT", "/admin/api/access", `{"name":"frontdesk","roles":["support"]}`); code != 200 || !strings.Contains(body, `"roles":["support"]`) {
		t.Fatalf("map a group: %d %s", code, body)
	}
	if code, _ := call("PUT", "/admin/api/access", `{"name":"frontdesk","roles":["nope"]}`); code != 400 {
		t.Fatalf("an unknown role: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/settings", `{"tool_groups":["frontdesk","ai-user"]}`); code != 200 {
		t.Fatalf("groups for tools: %d", code)
	}

	// 4. Defaults, one for members and one for admins.
	if code, body := call("PUT", "/admin/api/user-roles/defaults", `{"member":"reader","admin":"developer"}`); code != 200 || !strings.Contains(body, `"admin":"developer"`) {
		t.Fatalf("defaults: %d %s", code, body)
	}
	if code, _ := call("PUT", "/admin/api/user-roles/defaults", `{"member":"nope"}`); code != 400 {
		t.Fatalf("an unknown default: %d", code)
	}
	if code, _ := call("DELETE", "/admin/api/user-roles/reader", ""); code != 409 {
		t.Fatalf("a ready-made role is not deleted: %d", code)
	}

	// What people would get.
	preview := func(groups string, admin bool) string {
		_, b := call("POST", "/admin/api/user-roles/preview", `{"groups":`+groups+`,"admin":`+map[bool]string{true: "true", false: "false"}[admin]+`}`)
		return b
	}
	if b := preview(`["frontdesk"]`, false); !strings.Contains(b, `"roles":["support"]`) || !strings.Contains(b, `"from":"group:frontdesk"`) {
		t.Fatalf("a mapped group: %s", b)
	}
	if b := preview(`["ai-user"]`, false); !strings.Contains(b, `"roles":["reader"]`) || !strings.Contains(b, `"from":"default"`) {
		t.Fatalf("a member with no mapping gets the member default: %s", b)
	}
	if b := preview(`["ai-user"]`, true); !strings.Contains(b, `"roles":["developer"]`) {
		t.Fatalf("an admin with no mapping gets the admin default: %s", b)
	}
	if b := preview(`["frontdesk","ai-user"]`, false); !strings.Contains(b, `"max_steps":20`) {
		t.Fatalf("roles add up: %s", b)
	}

	// By hand: an administrator gives one person a role.
	var user string
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE subject='user-1'`).Scan(&user); e != nil {
		t.Fatal(e)
	}
	if code, body := call("PUT", "/admin/api/users/"+user+"/roles", `{"roles":["deployer"]}`); code != 200 || !strings.Contains(body, `"from":"person"`) {
		t.Fatalf("assign by hand: %d %s", code, body)
	}
	if code, body := call("GET", "/admin/api/users/"+user+"/roles", ""); code != 200 || !strings.Contains(body, `"roles":["deployer"]`) {
		t.Fatalf("read back: %d %s", code, body)
	}
	if code, body := call("PUT", "/admin/api/users/"+user+"/roles", `{"roles":[]}`); code != 200 || !strings.Contains(body, `"from":"default"`) {
		t.Fatalf("clearing goes back to the default: %d %s", code, body)
	}

	// Removing a role removes it from every group and person; a default cannot be removed.
	if code, _ := call("DELETE", "/admin/api/user-roles/support", ""); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if b := preview(`["frontdesk"]`, false); strings.Contains(b, "support") {
		t.Fatalf("a removed role must be gone from groups: %s", b)
	}

	// Admins read, only owners change.
	m.setGroups("/org-admins")
	admin, _ := oidcLogin(t, f, m)
	if code, _ := ownerCall(t, f, admin, "GET", "/admin/api/user-roles", ""); code != 200 {
		t.Errorf("admin reads roles: %d", code)
	}
	if code, _ := ownerCall(t, f, admin, "PUT", "/admin/api/user-roles/x", `{"spec":{}}`); code != 403 {
		t.Errorf("admin must not change roles: %d", code)
	}
}
