package store

import (
	"slices"
	"testing"
)

func TestPreviewCodexPolicyMigration(t *testing.T) {
	got := PreviewCodexPolicyMigration(ClientConfig{
		Paths: []string{"/shared"}, SandboxOutside: "ask",
		Tools: ClientTools{Deny: []string{"shell(git push:*)"}}, DenyRules: []string{"mcp(github)"},
	}, []string{" mcp(github) "})
	p := got.Policy
	if len(got.Unmapped) != 0 || p.Approvals != "on-request" || !p.Commands.Enabled ||
		!slices.Equal(p.WritableRoots, []string{"/shared"}) || len(p.Commands.Rules) != 1 ||
		!slices.Equal(p.Commands.Rules[0].Prefix, []string{"git", "push"}) ||
		p.Commands.Rules[0].Decision != "forbidden" {
		t.Fatalf("migration = %+v", got)
	}
}

func TestPreviewCodexPolicyMigrationReportsUnmappedRestrictions(t *testing.T) {
	got := PreviewCodexPolicyMigration(ClientConfig{
		Tools:   ClientTools{Allow: []string{"shell(git status)"}, Deny: []string{"*", "shell(cargo test*)", "mcp(example)"}},
		Sandbox: "appcontainer", MaxSteps: 3, NetworkHosts: []string{"example.org"}, SandboxOutside: "ask",
	}, nil)
	for _, field := range []string{"tools.allow", "deny all tools", "deny: shell(cargo test*)", "deny: mcp(example)",
		"sandbox: appcontainer", "max_steps", "network_hosts", "sandbox_outside: ask with network_hosts"} {
		if !slices.Contains(got.Unmapped, field) {
			t.Errorf("unmapped %q missing from %v", field, got.Unmapped)
		}
	}
	if got.Policy.Commands.Enabled || got.Policy.Network.Enabled ||
		got.Policy.Sandbox != "read-only" || got.Policy.Approvals != "never" || len(got.Policy.Commands.Rules) != 0 {
		t.Fatalf("unexpected draft policy: %+v", got.Policy)
	}
}
