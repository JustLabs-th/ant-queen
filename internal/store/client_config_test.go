package store

import (
	"strings"
	"testing"
)

func companySettings() Settings {
	company := StarterCodexPolicy()
	company.WritableRoots = []string{"/srv/shared"}
	company.Instructions = "Company rule."
	builder := StarterCodexPolicy()
	builder.WritableRoots = []string{"/srv/shared"}
	return Settings{
		Client:       ClientSettings{DefaultModel: "fast", Notice: "Recorded."},
		DronesPolicy: &DronesPolicyRelease{Company: company, Roles: map[string]*CodexPolicy{"builder": &builder}},
	}
}

func TestClientConfigOffersTheDefaultModelOnlyIfThePersonMayUseIt(t *testing.T) {
	if got := BuildClientConfig(companySettings(), 30, []string{"fast"}, nil); got.DefaultModel != "fast" || got.Notice != "Recorded." {
		t.Errorf("company settings: %+v", got)
	}
	if got := BuildClientConfig(companySettings(), 30, []string{"other"}, nil); got.DefaultModel != "" {
		t.Errorf("default model: %q", got.DefaultModel)
	}
}

func TestClientConfigSettingsRetentionWinsOverTheOperators(t *testing.T) {
	if got := BuildClientConfig(companySettings(), 30, nil, nil); got.RetentionDays != 30 {
		t.Errorf("the operator's retention applies when the settings give none: %d", got.RetentionDays)
	}
	s := companySettings()
	s.RetentionDays = 7
	if got := BuildClientConfig(s, 30, nil, nil); got.RetentionDays != 7 {
		t.Errorf("retention: %d", got.RetentionDays)
	}
}

func TestClientConfigWithoutAPublishedPolicyHasNoCodexPolicy(t *testing.T) {
	s := companySettings()
	s.DronesPolicy = nil
	got := BuildClientConfig(s, 30, []string{"fast"}, &RoleAccess{Tools: true, ToolRoles: []string{"builder"}})
	if got.Codex != nil || !strings.Contains(got.CodexError, "No Drones policy is published") {
		t.Fatalf("codex = %+v, error = %q", got.Codex, got.CodexError)
	}
	if got.DefaultModel != "fast" {
		t.Errorf("the rest of the answer is still given: %+v", got)
	}
}

func TestClientConfigWithoutAPersonIsTheCompanysPolicy(t *testing.T) {
	got := BuildClientConfig(companySettings(), 30, nil, nil)
	if got.Codex == nil || got.Codex.Sandbox != "workspace-write" || got.Codex.Instructions != "Company rule." {
		t.Fatalf("codex = %+v, error = %q", got.Codex, got.CodexError)
	}
}

func TestClientConfigWithNoToolSetMayOnlyReadAndTalk(t *testing.T) {
	got := BuildClientConfig(companySettings(), 30, nil, &RoleAccess{ToolRoles: []string{}})
	p := got.Codex
	if p == nil || p.Sandbox != "read-only" || p.Commands.Enabled || p.Network.Enabled || len(p.WritableRoots) != 0 ||
		p.Instructions != "Company rule." {
		t.Fatalf("codex = %+v, error = %q", p, got.CodexError)
	}
}

func TestClientConfigGivesAToolRoleItsPublishedPolicy(t *testing.T) {
	got := BuildClientConfig(companySettings(), 30, nil, &RoleAccess{Tools: true, ToolRoles: []string{"builder"}})
	if got.Codex == nil || got.Codex.Sandbox != "workspace-write" || !got.Codex.Commands.Enabled ||
		len(got.Codex.WritableRoots) != 1 {
		t.Fatalf("codex = %+v, error = %q", got.Codex, got.CodexError)
	}
}
