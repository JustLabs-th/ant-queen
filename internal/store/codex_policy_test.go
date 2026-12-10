package store

import (
	"slices"
	"strings"
	"testing"
)

func TestRestrictCodexPolicy(t *testing.T) {
	ceiling := CodexPolicy{
		Version: 1, Sandbox: "workspace-write", Approvals: "never", WebSearch: "disabled",
		WritableRoots: []string{"/shared", "/company"},
		Commands: CodexCommandPolicy{Enabled: true, Rules: []CodexCommandRule{
			{Prefix: []string{"git", "push"}, Decision: "forbidden"},
		}},
		Instructions: "Company",
	}
	grant := CodexPolicy{
		Version: 1, Sandbox: "workspace-write", Approvals: "never", WebSearch: "cached",
		WritableRoots: []string{"/shared", "/role"}, Network: CodexNetworkPolicy{Enabled: true},
		Instructions: "Role",
	}
	got, err := RestrictCodexPolicy(ceiling, grant)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.WritableRoots, []string{"/shared"}) || got.Network.Enabled || got.Commands.Enabled ||
		got.WebSearch != "disabled" || got.Instructions != "Company\n\nRole" || len(got.Commands.Rules) != 1 {
		t.Fatalf("effective policy = %+v", got)
	}
	got.Commands.Rules[0].Prefix[0] = "changed"
	if ceiling.Commands.Rules[0].Prefix[0] != "git" {
		t.Fatal("result aliases the ceiling rule")
	}
	grant.Sandbox = "read-only"
	got, err = RestrictCodexPolicy(ceiling, grant)
	if err != nil || got.Sandbox != "read-only" || len(got.WritableRoots) != 0 {
		t.Fatalf("read-only policy = %+v, error = %v", got, err)
	}
}

func TestRestrictCodexPolicyRejectsUnresolvedApprovals(t *testing.T) {
	ceiling := CodexPolicy{Version: 1, Sandbox: "workspace-write", Approvals: "never", WebSearch: "disabled"}
	grant := ceiling
	grant.Approvals = "on-request"
	if _, err := RestrictCodexPolicy(ceiling, grant); err == nil {
		t.Fatal("expected conflicting approvals to be rejected")
	}
}

func TestResolveCodexPolicyCombinesRolesBeforeApplyingCeilings(t *testing.T) {
	base := CodexPolicy{
		Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "never",
		WebSearch: "cached", Network: CodexNetworkPolicy{Enabled: true},
		Commands: CodexCommandPolicy{Enabled: true},
	}
	company, first, second := base, base, base
	company.WritableRoots = []string{"/first", "/second", "/ungranted"}
	first.WritableRoots = []string{"/first", "/outside-company"}
	second.WritableRoots = []string{"/second", "/first"}
	company.Instructions = "Company"
	first.Instructions = "First"
	second.Instructions = "Second"
	second.Network.Enabled = false
	first.Commands.Rules = []CodexCommandRule{{Prefix: []string{"git", "push"}, Decision: "forbidden"}}
	second.Commands.Rules = []CodexCommandRule{{Prefix: []string{"npm", "install"}, Decision: "prompt"}}
	roles := []CodexPolicy{first, second}

	got, err := ResolveCodexPolicy(company, roles)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.WritableRoots, []string{"/first", "/second"}) || got.Network.Enabled ||
		got.Instructions != "Company\n\nFirst\n\nSecond" || len(got.Commands.Rules) != 2 {
		t.Fatalf("combined policy = %+v", got)
	}
}

func TestResolveCodexPolicyRejectsMissingOrConflictingGrants(t *testing.T) {
	base := CodexPolicy{Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "never", WebSearch: "disabled"}
	other := base
	other.Approvals = "on-request"
	if _, err := ResolveCodexPolicy(base, nil); err == nil {
		t.Fatal("expected missing role policy to be rejected")
	}
	if _, err := ResolveCodexPolicy(base, []CodexPolicy{base, other}); err == nil {
		t.Fatal("expected conflicting role approvals to be rejected")
	}
}

func TestPublishedDronesPolicyResolvesRoleGrants(t *testing.T) {
	company := CodexPolicy{Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "never",
		WebSearch: "indexed", Instructions: "Company"}
	grant := company
	grant.WebSearch = "cached"
	grant.Instructions = "Role"
	settings := Settings{DronesPolicy: &DronesPolicyRelease{
		Company: company, Roles: map[string]*CodexPolicy{"developer": &grant, "viewer": nil},
	}}
	access := RoleAccess{Tools: true, Roles: []string{"viewer", "developer"}, ToolRoles: []string{"developer"}}
	got := BuildClientConfig(settings, 30, nil, &access)
	if got.CodexError != "" || got.Codex == nil || got.Codex.Instructions != "Company\n\nRole" ||
		got.Codex.WebSearch != "cached" {
		t.Fatalf("published policy = %+v, error = %q", got.Codex, got.CodexError)
	}
	access.Roles = append(access.Roles, "new-role")
	access.ToolRoles = append(access.ToolRoles, "new-role")
	settings.Client.DefaultModel = "quality"
	got = BuildClientConfig(settings, 30, []string{"quality"}, &access)
	if got.Codex != nil || !strings.Contains(got.CodexError, `"new-role"`) {
		t.Fatalf("unpublished role must not fall back: %+v", got)
	}
	if got.DefaultModel != "quality" {
		t.Fatalf("an unresolved policy must not take away the rest of the config: %+v", got)
	}
}

func TestPublishedDronesPolicyIgnoresRolesThatNoLongerGiveTools(t *testing.T) {
	company := CodexPolicy{Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "never",
		WebSearch: "disabled", Network: CodexNetworkPolicy{Enabled: true}}
	developer := company
	developer.Network.Enabled = false
	ops := company
	ops.WritableRoots = []string{"/ops"}
	release := DronesPolicyRelease{Company: company, Roles: map[string]*CodexPolicy{"developer": &developer, "ops": &ops}}
	// ops had a tool set when the release was published; it has none now.
	access := RoleAccess{Tools: true, Roles: []string{"developer", "ops"}, ToolRoles: []string{"developer"}}
	got, err := release.resolve(&access)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.WritableRoots) != 0 {
		t.Fatalf("a role without a tool set still granted %v", got.WritableRoots)
	}
	if missing := release.Unpublished([]string{"developer", "viewer"}); !slices.Equal(missing, []string{"viewer"}) {
		t.Fatalf("unpublished = %v", missing)
	}
}

func TestTheSameCommandRuleFromTheCompanyAndARoleIsKeptOnce(t *testing.T) {
	push := CodexCommandRule{Prefix: []string{"git", "push"}, Decision: "forbidden", Justification: "Use a pull request."}
	company := StarterCodexPolicy()
	company.Commands.Rules = []CodexCommandRule{push}
	role := StarterCodexPolicy()
	role.Commands.Rules = []CodexCommandRule{push, {Prefix: []string{"git", "push"}, Decision: "prompt"}}
	got, err := RestrictCodexPolicy(company, role)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Commands.Rules) != 2 || got.Commands.Rules[1].Decision != "prompt" {
		t.Fatalf("rules = %+v", got.Commands.Rules)
	}
}
