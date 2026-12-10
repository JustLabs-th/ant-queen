package store

import (
	"fmt"
	"slices"
)

// CodexRequirements is the part of the published Drones policy that Codex itself can enforce on a machine, through
// the machine-level requirements.toml IT deploys (docs/codex-policy.md, section 6, tier 2). It allows every
// effective policy the release gives anyone, and nothing looser, so the machine refuses what Queen would never send
// even when Codex is started by hand.
type CodexRequirements struct {
	SandboxModes     []string           `json:"allowed_sandbox_modes"`
	ApprovalPolicies []string           `json:"allowed_approval_policies"`
	WebSearchModes   []string           `json:"allowed_web_search_modes"`
	PrefixRules      []CodexCommandRule `json:"prefix_rules"`
	// Omitted says what of the release a machine file cannot hold, for the Owner and IT to read.
	Omitted []string `json:"omitted"`
}

// CodexRequirementsFor builds the machine requirements from a release. toolRoles are the roles that give a tool set
// now (RoleAccess.ToolRoles across every role); a role in the release that no longer gives tools grants nothing and
// does not widen the machine file.
func CodexRequirementsFor(release DronesPolicyRelease, toolRoles []string) (CodexRequirements, error) {
	if err := release.Company.validate(); err != nil {
		return CodexRequirements{}, fmt.Errorf("company Codex policy: %w", err)
	}
	effective := []CodexPolicy{release.Company}
	for _, name := range toolRoles {
		role := release.Roles[name]
		if role == nil {
			continue // its people get codex_error, not a policy
		}
		policy, err := RestrictCodexPolicy(release.Company, *role)
		if err != nil {
			return CodexRequirements{}, fmt.Errorf("role %q: %w", name, err)
		}
		effective = append(effective, policy)
	}

	out := CodexRequirements{
		SandboxModes:     []string{"read-only"},
		ApprovalPolicies: []string{},
		PrefixRules:      []CodexCommandRule{},
		Omitted: []string{
			"writable_roots, network and commands.enabled: Codex requirements cannot hold them; Drones sets them at launch",
			"instructions: not a requirement",
		},
	}
	loosestSearch := 0
	for _, policy := range effective {
		if policy.Sandbox == "workspace-write" && !slices.Contains(out.SandboxModes, "workspace-write") {
			out.SandboxModes = append(out.SandboxModes, "workspace-write")
		}
		if !slices.Contains(out.ApprovalPolicies, policy.Approvals) {
			out.ApprovalPolicies = append(out.ApprovalPolicies, policy.Approvals)
		}
		loosestSearch = max(loosestSearch, slices.Index(codexWebSearchModes, policy.WebSearch))
	}
	out.WebSearchModes = slices.Clone(codexWebSearchModes[:loosestSearch+1])

	// Only the company's rules reach every person; a role's rules would bind people outside that role.
	for _, rule := range release.Company.Commands.Rules {
		if rule.Decision == "allow" {
			// Codex refuses "allow" in requirements: they merge with other config and the most restrictive wins.
			out.Omitted = append(out.Omitted, fmt.Sprintf("allow rule %q: requirements may only forbid or prompt", rule.Prefix))
			continue
		}
		rule.Prefix = slices.Clone(rule.Prefix)
		out.PrefixRules = append(out.PrefixRules, rule)
	}
	ownRule := func(rule CodexCommandRule) bool {
		return !slices.ContainsFunc(release.Company.Commands.Rules, func(company CodexCommandRule) bool {
			return slices.Equal(company.Prefix, rule.Prefix) && company.Decision == rule.Decision
		})
	}
	for _, name := range toolRoles {
		if role := release.Roles[name]; role != nil && slices.ContainsFunc(role.Commands.Rules, ownRule) {
			out.Omitted = append(out.Omitted, fmt.Sprintf("role %q command rules: they bind only that role's people, so Drones sets them at launch", name))
		}
	}
	return out, nil
}
