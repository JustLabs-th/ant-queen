package integration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ant-queen/internal/store"
)

// Setting up roles: make a tool set, make a role from it, map a group, choose the default; a person may also be
// given roles by hand.
func TestRolesSetupFlow(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	f.explicitRoles = true
	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	call := func(method, path, body string) (int, string) { return ownerCall(t, f, owner, method, path, body) }

	// The ready-made tool sets and roles exist and cannot be changed.
	code, body := call("GET", "/admin/api/roles", "")
	if code != 200 || !strings.Contains(body, `"tool_sets":[`) || !strings.Contains(body, `"name":"reader"`) || !strings.Contains(body, `"name":"developer"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, _ := call("PUT", "/admin/api/tool-sets/reader", `{"description":"x","spec":{}}`); code != 409 {
		t.Fatalf("a ready-made tool set must not change: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/roles/reader", `{"console":"owner"}`); code != 409 {
		t.Fatalf("a ready-made role must not change: %d", code)
	}

	// 1. A tool set. Bad input is refused.
	if code, _ := call("PUT", "/admin/api/tool-sets/support", `{"description":"x","spec":{"rules":{"deny":["rm -rf"]}}}`); code != 400 {
		t.Fatalf("a bad rule: %d", code)
	}
	spec := `{"description":"Front desk","spec":{"tools":{"allow":["read_file","grep"],"deny":["shell"]},"mode":{"default":"plan","max":"default"},"limits":{"max_steps":20}}}`
	if code, body := call("PUT", "/admin/api/tool-sets/support", spec); code != 200 || !strings.Contains(body, `"name":"support"`) {
		t.Fatalf("make a tool set: %d %s", code, body)
	}

	// 2. A policy, and a role that gives the tool set, the policy and no console.
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if code, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"desk-models","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[]}`, false); code != 200 {
		t.Fatalf("policy: %d %s", code, b)
	}
	if code, _ := call("PUT", "/admin/api/roles/frontdesk", `{"tool_set":"nope"}`); code != 400 {
		t.Fatalf("an unknown tool set: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/roles/frontdesk", `{"tool_set":"support","policies":["nope"]}`); code != 400 {
		t.Fatalf("an unknown policy: %d", code)
	}
	if code, body := call("PUT", "/admin/api/roles/frontdesk", `{"description":"Front desk","tool_set":"support","policies":["desk-models"],"console":"none"}`); code != 200 || !strings.Contains(body, `"tool_set":"support"`) {
		t.Fatalf("make a role: %d %s", code, body)
	}
	if code, _ := call("DELETE", "/admin/api/tool-sets/support", ""); code != 409 {
		t.Fatalf("a tool set a role uses must stay: %d", code)
	}

	// 3. Map groups to roles, and choose the default.
	if code, body := call("PUT", "/admin/api/role-groups", `{"name":"frontdesk","roles":["frontdesk"]}`); code != 200 || !strings.Contains(body, `"name":"frontdesk","roles":["frontdesk"]`) {
		t.Fatalf("map a group: %d %s", code, body)
	}
	if code, _ := call("PUT", "/admin/api/role-groups", `{"name":"frontdesk","roles":["nope"]}`); code != 400 {
		t.Fatalf("an unknown role: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/role-default", `{"role":"nope"}`); code != 400 {
		t.Fatalf("an unknown default: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/role-default", `{"role":"reader"}`); code != 200 {
		t.Fatalf("default: %d", code)
	}
	if code, _ := call("DELETE", "/admin/api/roles/reader", ""); code != 409 {
		t.Fatalf("the default role is not deleted: %d", code)
	}

	// What people would get.
	preview := func(groups string) string {
		_, b := call("POST", "/admin/api/role-preview", `{"groups":`+groups+`}`)
		return b
	}
	if b := preview(`["frontdesk"]`); !strings.Contains(b, `"roles":["frontdesk"]`) || !strings.Contains(b, `"from":"group:frontdesk"`) || !strings.Contains(b, `"tools":true`) || !strings.Contains(b, `"policies":["desk-models"]`) || !strings.Contains(b, `"console":"none"`) {
		t.Fatalf("a mapped group: %s", b)
	}
	if b := preview(`["stranger"]`); !strings.Contains(b, `"roles":["reader"]`) || !strings.Contains(b, `"from":"default"`) {
		t.Fatalf("a person with no mapping gets the default: %s", b)
	}
	if code, _ := call("PUT", "/admin/api/role-default", `{"role":""}`); code != 200 {
		t.Fatalf("no default: %d", code)
	}
	if b := preview(`["stranger"]`); !strings.Contains(b, `"roles":[]`) || !strings.Contains(b, `"tools":false`) || !strings.Contains(b, `"console":"none"`) {
		t.Fatalf("with no default a stranger gets nothing: %s", b)
	}
	if code, _ := call("PUT", "/admin/api/roles/desk-lead", `{"tool_set":"developer","console":"admin"}`); code != 200 {
		t.Fatalf("a second role: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/role-groups", `{"name":"leads","roles":["desk-lead"]}`); code != 200 {
		t.Fatalf("map leads: %d", code)
	}
	if b := preview(`["frontdesk","leads"]`); !strings.Contains(b, `"console":"admin"`) || !strings.Contains(b, `"tools":true`) {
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
	if code, body := call("PUT", "/admin/api/users/"+user+"/roles", `{"roles":[]}`); code != 200 || !strings.Contains(body, `"roles":[]`) {
		t.Fatalf("clearing goes back to what groups and the default give: %d %s", code, body)
	}

	// Removing a role removes it from every group and person; the default cannot be removed.
	if code, _ := call("PUT", "/admin/api/role-default", `{"role":"frontdesk"}`); code != 200 {
		t.Fatalf("default: %d", code)
	}
	if code, _ := call("DELETE", "/admin/api/roles/frontdesk", ""); code != 409 {
		t.Fatalf("the default role is not deleted: %d", code)
	}
	if code, _ := call("PUT", "/admin/api/role-default", `{"role":""}`); code != 200 {
		t.Fatalf("no default: %d", code)
	}
	if code, _ := call("DELETE", "/admin/api/roles/frontdesk", ""); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if b := preview(`["frontdesk"]`); !strings.Contains(b, `"roles":[]`) {
		t.Fatalf("a removed role must be gone from groups: %s", b)
	}

	// Admins read, only owners change.
	m.setGroups("/org-admins")
	admin, _ := oidcLogin(t, f, m)
	if code, _ := ownerCall(t, f, admin, "GET", "/admin/api/roles", ""); code != 200 {
		t.Errorf("admin reads roles: %d", code)
	}
	if code, _ := ownerCall(t, f, admin, "PUT", "/admin/api/roles/x", `{}`); code != 403 {
		t.Errorf("admin must not change roles: %d", code)
	}
}

// Console access and tool access are separate answers: a person who only has a tool role signs in to the
// console without access to it, and still signs a tool in. A person with no role at all can do neither.
func TestConsoleAndToolAccessAreSeparate(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	f.explicitRoles = true
	if e := f.rt.Store.SetSetting(context.Background(), store.DefaultRoleKey, nil); e != nil {
		t.Fatal(e) // the fixture's read-only default would give the stranger a console
	}
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"engineering","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/admin/api/roles/engineer", `{"tool_set":"developer","policies":["engineering"]}`},
		{"PUT", "/admin/api/roles/tool-only", `{"tool_set":"reader"}`},
		{"PUT", "/admin/api/role-groups", `{"name":"ops","roles":["engineer"]}`},
		{"PUT", "/admin/api/role-groups", `{"name":"ai-user","roles":["tool-only"]}`},
	} {
		if code, body := ownerCall(t, f, owner, c.method, c.path, c.body); code != 200 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}

	// No role: the sign-in works but says there is no console, and a tool is refused.
	m.setSubject("stranger")
	m.setGroups("/nobody")
	browser, status := oidcLogin(t, f, m)
	if status != 200 {
		t.Fatalf("a person with no role is told so instead of being sent to the console: %d", status)
	}
	if code, body := me(t, f, browser); code != 200 || !strings.Contains(body, `"role":"none"`) {
		t.Fatalf("they may still ask who they are: %d %s", code, body)
	}
	if code, _ := ownerCall(t, f, browser, "GET", "/admin/api/requests", ""); code != 403 {
		t.Fatalf("no console API without a console role: %d", code)
	}
	device, user := startDevice(t, f)
	if body := approve(t, f, m, user); !strings.Contains(body, "Not allowed") {
		t.Fatalf("no role, no tools: %s", body)
	}
	if code, out := pollDevice(t, f, device); code != 400 || out["error"] != "access_denied" {
		t.Fatalf("poll: %d %v", code, out)
	}

	// A tool role and no policy: signs in, no console, no model.
	m.setSubject("tool-user")
	m.setGroups("/ai-user")
	device, user = startDevice(t, f)
	if body := approve(t, f, m, user); !strings.Contains(body, "Signed in") {
		t.Fatalf("a tool role: %s", body)
	}
	code, out := pollDevice(t, f, device)
	if code != 200 {
		t.Fatalf("exchange: %d %v", code, out)
	}
	token := out["access_token"].(string)
	var role string
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT role FROM users WHERE subject='tool-user'`).Scan(&role); e != nil || role != "none" {
		t.Fatalf("console role: %q, %v", role, e)
	}
	if code, _, _ := f.call("GET", "/admin/api/requests", token, "", false); code != 403 {
		t.Fatalf("a tool-only person must not reach the console API: %d", code)
	}
	if code, _, _ := f.call("POST", "/v1/chat/completions", token, chat("fast", false), false); code != 403 {
		t.Fatalf("no policy must mean no model: %d", code)
	}

	// A role with a tool set and a policy: the model works.
	m.setSubject("engineer")
	m.setGroups("/ops")
	device, user = startDevice(t, f)
	if body := approve(t, f, m, user); !strings.Contains(body, "Signed in") {
		t.Fatalf("an engineer: %s", body)
	}
	code, out = pollDevice(t, f, device)
	if code != 200 {
		t.Fatalf("exchange: %d %v", code, out)
	}
	if code, b, _ := f.call("POST", "/v1/chat/completions", out["access_token"].(string), chat("fast", false), false); code != 200 {
		t.Fatalf("model through the role's policy: %d %s", code, b)
	}
}

// The app asks /v1/client-config who it is working for: the answer carries the tool set of the person's roles,
// narrowing what the company already says. A key with no person behind it gets the company settings alone.
func TestClientConfigCarriesTheToolSet(t *testing.T) {
	m := newOIDCMock(t)
	f := deviceFixture(t, m)
	f.explicitRoles = true
	svc := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"engineering","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/admin/api/tool-sets/desk", `{"spec":{"tools":{"allow":["read_file","grep"],"deny":["shell"]},"rules":{"deny":["write(**/.env)"]},"mode":{"default":"plan","max":"default"},"limits":{"max_steps":20},"paths":["E:\\Projects\\services"],"network":{"hosts":["docs.internal.example"]},"instructions":"Be careful."}}`},
		{"PUT", "/admin/api/roles/desk", `{"tool_set":"desk","policies":["engineering"]}`},
		{"PUT", "/admin/api/role-groups", `{"name":"desk","roles":["desk"]}`},
		{"PUT", "/admin/api/settings", `{"client":{"max_mode":"accept-edits","max_steps":50,"instructions":"Company rule."}}`},
	} {
		if code, body := ownerCall(t, f, owner, c.method, c.path, c.body); code != 200 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	token := func(subject, group string) string {
		m.setSubject(subject)
		m.setGroups(group)
		device, user := startDevice(t, f)
		if body := approve(t, f, m, user); !strings.Contains(body, "Signed in") {
			t.Fatalf("%s: %s", subject, body)
		}
		code, out := pollDevice(t, f, device)
		if code != 200 {
			t.Fatalf("%s: %d %v", subject, code, out)
		}
		return out["access_token"].(string)
	}

	code, body, _ := f.call("GET", "/v1/client-config", token("desk-person", "/desk"), "", false)
	if code != 200 {
		t.Fatalf("client-config: %d %s", code, body)
	}
	var got struct {
		MaxMode   string   `json:"max_mode"`
		Default   string   `json:"default_mode"`
		MaxSteps  int      `json:"max_steps"`
		DenyRules []string `json:"deny_rules"`
		Text      string   `json:"instructions"`
		Paths     []string `json:"paths"`
		Hosts     []string `json:"network_hosts"`
		Tools     struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"tools"`
	}
	if e := json.Unmarshal(body, &got); e != nil {
		t.Fatal(e)
	}
	if strings.Join(got.Tools.Allow, ",") != "read_file,grep" || strings.Join(got.Tools.Deny, ",") != "shell" {
		t.Errorf("tools: %+v", got.Tools)
	}
	if len(got.Paths) != 1 || got.Paths[0] != `E:\Projects\services` {
		t.Errorf("the tool set's folders reach the app: %v", got.Paths)
	}
	if len(got.Hosts) != 1 || got.Hosts[0] != "docs.internal.example" {
		t.Errorf("the tool set's hosts reach the app: %v", got.Hosts)
	}
	if got.MaxMode != "default" || got.Default != "plan" || got.MaxSteps != 20 {
		t.Errorf("the tool set narrows the company's modes and steps: %+v", got)
	}
	if len(got.DenyRules) != 1 || got.DenyRules[0] != "write(**/.env)" || !strings.Contains(got.Text, "Company rule.") || !strings.Contains(got.Text, "Be careful.") {
		t.Errorf("rules and instructions add up: %+v", got)
	}

	// An API key has no person: the company settings alone, and every tool.
	code, body, _ = f.call("GET", "/v1/client-config", f.token, "", false)
	if code != 200 || !strings.Contains(string(body), `"tools":{"allow":[],"deny":[]}`) || !strings.Contains(string(body), `"max_mode":"accept-edits"`) {
		t.Fatalf("a key with no person: %d %s", code, body)
	}
}

func TestReadyMadeRolesAndToolSetsCanBeRemoved(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	f.explicitRoles = true
	m.setGroups("/org-owners")
	owner, _ := oidcLogin(t, f, m)
	call := func(method, path, body string) (int, string) { return ownerCall(t, f, owner, method, path, body) }

	// The tool set stays while a role uses it, so the role goes first.
	if code, _ := call("DELETE", "/admin/api/tool-sets/analyst", ""); code != 409 {
		t.Fatalf("a tool set a role uses must stay: %d", code)
	}
	if code, _ := call("DELETE", "/admin/api/roles/analyst", ""); code != 200 {
		t.Fatalf("remove a ready-made role: %d", code)
	}
	if code, _ := call("DELETE", "/admin/api/tool-sets/analyst", ""); code != 200 {
		t.Fatalf("remove a ready-made tool set: %d", code)
	}
	if _, body := call("GET", "/admin/api/roles", ""); strings.Contains(body, `"name":"analyst"`) {
		t.Fatalf("still listed: %s", body)
	}
	// Changing one is still refused.
	if code, _ := call("PUT", "/admin/api/tool-sets/reader", `{"description":"x","spec":{}}`); code != 409 {
		t.Fatalf("a ready-made tool set must not change: %d", code)
	}
}
