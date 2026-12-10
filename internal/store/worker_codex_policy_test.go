package store

import (
	"slices"
	"testing"
)

func workerPerson() CodexPolicy {
	return CodexPolicy{
		Version: CodexPolicyVersion, Sandbox: "workspace-write", Approvals: "on-request", WebSearch: "cached",
		WritableRoots: []string{"/srv/build", "/srv/cache"}, Network: CodexNetworkPolicy{Enabled: true},
		Commands:     CodexCommandPolicy{Enabled: true, Rules: []CodexCommandRule{{Prefix: []string{"git", "push"}, Decision: "forbidden"}}},
		Instructions: "Company",
	}
}

func TestAWorkerWithoutAnAgentRoleIsLocked(t *testing.T) {
	got, err := WorkerCodexPolicy(workerPerson(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sandbox != "read-only" || got.Commands.Enabled || got.Network.Enabled || got.WebSearch != "disabled" ||
		len(got.WritableRoots) != 0 || got.Approvals != "on-request" {
		t.Fatalf("locked worker policy = %+v", got)
	}
	if len(got.Commands.Rules) != 1 || got.Instructions != "Company" {
		t.Fatalf("the person's rules and instructions still apply: %+v", got)
	}
}

func TestTheAgentRoleCapsWhatThePersonMayDoOnTheWorker(t *testing.T) {
	agent := workerPerson()
	agent.WritableRoots = []string{"/srv/build"}
	agent.Network.Enabled = false
	agent.WebSearch = "disabled"
	agent.Instructions = "Build server"
	agent.Commands.Rules = []CodexCommandRule{{Prefix: []string{"rm"}, Decision: "forbidden"}}
	got, err := WorkerCodexPolicy(workerPerson(), &agent)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sandbox != "workspace-write" || !slices.Equal(got.WritableRoots, []string{"/srv/build"}) ||
		got.Network.Enabled || got.WebSearch != "disabled" || len(got.Commands.Rules) != 2 ||
		got.Instructions != "Company\n\nBuild server" {
		t.Fatalf("worker policy = %+v", got)
	}
}
