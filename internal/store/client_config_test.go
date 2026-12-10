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

func TestClientConfigCarriesTheSandboxTheToolSetRequires(t *testing.T) {
	if got := BuildClientConfig(companySettings(), 30, nil, nil); got.Sandbox != "off" || len(got.SandboxReadable) != 0 {
		t.Errorf("a key with no person asks for none: %+v", got)
	}
	var spec ToolSpec
	got := BuildClientConfig(companySettings(), 30, nil, &RoleAccess{Tools: true, Spec: spec})
	if got.Sandbox != "off" {
		t.Errorf("a tool set that says nothing asks for none: %q", got.Sandbox)
	}
	spec.Sandbox.Mode = "appcontainer"
	spec.Sandbox.Readable = []string{`C:\Tools`}
	got = BuildClientConfig(companySettings(), 30, nil, &RoleAccess{Tools: true, Spec: spec})
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), `"sandbox":"appcontainer"`) {
		t.Errorf("the mode is in the answer: %s", b)
	}
	if !slices.Equal(got.SandboxReadable, []string{`C:\Tools`}) {
		t.Errorf("the readable folders are in the answer: %v", got.SandboxReadable)
	}
}

func TestLeavingTheSandboxIsRefusedUnlessTheCompanyAllowsItAndAToolSetCanOnlyRefuseIt(t *testing.T) {
	s := companySettings()
	if got := BuildClientConfig(s, 30, nil, nil).SandboxOutside; got != "never" {
		t.Errorf("refused unless the company says otherwise: %q", got)
	}
	b, _ := json.Marshal(BuildClientConfig(s, 30, nil, nil))
	if !strings.Contains(string(b), `"sandbox_outside":"never"`) {
		t.Errorf("the answer says so, for apps that read it: %s", b)
	}
	s.Client.SandboxOutside = "ask"
	if got := BuildClientConfig(s, 30, nil, nil).SandboxOutside; got != "ask" {
		t.Errorf("the company's choice reaches a key with no person: %q", got)
	}
	var silent, refuses, asks ToolSpec
	refuses.Sandbox.Outside = "never"
	asks.Sandbox.Outside = "ask"
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: silent}).SandboxOutside; got != "ask" {
		t.Errorf("a tool set that says nothing keeps the company's: %q", got)
	}
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: refuses}).SandboxOutside; got != "never" {
		t.Errorf("a tool set can refuse it: %q", got)
	}
	s.Client.SandboxOutside = "never"
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: asks}).SandboxOutside; got != "never" {
		t.Errorf("a tool set cannot allow what the company refuses: %q", got)
	}
}

func TestClientConfigSandboxStartsFromTheCompanyAndOnlyGetsStricter(t *testing.T) {
	s := companySettings()
	if got := BuildClientConfig(s, 30, nil, nil).Sandbox; got != "off" {
		t.Errorf("nothing asks for one: %q", got)
	}
	s.Client.Sandbox = "low"
	if got := BuildClientConfig(s, 30, nil, nil).Sandbox; got != "low" {
		t.Errorf("the company's default reaches a key with no person: %q", got)
	}
	var weaker, stricter ToolSpec
	weaker.Sandbox.Mode = "off"
	stricter.Sandbox.Mode = "appcontainer"
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: weaker}).Sandbox; got != "low" {
		t.Errorf("a tool set cannot loosen the company's: %q", got)
	}
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: true, Spec: stricter}).Sandbox; got != "appcontainer" {
		t.Errorf("a tool set can tighten it: %q", got)
	}
	if got := BuildClientConfig(s, 30, nil, &RoleAccess{Tools: false}).Sandbox; got != "low" {
		t.Errorf("a person with no tool set still gets the company's: %q", got)
	}
}

func TestClientConfigCarriesCodexPolicyWhenOnlyModesAndStepLimitCannotConvert(t *testing.T) {
	s := companySettings()
	s.Client.DenyRules = nil
	got := BuildClientConfig(s, 30, []string{"fast"}, nil)
	if got.Codex == nil || got.CodexError != "" {
		t.Fatalf("codex = %+v, error = %q", got.Codex, got.CodexError)
	}
	if got.MaxSteps != 50 || got.DefaultMode != "accept-edits" {
		t.Errorf("legacy fields stay for older apps: %+v", got)
	}
}
