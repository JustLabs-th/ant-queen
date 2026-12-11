package store

import (
	"reflect"
	"slices"
	"strings"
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
	got, err := WorkerCodexPolicy(workerPerson(), nil, "")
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
	got, err := WorkerCodexPolicy(workerPerson(), &agent, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Sandbox != "workspace-write" || !slices.Equal(got.WritableRoots, []string{"/srv/build"}) ||
		got.Network.Enabled || got.WebSearch != "disabled" || len(got.Commands.Rules) != 2 ||
		got.Instructions != "Company\n\nBuild server" {
		t.Fatalf("worker policy = %+v", got)
	}
}

func TestTheWorkersOwnInstructionsComeLastAndChangeNoPermission(t *testing.T) {
	agent := workerPerson()
	agent.Instructions = "Build server"
	plain, err := WorkerCodexPolicy(workerPerson(), &agent, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := WorkerCodexPolicy(workerPerson(), &agent, "  Builds the mobile app in /srv/build.  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Instructions != "Company\n\nBuild server\n\nBuilds the mobile app in /srv/build." {
		t.Fatalf("instructions = %q", got.Instructions)
	}
	got.Instructions = plain.Instructions
	if !reflect.DeepEqual(got, plain) {
		t.Fatalf("the worker's instructions changed a permission: %+v vs %+v", got, plain)
	}
}

func TestWorkerInstructionsHaveALimit(t *testing.T) {
	if ValidWorkerInstructions(strings.Repeat("ก", MaxWorkerInstructions)) != nil {
		t.Fatal("the limit counts characters, not bytes")
	}
	if ValidWorkerInstructions(strings.Repeat("a", MaxWorkerInstructions+1)) == nil {
		t.Fatal("longer than the limit")
	}
	if ValidWorkerInstructions("\xff") == nil {
		t.Fatal("not text")
	}
}
