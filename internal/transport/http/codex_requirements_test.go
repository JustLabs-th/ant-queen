package httptransport

import (
	"strings"
	"testing"

	"ant-queen/internal/store"
)

func TestCodexRequirementsTOMLUsesCodexsMachineFileShape(t *testing.T) {
	got := codexRequirementsTOML(store.CodexRequirements{
		SandboxModes:     []string{"read-only", "workspace-write"},
		ApprovalPolicies: []string{"on-request"},
		WebSearchModes:   []string{"disabled"},
		PrefixRules: []store.CodexCommandRule{
			{Prefix: []string{"git", "push"}, Decision: "forbidden", Justification: `Use a "pull request".`},
			{Prefix: []string{"npm", "install"}, Decision: "prompt"},
		},
		Omitted: []string{"instructions: not a requirement"},
	})
	for _, want := range []string{
		"# Not here: instructions: not a requirement\n",
		"\nallowed_sandbox_modes = [\"read-only\", \"workspace-write\"]\n",
		"allowed_approval_policies = [\"on-request\"]\n",
		"allowed_web_search_modes = [\"disabled\"]\n",
		"\n[rules]\nprefix_rules = [\n" +
			`  { pattern = [{ token = "git" }, { token = "push" }], decision = "forbidden", justification = "Use a \"pull request\"." },` + "\n" +
			`  { pattern = [{ token = "npm" }, { token = "install" }], decision = "prompt" },` + "\n]\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestCodexRequirementsTOMLLeavesOutAnEmptyRulesTable(t *testing.T) {
	got := codexRequirementsTOML(store.CodexRequirements{SandboxModes: []string{"read-only"}, ApprovalPolicies: []string{"never"}, WebSearchModes: []string{"disabled"}})
	if strings.Contains(got, "[rules]") {
		t.Fatalf("Codex refuses an empty prefix_rules list:\n%s", got)
	}
}
