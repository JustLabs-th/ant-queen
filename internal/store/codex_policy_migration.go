package store

import (
	"slices"
	"strings"
)

// CodexPolicyMigration previews a conversion of an effective legacy policy.
// A preview with unmapped restrictions requires an Owner decision before use. Dropped settings have no Codex
// counterpart and restrict nothing Codex does (Codex has no modes or step limit), so they are shown to the Owner but
// do not hold the conversion back.
type CodexPolicyMigration struct {
	Policy   CodexPolicy `json:"policy"`
	Unmapped []string    `json:"unmapped"`
	Dropped  []string    `json:"dropped"`
}

// PreviewCodexPolicyMigration does not mutate or activate the legacy policy. companyDenyRules are the company's
// own deny rules: queen enforces their mcp(...) rules on /v1/mcp, so those need no Codex counterpart. A role's
// mcp(...) rule is not enforced there and is reported as unmapped.
func PreviewCodexPolicyMigration(legacy ClientConfig, companyDenyRules []string) CodexPolicyMigration {
	result := CodexPolicyMigration{
		Policy: CodexPolicy{
			Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "never",
			WritableRoots: append([]string{}, legacy.Paths...),
			Commands:      CodexCommandPolicy{Enabled: true, Rules: []CodexCommandRule{}},
			WebSearch:     "disabled", Instructions: legacy.Instructions,
		},
		Unmapped: []string{},
		Dropped:  []string{},
	}
	p := &result.Policy
	switch legacy.MaxMode {
	case "plan":
		p.Sandbox = "read-only"
		p.WritableRoots = []string{}
	case "", "default", "auto":
	case "accept-edits":
		result.Dropped = append(result.Dropped, "max_mode: accept-edits")
	default:
		result.Unmapped = append(result.Unmapped, "max_mode: "+legacy.MaxMode)
	}
	switch legacy.SandboxOutside {
	case "ask":
		if p.Sandbox != "read-only" && len(legacy.NetworkHosts) == 0 {
			p.Approvals = "on-request"
		}
		if len(legacy.NetworkHosts) > 0 {
			result.Unmapped = append(result.Unmapped, "sandbox_outside: ask with network_hosts")
		}
	case "", "never":
	default:
		result.Unmapped = append(result.Unmapped, "sandbox_outside: "+legacy.SandboxOutside)
	}
	if legacy.DefaultMode != "" {
		result.Dropped = append(result.Dropped, "default_mode")
	}
	if legacy.MaxSteps != 0 {
		result.Dropped = append(result.Dropped, "max_steps")
	}
	if legacy.Sandbox != "" && legacy.Sandbox != "off" {
		result.Unmapped = append(result.Unmapped, "sandbox: "+legacy.Sandbox)
	}
	if len(legacy.SandboxReadable) > 0 {
		result.Unmapped = append(result.Unmapped, "sandbox_readable")
	}
	if len(legacy.NetworkHosts) > 0 {
		result.Unmapped = append(result.Unmapped, "network_hosts")
	}
	if len(legacy.Tools.Allow) > 0 && !slices.Contains(legacy.Tools.Allow, "*") {
		result.Unmapped = append(result.Unmapped, "tools.allow")
		p.Commands.Enabled = false
	}
	for _, deny := range slices.Concat(legacy.Tools.Deny, legacy.DenyRules) {
		deny = strings.TrimSpace(deny)
		switch deny {
		case "":
		case "*":
			result.Unmapped = append(result.Unmapped, "deny all tools")
			p.Sandbox = "read-only"
			p.WritableRoots = []string{}
			p.Approvals = "never"
			p.Commands.Enabled = false
		case "shell":
			p.Commands.Enabled = false
		default:
			if strings.HasPrefix(deny, "mcp(") && strings.HasSuffix(deny, ")") && slices.ContainsFunc(companyDenyRules,
				func(rule string) bool { return strings.TrimSpace(rule) == deny }) {
				continue
			}
			if prefix := legacyCommandPrefix(deny); prefix != nil {
				p.Commands.Rules = append(p.Commands.Rules, CodexCommandRule{Prefix: prefix, Decision: "forbidden"})
				continue
			}
			result.Unmapped = append(result.Unmapped, "deny: "+deny)
		}
	}
	return result
}

// Only unambiguous shell prefixes can be expressed as Codex prefix rules.
func legacyCommandPrefix(deny string) []string {
	if !strings.HasPrefix(deny, "shell(") || !strings.HasSuffix(deny, ")") {
		return nil
	}
	words := strings.Fields(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(deny[6:len(deny)-1]), ":*"), " *"))
	if len(words) == 0 {
		return nil
	}
	for _, word := range words {
		if strings.ContainsAny(word, "*?[]'\042\134|&;<>$%()") {
			return nil
		}
	}
	return words
}

// PreviewDronesPolicy includes legacy tool-set fields that are not carried on client-config.
func PreviewDronesPolicy(settings Settings, access *RoleAccess) CodexPolicyMigration {
	return previewEffectiveCodexPolicy(buildLegacyClientConfig(settings, 0, nil, access), settings.Client.DenyRules, access)
}

func previewEffectiveCodexPolicy(config ClientConfig, companyDenyRules []string, access *RoleAccess) CodexPolicyMigration {
	preview := PreviewCodexPolicyMigration(config, companyDenyRules)
	if access == nil || !access.Tools {
		return preview
	}
	spec := access.Spec
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"rules.allow", len(spec.Rules.Allow) > 0},
		{"skills.allow", len(spec.Skills.Allow) > 0},
		{"skills.create", spec.Skills.Create},
		{"approval.always_ask", len(spec.Approval.AlwaysAsk) > 0},
		{"limits.shell_timeout_seconds", spec.Limits.ShellTimeoutSeconds > 0},
		{"limits.max_file_kb", spec.Limits.MaxFileKB > 0},
	} {
		if field.set {
			preview.Unmapped = append(preview.Unmapped, field.name)
		}
	}
	return preview
}
