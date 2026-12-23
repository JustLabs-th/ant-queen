package infrastructure

import (
	"errors"
	"slices"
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

// ReadMachinesFrom lets the guard refuse a command when the machine's last reading is
// missing, failed or old. Without it the Fleet has no readings to judge by, so the
// controller sets it before serving. The collector never calls the Fleet, so reading it
// while f.mu is held cannot deadlock.
func (f *Fleet) ReadMachinesFrom(c *Collector) { f.readMachine = c.reading }

// machineBlock is why no command may be sent to this machine now. Caller holds f.mu.
func (f *Fleet) machineBlock(node string) actionBlock {
	if f.readMachine == nil {
		return actionBlock{}
	}
	return unreadableMachine(f.readMachine(node))
}

// unreadableMachine judges one reading: a command must not follow a machine that is
// gone, changed identity, or was last seen too long ago.
func unreadableMachine(s Sample) actionBlock {
	if s.reached() {
		return actionBlock{}
	}
	switch s.Status {
	case "stale":
		return actionBlock{"machine_stale", "the last reading is too old to act on; check the connection first"}
	case "offline":
		if s.Error == errSSHIdentity.Error() {
			return actionBlock{"identity_changed", "the machine's SSH identity changed; confirm it with its administrator before connecting again"}
		}
		return actionBlock{"machine_unreachable", "Queen cannot reach this machine over SSH"}
	}
	return actionBlock{"machine_unread", "Queen has not read this machine yet"}
}

// needsMachine is true for actions that run a command on the machine; drain and resume
// only change what Queen sends to it.
func needsMachine(action string) bool {
	return action == "start" || action == "stop" || action == "restart"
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
	if needsMachine(action) {
		if block := f.machineBlock(v.Node); block.blocked() {
			return block
		}
	}
	open := f.operations.open(r.spec.ID)
	if open != nil && open.State == operationUnknown && action != "drain" {
		return actionBlock{"operation_unknown", "the outcome of the last " + open.Action + " is unknown; settle it before anything else is sent"}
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
		return r.evidenceBlock(now)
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
		if open != nil && action != "stop" {
			return actionBlock{"operation_running", "the last " + open.Action + " is still in progress"}
		}
		if action == "start" {
			return f.deviceBlock(r, now)
		}
	}
	return actionBlock{}
}

// evidenceBlock keeps requests away from a supervised service until a recent look at the
// machine proves that it runs the approved model on the approved GPUs.
func (r *replica) evidenceBlock(now time.Time) actionBlock {
	if !r.spec.supervised() {
		return actionBlock{}
	}
	if r.service == nil || !freshAt(r.service.ObservedAt, now, serviceReportFreshness) {
		return actionBlock{"placement_unverified", "placement unverified: the service has not been checked on its machine recently"}
	}
	return judgeService(r.spec, *r.service)
}

// deviceBlock reserves a profile's whole set of GPUs: no start while another service has,
// or may be about to have, any of them. Caller holds f.mu.
func (f *Fleet) deviceBlock(r *replica, now time.Time) actionBlock {
	if r.service != nil && freshAt(r.service.ObservedAt, now, serviceReportFreshness) {
		if device := busyDevice(r.spec, *r.service); device != "" {
			return actionBlock{"device_busy", device + " is in use by another process, which was not stopped"}
		}
	}
	for _, other := range f.replicas {
		if other == r || other.spec.Node != r.spec.Node || !slices.ContainsFunc(other.spec.Devices, func(d string) bool { return slices.Contains(r.spec.Devices, d) }) {
			continue
		}
		running := other.service != nil && freshAt(other.service.ObservedAt, now, serviceReportFreshness) && !other.service.stopped()
		if running || changingLifecycle(other.view.State) || f.operations.open(other.spec.ID) != nil {
			return actionBlock{"device_busy", "service " + other.spec.ID + " uses a GPU of this profile, and it was not stopped"}
		}
	}
	return actionBlock{}
}
