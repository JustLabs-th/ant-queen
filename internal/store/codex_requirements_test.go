package store

import (
	"slices"
	"strings"
	"testing"
)

func requirementsRelease() DronesPolicyRelease {
	company := CodexPolicy{
		Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "on-request", WebSearch: "indexed",
		Commands: CodexCommandPolicy{Enabled: true, Rules: []CodexCommandRule{
			{Prefix: []string{"git", "push"}, Decision: "forbidden", Justification: "Push through a pull request."},
			{Prefix: []string{"npm", "install"}, Decision: "prompt"},
			{Prefix: []string{"git", "status"}, Decision: "allow"},
		}},
	}
	reader := company
	reader.Sandbox = "read-only"
	reader.WebSearch = "disabled"
	reader.Commands.Rules = []CodexCommandRule{{Prefix: []string{"rm"}, Decision: "forbidden"}}
	builder := company
	builder.WebSearch = "cached"
	builder.Commands.Rules = company.Commands.Rules // the company's own rules, already on the machine
	return DronesPolicyRelease{Company: company, Roles: map[string]*CodexPolicy{"reader": &reader, "builder": &builder}}
}

func TestCodexRequirementsAllowEveryEffectivePolicyAndNothingLooser(t *testing.T) {
	got, err := CodexRequirementsFor(requirementsRelease(), []string{"reader", "builder"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.SandboxModes, []string{"read-only", "workspace-write"}) ||
		!slices.Equal(got.ApprovalPolicies, []string{"on-request"}) ||
		!slices.Equal(got.WebSearchModes, []string{"disabled", "cached", "indexed"}) {
		t.Fatalf("requirements = %+v", got)
	}
	if len(got.PrefixRules) != 2 || got.PrefixRules[0].Decision != "forbidden" || got.PrefixRules[1].Decision != "prompt" {
		t.Fatalf("only the company's forbid and prompt rules belong on the machine: %+v", got.PrefixRules)
	}
	for _, omitted := range []string{`allow rule ["git" "status"]: requirements may only forbid or prompt`,
		`role "reader" command rules: they bind only that role's people, so Drones sets them at launch`} {
		if !slices.Contains(got.Omitted, omitted) {
			t.Errorf("omitted %q missing from %v", omitted, got.Omitted)
		}
	}
	if slices.ContainsFunc(got.Omitted, func(line string) bool { return strings.Contains(line, `"builder"`) }) {
		t.Errorf("builder only repeats the company's rules, so nothing of it is omitted: %v", got.Omitted)
	}
}

func TestCodexRequirementsFollowTheCompanyCeiling(t *testing.T) {
	release := requirementsRelease()
	release.Company.Sandbox = "read-only"
	release.Company.WebSearch = "disabled"
	got, err := CodexRequirementsFor(release, []string{"builder"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.SandboxModes, []string{"read-only"}) || !slices.Equal(got.WebSearchModes, []string{"disabled"}) {
		t.Fatalf("a role cannot widen the machine past the company: %+v", got)
	}
}

func TestCodexRequirementsIgnoreRolesThatNoLongerGiveTools(t *testing.T) {
	release := requirementsRelease()
	release.Company.WebSearch = "live"
	release.Roles["builder"].WebSearch = "live"
	got, err := CodexRequirementsFor(release, []string{"reader", "gone"})
	if err != nil {
		t.Fatal(err)
	}
	// The company itself allows live search, so live stays; builder's workspace sandbox is the company's too.
	if !slices.Equal(got.WebSearchModes, []string{"disabled", "cached", "indexed", "live"}) {
		t.Fatalf("requirements = %+v", got)
	}
	release.Company.Sandbox = "read-only"
	got, err = CodexRequirementsFor(release, []string{"reader"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.SandboxModes, []string{"read-only"}) {
		t.Fatalf("builder no longer gives tools and must not widen the sandbox: %+v", got.SandboxModes)
	}
}
