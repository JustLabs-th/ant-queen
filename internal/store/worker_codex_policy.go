package store

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxWorkerInstructions is how long, in characters, what a worker is for may be.
const MaxWorkerInstructions = 20000

// NoCodexPolicy says why a person has no Codex policy on a worker. It is a decision, not a failure to look it up: a
// session must not run, and one already running under an older policy ends.
type NoCodexPolicy struct{ Reason string }

func (e NoCodexPolicy) Error() string { return e.Reason }

// WorkerCodexPolicy is what a person may make Codex do on a worker: their own Codex policy (the one ant-drones gets
// on their computer, BuildClientConfig) capped by the worker's agent role. A worker without a published agent role is locked:
// read-only, no commands, no network, no web search (docs/worker-roles.md, "locked"). The worker's own instructions,
// what that one machine is for, come last; they shape what the agent does, never what it may do.
func WorkerCodexPolicy(person CodexPolicy, agent *CodexPolicy, workerInstructions string) (CodexPolicy, error) {
	if agent == nil {
		locked := lockedCodexPolicy(person.Approvals)
		agent = &locked
	}
	policy, err := RestrictCodexPolicy(person, *agent)
	if err != nil {
		return CodexPolicy{}, NoCodexPolicy{"Queen cannot combine your Drones policy with this worker's agent role (" + err.Error() + "). Ask your Queen administrator to publish the Drones Policy again."}
	}
	policy.Instructions = strings.TrimSpace(policy.Instructions + "\n\n" + strings.TrimSpace(workerInstructions))
	return policy, nil
}

// ValidWorkerInstructions checks what an administrator wrote a worker is for.
func ValidWorkerInstructions(instructions string) error {
	if !utf8.ValidString(instructions) {
		return fmt.Errorf("the instructions are not valid text")
	}
	if n := utf8.RuneCountInString(instructions); n > MaxWorkerInstructions {
		return fmt.Errorf("the instructions are %d characters; at most %d", n, MaxWorkerInstructions)
	}
	return nil
}

// lockedCodexPolicy keeps the person's approval policy: approvals do not combine (RestrictCodexPolicy), and with no
// command to run there is nothing for them to approve.
func lockedCodexPolicy(approvals string) CodexPolicy {
	return CodexPolicy{
		Version: CodexPolicyVersion, Sandbox: "read-only", Approvals: approvals, WritableRoots: []string{},
		Commands: CodexCommandPolicy{Rules: []CodexCommandRule{}}, WebSearch: "disabled",
	}
}

// WorkerCodexPolicyFor resolves the Codex policy for a session `who` opens on `w`. The person's roles are those
// of their access grant when it names one, else their own; the agent role's policy comes from the published
// Drones policy. The worker is read again, because the link holds the row from when the person connected and an
// edit of its instructions must reach the next open and the recheck that ends sessions under the old ones.
func (s *Store) WorkerCodexPolicyFor(ctx context.Context, who Subject, grant DriveGrant, w Worker) (CodexPolicy, error) {
	w, err := s.Worker(ctx, w.ID)
	if err != nil {
		return CodexPolicy{}, err
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return CodexPolicy{}, err
	}
	var access RoleAccess
	if grant.Role != nil {
		access, err = s.AccessOfRole(ctx, *grant.Role)
	} else {
		access, err = s.ResolveAccess(ctx, who.UserID, who.Groups)
	}
	if err != nil {
		return CodexPolicy{}, err
	}
	var agent *CodexPolicy
	if w.AgentRole != nil && settings.DronesPolicy != nil {
		agent = settings.DronesPolicy.Roles[*w.AgentRole]
	}
	config := BuildClientConfig(settings, 0, nil, &access)
	if config.CodexError != "" {
		return CodexPolicy{}, NoCodexPolicy{config.CodexError}
	}
	return WorkerCodexPolicy(*config.Codex, agent, w.Instructions)
}
