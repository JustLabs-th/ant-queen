package store

import (
	"slices"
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
	company, first, second, worker := base, base, base, base
	company.WritableRoots = []string{"/first", "/second", "/ungranted"}
	first.WritableRoots = []string{"/first", "/outside-company"}
	second.WritableRoots = []string{"/second", "/first"}
	worker.WritableRoots = []string{"/second", "/outside-company"}
	company.Instructions = "Company"
	first.Instructions = "First"
	second.Instructions = "Second"
	worker.Instructions = "Worker"
	second.Network.Enabled = false
	first.Commands.Rules = []CodexCommandRule{{Prefix: []string{"git", "push"}, Decision: "forbidden"}}
	second.Commands.Rules = []CodexCommandRule{{Prefix: []string{"npm", "install"}, Decision: "prompt"}}
	roles := []CodexPolicy{first, second}

	got, err := ResolveCodexPolicy(company, roles, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.WritableRoots, []string{"/first", "/second"}) || got.Network.Enabled ||
		got.Instructions != "Company\n\nFirst\n\nSecond" || len(got.Commands.Rules) != 2 {
		t.Fatalf("combined policy = %+v", got)
	}
	got, err = ResolveCodexPolicy(company, roles, &worker)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.WritableRoots, []string{"/second"}) || got.Instructions != "Company\n\nFirst\n\nSecond\n\nWorker" {
		t.Fatalf("worker policy = %+v", got)
	}
}

func TestResolveCodexPolicyRejectsMissingOrConflictingGrants(t *testing.T) {
	base := CodexPolicy{Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "never", WebSearch: "disabled"}
	other := base
	other.Approvals = "on-request"
	if _, err := ResolveCodexPolicy(base, nil, nil); err == nil {
		t.Fatal("expected missing role policy to be rejected")
	}
	if _, err := ResolveCodexPolicy(base, []CodexPolicy{base, other}, nil); err == nil {
		t.Fatal("expected conflicting role approvals to be rejected")
	}
	if _, err := ResolveCodexPolicy(base, []CodexPolicy{base}, &other); err == nil {
		t.Fatal("expected conflicting worker approvals to be rejected")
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
	access := RoleAccess{Tools: true, Roles: []string{"viewer", "developer"}}
	got := BuildClientConfig(settings, 30, nil, &access)
	if got.CodexPolicyError != nil || got.Codex == nil || got.Codex.Instructions != "Company\n\nRole" ||
		got.Codex.WebSearch != "cached" {
		t.Fatalf("published policy = %+v, error = %v", got.Codex, got.CodexPolicyError)
	}
	access.Roles = append(access.Roles, "new-role")
	got = BuildClientConfig(settings, 30, nil, &access)
	if got.Codex != nil || got.CodexPolicyError == nil {
		t.Fatalf("unpublished role must not fall back: %+v", got)
	}
}
