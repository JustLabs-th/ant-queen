package store

import (
	"fmt"
	"slices"
	"strings"
)

const CodexPolicyVersion = 1

// Codex's web search modes from the strictest to the loosest; Codex's WebSearchMode::restrict_to uses this order.
var codexWebSearchModes = []string{"disabled", "cached", "indexed", "live"}

// CodexPolicy represents the effective limits expressed in Codex terminology.
type CodexPolicy struct {
	Version       int                `json:"version"`
	Sandbox       string             `json:"sandbox"`
	Approvals     string             `json:"approvals"`
	WritableRoots []string           `json:"writable_roots"`
	Network       CodexNetworkPolicy `json:"network"`
	Commands      CodexCommandPolicy `json:"commands"`
	WebSearch     string             `json:"web_search"`
	Instructions  string             `json:"instructions"`
}

// StarterCodexPolicy is where an Owner's first draft starts, before any release: work in the project, ask before
// a command leaves the sandbox, no network for commands, no web search.
func StarterCodexPolicy() CodexPolicy {
	return CodexPolicy{
		Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "on-request", WritableRoots: []string{},
		Commands: CodexCommandPolicy{Enabled: true, Rules: []CodexCommandRule{}}, WebSearch: "disabled",
	}
}

type CodexNetworkPolicy struct {
	Enabled bool `json:"enabled"`
}

type CodexCommandPolicy struct {
	Enabled bool               `json:"enabled"`
	Rules   []CodexCommandRule `json:"rules"`
}

type CodexCommandRule struct {
	Prefix        []string `json:"prefix"`
	Decision      string   `json:"decision"`
	Justification string   `json:"justification,omitempty"`
}

// ResolveCodexPolicy combines role grants in their supplied order and applies the company ceiling. A worker's own
// ceiling (Step 7) is one more RestrictCodexPolicy on the result.
func ResolveCodexPolicy(company CodexPolicy, roles []CodexPolicy) (CodexPolicy, error) {
	if len(roles) == 0 {
		return CodexPolicy{}, fmt.Errorf("no Codex policy grants for this account")
	}
	grant := roles[0]
	if err := grant.validate(); err != nil {
		return CodexPolicy{}, fmt.Errorf("Codex role 1: %w", err)
	}
	for i, role := range roles[1:] {
		if err := role.validate(); err != nil {
			return CodexPolicy{}, fmt.Errorf("Codex role %d: %w", i+2, err)
		}
		var err error
		grant, err = combineCodexPolicy(grant, role, true)
		if err != nil {
			return CodexPolicy{}, fmt.Errorf("Codex role %d: %w", i+2, err)
		}
	}
	effective, err := RestrictCodexPolicy(company, grant)
	if err != nil {
		return CodexPolicy{}, fmt.Errorf("company Codex policy: %w", err)
	}
	return effective, nil
}

// RestrictCodexPolicy applies a company or worker ceiling to a resolved grant.
func RestrictCodexPolicy(ceiling, grant CodexPolicy) (CodexPolicy, error) {
	for _, policy := range []CodexPolicy{ceiling, grant} {
		if err := policy.validate(); err != nil {
			return CodexPolicy{}, err
		}
	}
	return combineCodexPolicy(ceiling, grant, false)
}

func combineCodexPolicy(ceiling, grant CodexPolicy, unionRoleRoots bool) (CodexPolicy, error) {
	if ceiling.Approvals != grant.Approvals {
		return CodexPolicy{}, fmt.Errorf("conflicting Codex approval policies %q and %q", ceiling.Approvals, grant.Approvals)
	}
	out := ceiling
	if grant.Sandbox == "read-only" {
		out.Sandbox = grant.Sandbox
	}
	out.WritableRoots = []string{}
	if out.Sandbox == "workspace-write" {
		candidates := ceiling.WritableRoots
		if unionRoleRoots {
			candidates = slices.Concat(candidates, grant.WritableRoots)
		}
		for _, root := range candidates {
			if (unionRoleRoots || slices.Contains(grant.WritableRoots, root)) && !slices.Contains(out.WritableRoots, root) {
				out.WritableRoots = append(out.WritableRoots, root)
			}
		}
	}
	out.Network.Enabled = ceiling.Network.Enabled && grant.Network.Enabled
	out.Commands.Enabled = ceiling.Commands.Enabled && grant.Commands.Enabled
	out.Commands.Rules = []CodexCommandRule{}
	for _, rule := range slices.Concat(ceiling.Commands.Rules, grant.Commands.Rules) {
		// The same rule from the company and a role is written once; Codex would apply it once anyway.
		if slices.ContainsFunc(out.Commands.Rules, func(kept CodexCommandRule) bool {
			return slices.Equal(kept.Prefix, rule.Prefix) && kept.Decision == rule.Decision && kept.Justification == rule.Justification
		}) {
			continue
		}
		rule.Prefix = slices.Clone(rule.Prefix)
		out.Commands.Rules = append(out.Commands.Rules, rule)
	}
	out.WebSearch = codexWebSearchModes[min(slices.Index(codexWebSearchModes, ceiling.WebSearch), slices.Index(codexWebSearchModes, grant.WebSearch))]
	out.Instructions = strings.TrimSpace(strings.TrimSpace(ceiling.Instructions) + "\n\n" + strings.TrimSpace(grant.Instructions))
	return out, nil
}

func (p CodexPolicy) validate() error {
	if p.Version != CodexPolicyVersion {
		return fmt.Errorf("unsupported Codex policy version %d", p.Version)
	}
	if p.Sandbox != "read-only" && p.Sandbox != "workspace-write" {
		return fmt.Errorf("invalid Codex sandbox %q", p.Sandbox)
	}
	switch p.Approvals {
	case "never", "on-request", "untrusted":
	default:
		return fmt.Errorf("invalid Codex approval policy %q", p.Approvals)
	}
	switch p.WebSearch {
	case "disabled", "cached", "indexed", "live":
	default:
		return fmt.Errorf("invalid Codex web search mode %q", p.WebSearch)
	}
	for _, rule := range p.Commands.Rules {
		if len(rule.Prefix) == 0 || slices.ContainsFunc(rule.Prefix, func(word string) bool { return strings.TrimSpace(word) == "" }) {
			return fmt.Errorf("Codex command rule requires a non-empty prefix")
		}
		switch rule.Decision {
		case "forbidden", "prompt", "allow":
		default:
			return fmt.Errorf("invalid Codex command decision %q", rule.Decision)
		}
	}
	return nil
}
