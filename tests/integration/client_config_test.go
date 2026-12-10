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
		`{"client":{"deny_rules":["shell(curl *)"]}}`,
		`{"client":{"max_steps":40}}`,
		`{"client":{"notice":"` + strings.Repeat("x", 4001) + `"}}`,
	} {
		if status, b, _ := f.call("PUT", "/admin/api/settings", "", bad, true); status != 400 {
			t.Fatalf("%.80s accepted: %d %s", bad, status, b)
		}
	}
	if status, b, _ = f.call("GET", "/v1/client-config", "", "", false); status != 401 {
		t.Fatalf("anonymous client config: %d %s", status, b)
	}
	// Before an Owner publishes a Drones policy there is none to apply.
	if status, b, _ = f.call("GET", "/v1/client-config", f.token, "", false); status != 200 ||
		!strings.Contains(string(b), `"retention_days":30`) || !strings.Contains(string(b), `"capture_encryption":true`) ||
		!strings.Contains(string(b), "No Drones policy is published") || strings.Contains(string(b), `"codex":`) {
		t.Fatalf("defaults: %d %s", status, b)
	}

	settings := `{"client":{"default_model":"quality","deny_rules":[" mcp(github) ","mcp(github)",""],"notice":"Conversations are recorded."}}`
	if status, b, _ = f.call("PUT", "/admin/api/settings", "", settings, true); status != 200 || !strings.Contains(string(b), `"deny_rules":["mcp(github)"]`) {
		t.Fatalf("save client settings: %d %s", status, b)
	}
	publishDronesPolicy(t, f.rt.Store, workspacePolicy())
	var c store.ClientConfig
	status, b, _ = f.call("GET", "/v1/client-config", f.token, "", false)
	if status != 200 || json.Unmarshal(b, &c) != nil {
		t.Fatalf("%d %s", status, b)
	}
	if c.DefaultModel != "quality" || c.Notice != "Conversations are recorded." || c.CodexError != "" ||
		c.Codex == nil || c.Codex.Sandbox != "workspace-write" || c.Codex.Approvals != "on-request" {
		t.Fatalf("client config: %s", b)
	}
	for _, legacy := range []string{"max_mode", "deny_rules", "tools", "sandbox_outside", "paths"} {
		if strings.Contains(string(b), `"`+legacy+`"`) {
			t.Errorf("%s is no longer sent: %s", legacy, b)
		}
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

func TestDronesPolicyPageIsOwnerOnlyAndStartsFromTheStarterPolicy(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	const path = "/admin/api/settings/drones-policy-preview"
	if status, _, _ := f.call("GET", path, "", "", false); status != 401 {
		t.Fatalf("anonymous status = %d", status)
	}
	ctx := context.Background()
	if err := f.rt.Store.PutToolSet(ctx, store.ToolSet{Name: "preview-tools"}); err != nil {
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
	read := func() (result struct {
		Active      bool
		Unpublished []string
		Company     store.CodexPolicy
		Roles       []struct {
			Role   string
			Policy store.CodexPolicy
		}
	}) {
		t.Helper()
		status, body := ownerCall(t, f, owner, "GET", path, "")
		if status != 200 || json.Unmarshal([]byte(body), &result) != nil {
			t.Fatalf("page: %d %s", status, body)
		}
		return result
	}
	before := read()
	if before.Active || before.Company.Approvals != store.StarterCodexPolicy().Approvals || len(before.Unpublished) != 0 {
		t.Fatalf("before publishing: %+v", before)
	}

	published := workspacePolicy()
	published.Instructions = "Published."
	publishDronesPolicy(t, f.rt.Store, published)
	after := read()
	if !after.Active || after.Company.Instructions != "Published." {
		t.Fatalf("after publishing: %+v", after)
	}
	for _, row := range after.Roles {
		if row.Role == "preview-role" && row.Policy.Instructions != "Published." {
			t.Fatalf("the role shows its published policy: %+v", row)
		}
	}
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
	publishDronesPolicies(t, s, policy, nil)
}

// publishDronesPolicies publishes `company` and, for each role that gives tools, its policy in `roles` or else
// `company`.
func publishDronesPolicies(t *testing.T, s *store.Store, company store.CodexPolicy, roles map[string]store.CodexPolicy) {
	t.Helper()
	ctx := context.Background()
	published := map[string]store.CodexPolicy{"company": company}
	all, err := s.Roles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range all {
		if role.ToolSet == "" {
			continue
		}
		policy, ok := roles[role.Name]
		if !ok {
			policy = company
		}
		published["role:"+role.Name] = policy
	}
	for scope, policy := range published {
		if err := s.SaveDronesPolicyDraft(ctx, scope, policy, "qc", "qc"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConfirmDronesPolicyDraft(ctx, scope, policy, "qc", "qc"); err != nil {
			t.Fatal(err)
		}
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
