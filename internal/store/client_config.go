package store

import "slices"

// ClientConfig is the answer to GET /v1/client-config: what an app needs from the company for one caller. The
// policy apps apply is Codex (the published Drones policy, docs/codex-policy.md); the gateway enforces models,
// rates, budgets and logging whatever the app does.
type ClientConfig struct {
	DefaultModel      string `json:"default_model"`
	Notice            string `json:"notice"`
	RetentionDays     int    `json:"retention_days"`
	CaptureEncryption bool   `json:"capture_encryption"`
	// Codex is the caller's Drones policy in Codex's own words.
	Codex *CodexPolicy `json:"codex,omitempty"`
	// CodexError says why the caller has no Drones policy. An app must then refuse to start Codex.
	CodexError string `json:"codex_error,omitempty"`
}

// BuildClientConfig works out the answer for one caller. models are the aliases the caller may use (the company's
// default model is offered only when it is one of them), defaultRetentionDays is the operator config's value for
// when the settings give none, and access is what the caller's roles add up to: nil for a key with no person
// behind it, which gets the company's policy.
func BuildClientConfig(s Settings, defaultRetentionDays int, models []string, access *RoleAccess) ClientConfig {
	out := ClientConfig{
		DefaultModel:      s.Client.DefaultModel,
		Notice:            s.Client.Notice,
		RetentionDays:     s.RetentionDays,
		CaptureEncryption: s.CaptureEncryption,
	}
	if !slices.Contains(models, out.DefaultModel) {
		out.DefaultModel = "" // the app picks from its own list
	}
	if out.RetentionDays == 0 {
		out.RetentionDays = defaultRetentionDays
	}
	if s.DronesPolicy == nil {
		out.CodexError = "No Drones policy is published yet. Ask your Queen administrator to publish one on Drones Policy."
		return out
	}
	policy, err := s.DronesPolicy.resolve(access)
	if err != nil {
		out.CodexError = "Queen could not resolve your Drones policy (" + err.Error() + "). Ask your Queen administrator to publish the Drones Policy again."
		return out
	}
	out.Codex = &policy
	return out
}
