package store

import (
	"context"
	"errors"
)

// WorkerCodexPolicy is what a person may make Codex do on a worker: their own Codex policy (the one ant-drones gets
// on their computer) capped by the worker's agent role. A worker without a published agent role is locked:
// read-only, no commands, no network, no web search (docs/worker-roles.md, "locked").
func WorkerCodexPolicy(person CodexPolicy, agent *CodexPolicy) (CodexPolicy, error) {
	if agent == nil {
		locked := lockedCodexPolicy(person.Approvals)
		agent = &locked
	}
	return RestrictCodexPolicy(person, *agent)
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
// Drones policy.
func (s *Store) WorkerCodexPolicyFor(ctx context.Context, who Subject, grant DriveGrant, w Worker) (CodexPolicy, error) {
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
	if !access.Tools && settings.DronesPolicy != nil {
		// Without a tool set a person may read and talk, nothing more, as in ant-drones.
		person, err := RestrictCodexPolicy(settings.DronesPolicy.Company, lockedCodexPolicy(settings.DronesPolicy.Company.Approvals))
		if err != nil {
			return CodexPolicy{}, err
		}
		return WorkerCodexPolicy(person, agent)
	}
	config := BuildClientConfig(settings, 0, nil, &access)
	if config.CodexError != "" {
		return CodexPolicy{}, errors.New(config.CodexError)
	}
	if config.Codex == nil {
		return CodexPolicy{}, errors.New("Queen has no Codex policy for you: some of your role's settings do not convert. Ask your Queen administrator to publish the Drones Policy.")
	}
	return WorkerCodexPolicy(*config.Codex, agent)
}
