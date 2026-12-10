package integration

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"ant-queen/internal/store"
)

// Ant Code reads model capabilities from /v1/models and company settings from
// /v1/client-config; an Owner sets both in the Admin UI.
func TestClientConfigAndModelCapabilities(t *testing.T) {
	f := newFixture(t, nil)

	// Capabilities on an alias: invalid client defaults are refused, valid ones published.
	base := `"provider":"openai","model":"mock-openai","max_input_tokens":10000,"max_output_tokens":1000,"input_usd_per_million":1,"output_usd_per_million":2`
	for _, bad := range []string{`"default_max_tokens":2000`, `"thinking_budget":1000`, `"thinking":false,"thinking_budget":100`} {
		if status, b, _ := f.call("PUT", "/admin/api/models/fast", "", "{"+base+","+bad+"}", true); status != 400 {
			t.Fatalf("%s accepted: %d %s", bad, status, b)
		}
	}
	if status, b, _ := f.call("PUT", "/admin/api/models/fast", "", "{"+base+`,"images":false,"pdf":true,"thinking":true,"thinking_budget":500,"default_max_tokens":800}`, true); status != 200 {
		t.Fatalf("save alias: %d %s", status, b)
	}
	status, b, _ := f.call("GET", "/v1/models", f.token, "", false)
	if status != 200 {
		t.Fatalf("%d %s", status, b)
	}
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if e := json.Unmarshal(b, &list); e != nil {
		t.Fatal(e)
	}
	for _, m := range list.Data {
		switch m["id"] {
		case "fast":
			if m["images"] != false || m["pdf"] != true || m["thinking"] != true || m["thinking_budget"] != 500.0 || m["default_max_tokens"] != 800.0 || m["context_window"] != 10000.0 {
				t.Fatalf("fast: %v", m)
			}
		case "quality":
			for _, k := range []string{"images", "pdf", "thinking", "thinking_budget", "default_max_tokens"} {
				if _, ok := m[k]; ok {
					t.Fatalf("quality states %s without being told: %v", k, m)
				}
			}
		}
	}

	// Client settings: validated, then served to the key's holder.
	for _, bad := range []string{
		`{"client":{"default_model":"nope"}}`,
		`{"client":{"default_mode":"yolo"}}`,
		`{"client":{"default_mode":"auto","max_mode":"default"}}`,
		`{"client":{"max_steps":5000}}`,
		`{"client":{"deny_rules":["rm -rf"]}}`,
		`{"client":{"notice":"` + strings.Repeat("x", 4001) + `"}}`,
	} {
		if status, b, _ := f.call("PUT", "/admin/api/settings", "", bad, true); status != 400 {
			t.Fatalf("%.80s accepted: %d %s", bad, status, b)
		}
	}
	if status, b, _ = f.call("GET", "/v1/client-config", "", "", false); status != 401 {
		t.Fatalf("anonymous client config: %d %s", status, b)
	}
	if status, b, _ = f.call("GET", "/v1/client-config", f.token, "", false); status != 200 || !strings.Contains(string(b), `"deny_rules":[]`) || !strings.Contains(string(b), `"retention_days":30`) || !strings.Contains(string(b), `"capture_encryption":true`) {
		t.Fatalf("defaults: %d %s", status, b)
	}
	var defaults store.ClientConfig
	if err := json.Unmarshal(b, &defaults); err != nil {
		t.Fatal(err)
	}
	if p := defaults.Codex; p == nil || p.Version != store.CodexPolicyVersion ||
		p.Sandbox != "workspace-write" || p.Approvals != "never" || p.Network.Enabled ||
		!p.Commands.Enabled || p.WebSearch != "disabled" {
		t.Fatalf("default Codex policy: %+v", p)
	}

	settings := `{"client":{"default_model":"quality","default_mode":"default","max_mode":"accept-edits","max_steps":40,"deny_rules":[" read(**/.env) ","shell(curl *)","read(**/.env)",""],"instructions":" Follow the house style. ","notice":"Conversations are recorded."}}`
	if status, b, _ = f.call("PUT", "/admin/api/settings", "", settings, true); status != 200 || !strings.Contains(string(b), `"deny_rules":["read(**/.env)","shell(curl *)"]`) {
		t.Fatalf("save client settings: %d %s", status, b)
	}
	var c map[string]any
	status, b, _ = f.call("GET", "/v1/client-config", f.token, "", false)
	if status != 200 || json.Unmarshal(b, &c) != nil {
		t.Fatalf("%d %s", status, b)
	}
	if c["default_model"] != "quality" || c["default_mode"] != "default" || c["max_mode"] != "accept-edits" || c["max_steps"] != 40.0 || c["instructions"] != "Follow the house style." || c["notice"] != "Conversations are recorded." {
		t.Fatalf("client config: %v", c)
	}

	if _, exists := c["codex"]; exists {
		t.Fatalf("lossy policy preview was published: %v", c["codex"])
	}

	// A key that may not use the default model is not pointed at it.
	_, other, e := f.rt.Store.CreateKey(context.Background(), store.Key{Name: "fast-only", Models: []string{"fast"}, RPM: 10, Concurrency: 1})
	if e != nil {
		t.Fatal(e)
	}
	if status, b, _ = f.call("GET", "/v1/client-config", other, "", false); status != 200 || !strings.Contains(string(b), `"default_model":""`) {
		t.Fatalf("fast-only key: %d %s", status, b)
	}
	var audited int
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action='settings.client'`).Scan(&audited); e != nil || audited != 1 {
		t.Fatalf("audit rows %d %v", audited, e)
	}
}

func TestDronesPolicyPreviewRequiresOwnerAndReportsRoleRestrictions(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	const path = "/admin/api/settings/drones-policy-preview"
	if status, _, _ := f.call("GET", path, "", "", false); status != 401 {
		t.Fatalf("anonymous status = %d", status)
	}

	var spec store.ToolSpec
	spec.Limits.ShellTimeoutSeconds = 30
	ctx := context.Background()
	if err := f.rt.Store.PutToolSet(ctx, store.ToolSet{Name: "preview-tools", Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if err := f.rt.Store.PutRole(ctx, store.Role{Name: "preview-role", ToolSet: "preview-tools", Console: "none"}); err != nil {
		t.Fatal(err)
	}
	adminToken := m.sign(t, map[string]any{"sub": "preview-admin", "azp": "ai-service"})
	if code, _, _ := f.call("GET", path, adminToken, "", false); code != 403 {
		t.Fatalf("non-owner status = %d", code)
	}
	m.setGroups("/org-owners")
	owner, login := oidcLogin(t, f, m)
	if login != 303 {
		t.Fatalf("owner login = %d", login)
	}
	status, body := ownerCall(t, f, owner, "GET", path, "")
	if status != 200 {
		t.Fatalf("preview: %d %s", status, body)
	}
	var result struct {
		Company store.CodexPolicyMigration
		Roles   []struct {
			Role    string
			Preview store.CodexPolicyMigration
		}
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	if result.Company.Policy.Version != store.CodexPolicyVersion {
		t.Fatalf("company policy = %+v", result.Company)
	}
	for _, row := range result.Roles {
		if row.Role == "preview-role" {
			if !slices.Contains(row.Preview.Unmapped, "limits.shell_timeout_seconds") {
				t.Fatalf("role preview = %+v", row.Preview)
			}
			return
		}
	}
	t.Fatal("role missing from preview")
}

func TestCodexRequirementsExportIsOwnerOnlyAndFollowsThePublishedPolicy(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	const path = "/admin/api/settings/codex-requirements"
	if status, _, _ := f.call("GET", path, "", "", false); status != 401 {
		t.Fatalf("anonymous status = %d", status)
	}
	if code, _, _ := f.call("GET", path, m.sign(t, map[string]any{"sub": "requirements-admin", "azp": "ai-service"}), "", false); code != 403 {
		t.Fatalf("non-owner status = %d", code)
	}
	m.setGroups("/org-owners")
	owner, login := oidcLogin(t, f, m)
	if login != 303 {
		t.Fatalf("owner login = %d", login)
	}
	if status, body := ownerCall(t, f, owner, "GET", path, ""); status != 409 || !strings.Contains(body, "Publish one on Drones Policy") {
		t.Fatalf("before publishing: %d %s", status, body)
	}

	policy := store.CodexPolicy{
		Version: store.CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "on-request", WebSearch: "cached",
		WritableRoots: []string{}, Commands: store.CodexCommandPolicy{Enabled: true, Rules: []store.CodexCommandRule{
			{Prefix: []string{"git", "push"}, Decision: "forbidden", Justification: "Push through a pull request."},
			{Prefix: []string{"git", "status"}, Decision: "allow"},
		}},
	}
	publishDronesPolicy(t, f.rt.Store, policy)

	status, body := ownerCall(t, f, owner, "GET", path, "")
	if status != 200 {
		t.Fatalf("export: %d %s", status, body)
	}
	var result struct {
		Requirements store.CodexRequirements
		TOML         string
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	r := result.Requirements
	if !slices.Equal(r.SandboxModes, []string{"read-only", "workspace-write"}) || !slices.Equal(r.ApprovalPolicies, []string{"on-request"}) ||
		!slices.Equal(r.WebSearchModes, []string{"disabled", "cached"}) || len(r.PrefixRules) != 1 {
		t.Fatalf("requirements = %+v", r)
	}
	if !strings.Contains(result.TOML, `{ pattern = [{ token = "git" }, { token = "push" }], decision = "forbidden"`) ||
		strings.Contains(result.TOML, `token = "status"`) || strings.Contains(result.TOML, `command rules: they bind`) {
		t.Fatalf("toml:\n%s", result.TOML)
	}
}

// publishDronesPolicy reviews and publishes `policy` for the company and every role that gives tools, as an Owner
// would on Drones Policy.
func publishDronesPolicy(t *testing.T, s *store.Store, policy store.CodexPolicy) {
	t.Helper()
	ctx := context.Background()
	scopes := []string{"company"}
	roles, err := s.Roles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range roles {
		if role.ToolSet != "" {
			scopes = append(scopes, "role:"+role.Name)
		}
	}
	published := map[string]store.CodexPolicy{}
	for _, scope := range scopes {
		if err := s.SaveDronesPolicyDraft(ctx, scope, policy, "qc", "qc"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConfirmDronesPolicyDraft(ctx, scope, policy, "qc", "qc"); err != nil {
			t.Fatal(err)
		}
		published[scope] = policy
	}
	if err := s.PublishDronesPolicy(ctx, published, "Fixture", "qc", "qc"); err != nil {
		t.Fatal(err)
	}
}

// workspacePolicy is a plain Drones policy that lets people work in their project and asks before leaving the sandbox.
func workspacePolicy() store.CodexPolicy {
	return store.CodexPolicy{
		Version: store.CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "on-request", WebSearch: "disabled",
		WritableRoots: []string{}, Commands: store.CodexCommandPolicy{Enabled: true, Rules: []store.CodexCommandRule{}},
	}
}
