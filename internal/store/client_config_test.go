package store

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func companySettings() Settings {
	return Settings{
		RetentionDays: 0,
		Client: ClientSettings{
			DefaultModel: "fast", DefaultMode: "accept-edits", MaxMode: "auto", MaxSteps: 50,
			DenyRules: []string{"read(**/.env)"}, Instructions: "Company rule.", Notice: "Recorded.",
		},
	}
}

func TestClientConfigWithoutAPersonIsTheCompanySettingsAlone(t *testing.T) {
	got := BuildClientConfig(companySettings(), 30, []string{"fast"}, nil)
	if got.DefaultModel != "fast" || got.MaxMode != "auto" || got.MaxSteps != 50 || got.Instructions != "Company rule." {
		t.Errorf("company settings: %+v", got)
	}
	if got.RetentionDays != 30 {
		t.Errorf("the operator's retention applies when the settings give none: %d", got.RetentionDays)
	}
	b, _ := json.Marshal(got)
	for _, want := range []string{`"tools":{"allow":[],"deny":[]}`, `"paths":[]`, `"network_hosts":[]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
}

func TestClientConfigOffersTheDefaultModelOnlyIfThePersonMayUseIt(t *testing.T) {
	if got := BuildClientConfig(companySettings(), 30, []string{"other"}, nil); got.DefaultModel != "" {
		t.Errorf("default model: %q", got.DefaultModel)
	}
}

func TestClientConfigSettingsRetentionWinsOverTheOperators(t *testing.T) {
	s := companySettings()
	s.RetentionDays = 7
	if got := BuildClientConfig(s, 30, nil, nil); got.RetentionDays != 7 {
		t.Errorf("retention: %d", got.RetentionDays)
	}
}

func TestClientConfigWithNoToolSetMeansNoTools(t *testing.T) {
	got := BuildClientConfig(companySettings(), 30, []string{"fast"}, &RoleAccess{Tools: false})
	if !slices.Equal(got.Tools.Deny, []string{"*"}) || len(got.Tools.Allow) != 0 {
		t.Errorf("tools: %+v", got.Tools)
	}
	if got.MaxSteps != 50 || got.Instructions != "Company rule." {
		t.Errorf("the company settings still apply: %+v", got)
	}
}

func TestClientConfigNarrowsWhatTheCompanySaysWithTheToolSet(t *testing.T) {
	var spec ToolSpec
	spec.Tools.Allow = []string{"read_file", "grep"}
	spec.Tools.Deny = []string{"shell"}
	spec.Rules.Deny = []string{"write(**/.env)"}
	spec.Paths = []string{`E:\Projects\services`}
	spec.Network.Hosts = []string{"docs.internal.example"}
	spec.Mode.Default, spec.Mode.Max = "plan", "default"
	spec.Limits.MaxSteps = 20
	spec.Instructions = "Be careful."
	got := BuildClientConfig(companySettings(), 30, []string{"fast"}, &RoleAccess{Tools: true, Spec: spec})

	if !slices.Equal(got.Tools.Allow, []string{"read_file", "grep"}) || !slices.Equal(got.Tools.Deny, []string{"shell"}) {
		t.Errorf("tools: %+v", got.Tools)
	}
	if !slices.Equal(got.Paths, []string{`E:\Projects\services`}) || !slices.Equal(got.NetworkHosts, []string{"docs.internal.example"}) {
		t.Errorf("folders and hosts: %v %v", got.Paths, got.NetworkHosts)
	}
	if !slices.Equal(got.DenyRules, []string{"read(**/.env)", "write(**/.env)"}) {
		t.Errorf("deny rules add up: %v", got.DenyRules)
	}
	if got.DefaultMode != "plan" || got.MaxMode != "default" {
		t.Errorf("the stricter modes: %s %s", got.DefaultMode, got.MaxMode)
	}
	if got.MaxSteps != 20 {
		t.Errorf("the smaller step limit: %d", got.MaxSteps)
	}
	if got.Instructions != "Company rule.\nBe careful." {
		t.Errorf("instructions follow the company's: %q", got.Instructions)
	}
}

func TestClientConfigDoesNotRaiseALimitTheToolSetLeavesOpen(t *testing.T) {
	s := companySettings()
	s.Client.MaxSteps = 0 // the company sets none
	var spec ToolSpec
	spec.Limits.MaxSteps = 20
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: spec}); got.MaxSteps != 20 {
		t.Errorf("a tool set's limit applies when the company has none: %d", got.MaxSteps)
	}
	spec.Limits.MaxSteps = 100
	if got := BuildClientConfig(companySettings(), 30, nil, &RoleAccess{Tools: true, Spec: spec}); got.MaxSteps != 50 {
		t.Errorf("a larger limit never loosens the company's: %d", got.MaxSteps)
	}
}

func TestClientConfigDoesNotChangeTheSettingsItWasGiven(t *testing.T) {
	s := companySettings()
	var spec ToolSpec
	spec.Rules.Deny = []string{"write(**/.env)"}
	BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: spec})
	if !slices.Equal(s.Client.DenyRules, []string{"read(**/.env)"}) {
		t.Errorf("the cached settings were changed: %v", s.Client.DenyRules)
	}
}
