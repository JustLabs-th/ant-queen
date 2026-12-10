package httptransport

import (
	"encoding/json"
	"net/http"
	"strings"

	"ant-queen/internal/store"
)

// CodexRequirements serves the machine-level requirements.toml for the published Drones policy, for IT to deploy
// with their device management (docs/codex-deployment.md).
func (a *Admin) CodexRequirements(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	settings, err := a.Store.Settings(ctx)
	if err != nil {
		http.Error(w, "settings unavailable", http.StatusServiceUnavailable)
		return
	}
	if settings.DronesPolicy == nil {
		http.Error(w, "No Drones policy is published yet. Publish one on Drones Policy, then export it for IT.", http.StatusConflict)
		return
	}
	roles, err := a.Store.Roles(ctx)
	if err != nil {
		http.Error(w, "roles unavailable", http.StatusServiceUnavailable)
		return
	}
	toolSets, err := a.Store.ToolSets(ctx)
	if err != nil {
		http.Error(w, "tool sets unavailable", http.StatusServiceUnavailable)
		return
	}
	requirements, err := store.CodexRequirementsFor(*settings.DronesPolicy, toolRoleNames(roles, toolSets))
	if err != nil {
		http.Error(w, "The published Drones policy cannot be exported ("+err.Error()+"). Publish it again.", http.StatusConflict)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, struct {
		Requirements store.CodexRequirements `json:"requirements"`
		TOML         string                  `json:"toml"`
	}{requirements, codexRequirementsTOML(requirements)})
}

// toolRoleNames are the roles whose tool set exists, the roles that give people tools.
func toolRoleNames(roles []store.Role, toolSets []store.ToolSet) []string {
	names := []string{}
	for _, role := range roles {
		for _, toolSet := range toolSets {
			if toolSet.Name == role.ToolSet {
				names = append(names, role.Name)
				break
			}
		}
	}
	return names
}

// codexRequirementsTOML writes the requirements in Codex's requirements.toml form, the same keys and rule shape a
// machine file Codex accepts uses. A JSON string is a valid TOML basic string, so values are written with it.
func codexRequirementsTOML(requirements store.CodexRequirements) string {
	var b strings.Builder
	b.WriteString("# Codex requirements exported by Ant Queen from the published Drones policy.\n")
	b.WriteString("# Deploy as %ProgramData%\\OpenAI\\Codex\\requirements.toml on Windows, /etc/codex/requirements.toml on\n")
	b.WriteString("# Linux and macOS. Codex reads one machine file: merge these keys into an existing one, keeping its hooks.\n")
	for _, omitted := range requirements.Omitted {
		b.WriteString("# Not here: " + strings.ReplaceAll(omitted, "\n", " ") + "\n")
	}
	b.WriteString("\nallowed_sandbox_modes = " + tomlList(requirements.SandboxModes) + "\n")
	b.WriteString("allowed_approval_policies = " + tomlList(requirements.ApprovalPolicies) + "\n")
	b.WriteString("allowed_web_search_modes = " + tomlList(requirements.WebSearchModes) + "\n")
	if len(requirements.PrefixRules) == 0 {
		return b.String() // Codex refuses an empty prefix_rules list
	}
	b.WriteString("\n[rules]\nprefix_rules = [\n")
	for _, rule := range requirements.PrefixRules {
		tokens := make([]string, len(rule.Prefix))
		for i, word := range rule.Prefix {
			tokens[i] = "{ token = " + tomlString(word) + " }"
		}
		b.WriteString("  { pattern = [" + strings.Join(tokens, ", ") + "], decision = " + tomlString(rule.Decision))
		if rule.Justification != "" {
			b.WriteString(", justification = " + tomlString(rule.Justification))
		}
		b.WriteString(" },\n")
	}
	b.WriteString("]\n")
	return b.String()
}

func tomlString(value string) string {
	encoded, _ := json.Marshal(value) // a string always encodes
	return string(encoded)
}

func tomlList(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = tomlString(value)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
