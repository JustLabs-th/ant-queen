package store

import (
	"slices"
	"strings"
)

// ClientTools are the tool name patterns a person's tool set allows and denies. Empty lists leave every tool.
type ClientTools struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// ClientConfig is the answer to GET /v1/client-config: the company's settings for one caller, narrowed by the tool
// set of the caller's roles. The app applies it as a ceiling; the gateway enforces models, rates, budgets and
// logging whatever the app does.
type ClientConfig struct {
	DefaultModel      string      `json:"default_model"`
	DefaultMode       string      `json:"default_mode"`
	MaxMode           string      `json:"max_mode"`
	MaxSteps          int         `json:"max_steps"`
	DenyRules         []string    `json:"deny_rules"`
	Instructions      string      `json:"instructions"`
	Notice            string      `json:"notice"`
	RetentionDays     int         `json:"retention_days"`
	CaptureEncryption bool        `json:"capture_encryption"`
	Tools             ClientTools `json:"tools"`
	// Paths are folders besides the project the tool set lets the agent work in.
	Paths []string `json:"paths"`
	// NetworkHosts are the only hosts web requests may reach; empty leaves any host.
	NetworkHosts []string `json:"network_hosts"`
	// Sandbox is the boundary shell commands must run inside ("off", "low" or "appcontainer"), and
	// SandboxReadable the folders outside the project an AppContainer may read.
	Sandbox         string   `json:"sandbox"`
	SandboxReadable []string `json:"sandbox_readable"`
	// SandboxOutside is "ask" when the person may approve a command that leaves the sandbox, else "never".
	SandboxOutside string `json:"sandbox_outside"`
	// Codex is the caller's Drones policy in Codex's own words (docs/codex-policy.md).
	Codex *CodexPolicy `json:"codex,omitempty"`
	// CodexError says why a published Drones policy could not be resolved for this caller. An app that reads codex
	// must then refuse to start rather than fall back to the legacy fields, which stay for apps that do not.
	CodexError string `json:"codex_error,omitempty"`
}

// BuildClientConfig works out the answer for one caller. models are the aliases the caller may use (the company's
// default model is offered only when it is one of them), defaultRetentionDays is the operator config's value for
// when the settings give none, and access is what the caller's roles add up to: nil for a key with no person
// behind it, which gets the company settings alone and every tool.
//
// The tool set narrows what the company already says: its deny rules add to the company's, the modes and the step
// limit take the stricter of the two, and its instructions follow the company's. A person none of whose roles has
// a tool set gets no tools.
func BuildClientConfig(s Settings, defaultRetentionDays int, models []string, access *RoleAccess) ClientConfig {
	out := buildLegacyClientConfig(s, defaultRetentionDays, models, access)
	if s.DronesPolicy != nil && (access == nil || access.Tools) {
		policy, err := s.DronesPolicy.resolve(access)
		if err != nil {
			out.CodexError = "Queen could not resolve your Drones policy (" + err.Error() + "). Ask your Queen administrator to publish the Drones Policy again."
		} else {
			out.Codex = &policy
		}
		return out
	}
	preview := previewEffectiveCodexPolicy(out, s.Client.DenyRules, access)
	if len(preview.Unmapped) == 0 {
		out.Codex = &preview.Policy
	}
	return out
}

func buildLegacyClientConfig(s Settings, defaultRetentionDays int, models []string, access *RoleAccess) ClientConfig {
	c := s.Client
	out := ClientConfig{
		DefaultModel:      c.DefaultModel,
		DefaultMode:       c.DefaultMode,
		MaxMode:           c.MaxMode,
		MaxSteps:          c.MaxSteps,
		DenyRules:         slices.Clone(c.DenyRules),
		Instructions:      c.Instructions,
		Notice:            c.Notice,
		RetentionDays:     s.RetentionDays,
		CaptureEncryption: s.CaptureEncryption,
		Tools:             ClientTools{Allow: []string{}, Deny: []string{}},
		Paths:             []string{},
		NetworkHosts:      []string{},
		Sandbox:           "off",
		SandboxReadable:   []string{},
	}
	if out.DenyRules == nil {
		out.DenyRules = []string{}
	}
	out.Sandbox = stricterIn(sandboxModes, "off", c.Sandbox)
	out.SandboxOutside = "never" // unless the company says otherwise
	if c.SandboxOutside == "ask" {
		out.SandboxOutside = "ask"
	}
	if !slices.Contains(models, out.DefaultModel) {
		out.DefaultModel = "" // the app picks from its own list
	}
	if out.RetentionDays == 0 {
		out.RetentionDays = defaultRetentionDays
	}
	if access == nil {
		return out
	}
	if !access.Tools {
		out.Tools.Deny = []string{"*"} // no role gives this person a tool set: no tools
		return out
	}
	t := access.Spec
	out.Tools = ClientTools{Allow: orEmpty(t.Tools.Allow), Deny: orEmpty(t.Tools.Deny)}
	out.Paths = orEmpty(t.Paths)
	out.NetworkHosts = orEmpty(t.Network.Hosts)
	out.Sandbox = stricterIn(sandboxModes, out.Sandbox, t.Sandbox.Mode)
	out.SandboxReadable = orEmpty(t.Sandbox.Readable)
	out.SandboxOutside = stricterIn(sandboxOutsideChoices, out.SandboxOutside, t.Sandbox.Outside)
	out.DenyRules = append(out.DenyRules, t.Rules.Deny...)
	out.DefaultMode = MoreRestrictiveMode(out.DefaultMode, t.Mode.Default)
	out.MaxMode = MoreRestrictiveMode(out.MaxMode, t.Mode.Max)
	if t.Limits.MaxSteps > 0 && (out.MaxSteps == 0 || t.Limits.MaxSteps < out.MaxSteps) {
		out.MaxSteps = t.Limits.MaxSteps
	}
	if t.Instructions != "" {
		out.Instructions = strings.TrimSpace(out.Instructions + "\n" + t.Instructions)
	}
	return out
}

// orEmpty keeps a list from being null in the JSON the app reads.
func orEmpty(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}
