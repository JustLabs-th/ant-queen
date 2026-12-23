package infrastructure

import (
	"errors"
	"time"
)

// actionBlock is why a replica action is refused: a stable code the console can act on
// and a message for a person. The zero value means the action is allowed.
type actionBlock struct{ code, message string }

func (b actionBlock) blocked() bool { return b.code != "" }
func (b actionBlock) err() error    { return errors.New(b.message) }

var (
	maintenanceBlock = actionBlock{"maintenance_active", "maintenance step owns fleet lifecycle; finish or cancel it first"}
	workflowBlock    = actionBlock{"workflow_owned", "activation, canary or scaling qualification owns replica; finish or cancel it first"}
)

// workflowOwned reports whether a multi-step workflow has the replica. Caller holds f.mu.
func (f *Fleet) workflowOwned(r *replica) bool {
	return activationOwned(r) || f.rolloutOwned(r) || f.scalingQualificationOwned(r)
}

// firstScript is the operator script an action runs first; a restart stops before it starts.
func (r ReplicaConfig) firstScript(action string) string {
	if action == "start" {
		return r.Start
	}
	return r.Stop
}

// transitionBlock is the one check of whether a replica may change state. actionLocked
// enforces it and Capabilities reports it, so the console cannot promise an action the
// controller would refuse. Caller holds f.mu.
func (f *Fleet) transitionBlock(r *replica, action string, now time.Time) actionBlock {
	v := r.view
	if f.cordoned[v.Node] && (action == "resume" || action == "start" || action == "restart") {
		return actionBlock{"node_cordoned", "node is cordoned for maintenance"}
	}
	switch action {
	case "drain":
		if v.State != "active" && v.State != "draining" && v.State != "drained" {
			return actionBlock{"not_active", "replica not active or draining"}
		}
	case "resume":
		if v.State != "drained" {
			return actionBlock{"not_drained", "replica must be drained"}
		}
		if (r.profile || r.requireReady) && !ready(v, now) {
			return actionBlock{"not_ready", "wait for fresh engine readiness before resume"}
		}
	case "start", "stop", "restart":
		if (v.State != "drained" && !(action == "start" && v.State == "stopped")) || v.InFlight != 0 {
			return actionBlock{"not_drained", "replica must be drained with no active requests"}
		}
		if action == "restart" && r.spec.Start == "" {
			return actionBlock{"script_missing", "restart requires start and stop scripts"}
		}
		if r.spec.firstScript(action) == "" {
			return actionBlock{"script_missing", "lifecycle script is not configured"}
		}
	}
	return actionBlock{}
}
