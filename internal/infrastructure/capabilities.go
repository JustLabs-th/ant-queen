package infrastructure

import (
	"time"
)

// How much Queen may do on a machine. Being able to read a machine or call its engine
// never implies permission to run something on it.
const (
	ModeMonitor  = "monitor"  // telemetry only
	ModeExternal = "external" // an engine Queen can call but did not start and cannot stop
	ModeManaged  = "managed"  // an operator approved at least one lifecycle profile
)

const (
	serviceFromFleet  = "fleet"
	serviceFromEngine = "engine"
)

var serviceActions = []string{"start", "stop", "restart", "drain", "resume"}

// ActionCapability answers "can this be done now, and if not, why and what next".
// Reason and Next are stable codes; Message is for a person.
type ActionCapability struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	Next    string `json:"next,omitempty"`
}

// ServiceCapability is one model service on a machine. Status describes the service and
// Traffic describes requests: a running service may still receive nothing.
type ServiceCapability struct {
	ID         string                      `json:"id"`
	Source     string                      `json:"source"`
	Pool       string                      `json:"pool,omitempty"`
	Engine     string                      `json:"engine"`
	Origin     string                      `json:"origin,omitempty"`
	Profile    bool                        `json:"profile"`
	Registered bool                        `json:"registered"`
	Managed    bool                        `json:"managed"`
	Status     string                      `json:"status"`
	Traffic    string                      `json:"traffic"`
	Models     []string                    `json:"models"`
	InFlight   int                         `json:"in_flight"`
	IdleKnown  bool                        `json:"idle_known"`
	ObservedAt *time.Time                  `json:"observed_at,omitempty"`
	Error      string                      `json:"error,omitempty"`
	Supervised bool                        `json:"supervised"`
	Placement  string                      `json:"placement,omitempty"` // for a supervised service: "verified" or why not
	Devices    []string                    `json:"devices,omitempty"`
	Report     *ServiceReport              `json:"report,omitempty"`
	Operation  *Operation                  `json:"operation,omitempty"` // the latest command
	Actions    map[string]ActionCapability `json:"actions"`
}

// CapabilityCheck is one prerequisite with its own result, so a passing SSH check is
// never read as "ready to run a model".
type CapabilityCheck struct {
	ID     string `json:"id"`
	Status string `json:"status"` // passed, failed, unknown or not_checked
	Detail string `json:"detail"`
	Next   string `json:"next,omitempty"`
}

type NodeCapabilities struct {
	NodeID     string                      `json:"node_id"`
	Mode       string                      `json:"mode"`
	Revision   string                      `json:"revision,omitempty"`
	CheckedAt  time.Time                   `json:"checked_at"`
	ObservedAt *time.Time                  `json:"observed_at,omitempty"`
	Services   []ServiceCapability         `json:"services"`
	Checks     []CapabilityCheck           `json:"checks"`
	Actions    map[string]ActionCapability `json:"actions"`
}

type CapabilitiesView struct {
	Enabled bool               `json:"enabled"`
	Nodes   []NodeCapabilities `json:"nodes"`
}

// nextStep is the page or task that resolves a refusal.
var nextStep = map[string]string{
	"profile_missing":      "view_profile_requirements",
	"external_engine":      "view_profile_requirements",
	"script_missing":       "view_profile_requirements",
	"profile_unregistered": "register_profile",
	"identity_changed":     "review_identity",
	"machine_unreachable":  "diagnose",
	"machine_stale":        "diagnose",
	"machine_unread":       "wait",
	"idle_unknown":         "check_metrics",
	"engine_busy":          "wait",
	"not_ready":            "wait",
	"not_drained":          "drain_first",
	"node_cordoned":        "open_operations",
	"maintenance_active":   "open_operations",
	"workflow_owned":       "open_deployments",
	"direct_provider":      "move_provider_to_pool",
	"operation_unknown":    "open_service_operations",
	"operation_running":    "open_service_operations",
	"last_replica":         "review_capacity",
	"device_busy":          "choose_another_profile",
}

func refuse(b actionBlock) ActionCapability {
	if !b.blocked() {
		return ActionCapability{Allowed: true}
	}
	return ActionCapability{Reason: b.code, Message: b.message, Next: nextStep[b.code]}
}

func serviceStatus(state string, isReady bool) string {
	switch {
	case changingLifecycle(state):
		return state
	case isReady:
		return "running"
	case state == "stopped":
		return "stopped"
	}
	return "unknown"
}

func serviceTraffic(state string, isReady bool) string {
	switch {
	case state == "active" && isReady:
		return "serving"
	case state == "active":
		return "not_ready"
	case state == "draining":
		return "draining"
	}
	return "off"
}

// serviceBlock combines the guards Action enforces with the idle evidence a stop needs,
// which the lifecycle runner checks again against the live engine. Caller holds f.mu.
func (f *Fleet) serviceBlock(r *replica, action string, now time.Time) actionBlock {
	if !r.visible() {
		return actionBlock{"profile_unregistered", "this approved profile is not registered yet"}
	}
	if f.maintenanceLocked() {
		return maintenanceBlock
	}
	if f.workflowOwned(r) {
		return workflowBlock
	}
	if block := f.transitionBlock(r, action, now); block.blocked() {
		return block
	}
	if action == "drain" && f.lastInPool(r, now) {
		return lastReplicaBlock
	}
	if action != "stop" && action != "restart" {
		return actionBlock{}
	}
	if !ready(r.view, now) || !r.view.Metrics.IdleKnown() {
		return actionBlock{"idle_unknown", "Queen cannot confirm that the engine is idle, so it will not stop it"}
	}
	if !r.view.Metrics.Idle() {
		return actionBlock{"engine_busy", "the engine is still working on requests"}
	}
	return actionBlock{}
}

// describeSupervision adds the evidence from the machine and the latest command. Caller
// holds f.mu.
func (f *Fleet) describeSupervision(r *replica, s *ServiceCapability, now time.Time) {
	if op := f.operations.find(func(o *Operation) bool { return o.Replica == r.spec.ID }); op != nil {
		latest := op.published()
		s.Operation = &latest
	}
	s.Supervised, s.Devices = r.spec.supervised(), r.spec.Devices
	if !s.Supervised {
		return
	}
	s.Placement = "verified"
	if block := r.evidenceBlock(now); block.blocked() {
		s.Placement = block.message
	}
	if r.service != nil {
		report := *r.service
		s.Report = &report
		// The machine knows about a process whose engine does not answer yet.
		if freshAt(report.ObservedAt, now, serviceReportFreshness) && s.Status == "unknown" {
			switch {
			case report.running():
				s.Status = "loading"
			case report.stopped():
				s.Status = "stopped"
			}
		}
	}
}

// servicesByNode describes every replica and approved profile, including profiles that
// are not registered, without changing any of them.
func (f *Fleet) servicesByNode(now time.Time) map[string][]ServiceCapability {
	out := map[string][]ServiceCapability{}
	if f == nil {
		return out
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.replicas {
		v := r.view
		fresh := ready(v, now)
		s := ServiceCapability{
			ID: v.ID, Source: serviceFromFleet, Pool: v.Pool, Engine: v.Engine, Origin: v.Origin,
			Profile: r.profile, Registered: r.visible(), Managed: r.spec.Start != "" || r.spec.Stop != "",
			Status: serviceStatus(v.State, fresh), Traffic: serviceTraffic(v.State, fresh),
			Models: append([]string{}, v.Models...), InFlight: v.InFlight,
			IdleKnown: fresh && v.Metrics.IdleKnown(), Error: v.Error, Actions: map[string]ActionCapability{},
		}
		f.describeSupervision(r, &s, now)
		if !v.ObservedAt.IsZero() {
			at := v.ObservedAt
			s.ObservedAt = &at
		}
		for _, action := range serviceActions {
			s.Actions[action] = refuse(f.serviceBlock(r, action, now))
		}
		out[v.Node] = append(out[v.Node], s)
	}
	return out
}

// lastReadAt is when the machine last answered. A failed attempt has a time of its own,
// which must not pass for a reading.
func lastReadAt(s Sample) *time.Time {
	if s.Status == "offline" {
		if s.Last == nil {
			return nil
		}
		s = *s.Last
	}
	if s.ObservedAt.IsZero() {
		return nil
	}
	return &s.ObservedAt
}

// describeNode turns what was observed about one machine into what may be offered on it.
func describeNode(sample Sample, revision string, services []ServiceCapability, hasEngine bool, now time.Time) NodeCapabilities {
	n := NodeCapabilities{NodeID: sample.ID, Mode: ModeMonitor, Revision: revision, CheckedAt: now,
		Services: append([]ServiceCapability{}, services...)}
	n.ObservedAt = lastReadAt(sample)
	if hasEngine {
		n.Mode = ModeExternal
	}
	for i := range n.Services {
		if n.Services[i].Managed {
			n.Mode = ModeManaged
		} else if n.Mode == ModeMonitor {
			n.Mode = ModeExternal
		}
	}
	n.Actions = nodeActions(n.Mode, n.Services)
	n.Checks = nodeChecks(sample, n.Services)
	return n
}

// nodeActions summarizes the services: allowed when any service allows it, otherwise
// the first reason. Without a managed service nothing may run on the machine.
func nodeActions(mode string, services []ServiceCapability) map[string]ActionCapability {
	missing := actionBlock{"profile_missing", "Queen can read this machine, but no approved service is assigned to it"}
	if mode == ModeExternal {
		missing = actionBlock{"external_engine", "Queen can call this engine, but did not start it and cannot stop it"}
	}
	out := map[string]ActionCapability{}
	for _, action := range serviceActions {
		result := refuse(missing)
		first := true
		for _, s := range services {
			if !s.Managed && needsMachine(action) {
				continue
			}
			candidate, known := s.Actions[action]
			if !known {
				continue
			}
			if candidate.Allowed || first {
				result = candidate
				first = false
			}
			if candidate.Allowed {
				break
			}
		}
		out[action] = result
	}
	return out
}

func nodeChecks(sample Sample, services []ServiceCapability) []CapabilityCheck {
	unreachable := unreadableMachine(sample)
	reached := !unreachable.blocked()
	check := func(id, status, detail string) CapabilityCheck {
		return CapabilityCheck{ID: id, Status: status, Detail: detail}
	}

	ssh := check("ssh", "passed", "Read over SSH from the controller")
	if !reached {
		ssh = check("ssh", "unknown", unreachable.message)
		if sample.Status == "offline" {
			ssh = check("ssh", "failed", sample.Error)
		}
		ssh.Next = nextStep[unreachable.code]
	}
	gpu := check("gpu", "unknown", "No current reading")
	if reached {
		gpu = check("gpu", "failed", "nvidia-smi reported no GPU")
		if len(sample.GPUs) > 0 {
			gpu = check("gpu", "passed", sample.GPUs[0].Name)
		}
	}
	runtime := check("runtime", "unknown", "Driver version is read when cluster_management.diagnostics is on")
	if reached && sample.Diagnostics != nil && sample.Diagnostics.Driver != "" {
		runtime = check("runtime", "passed", "NVIDIA driver "+sample.Diagnostics.Driver)
	}
	profile := check("profile", "failed", "No approved start or stop profile for this machine")
	endpoint := check("endpoint", "unknown", "No engine endpoint has answered the controller")
	metrics := check("metrics", "unknown", "Request metrics have not been read, so idle cannot be confirmed")
	if sample.Engine != nil && sample.Engine.Status == "ready" {
		endpoint = check("endpoint", "passed", "The monitored engine answers the controller")
	}
	for _, s := range services {
		if s.Managed {
			profile = check("profile", "passed", "Approved profile "+s.ID)
		}
		if s.Status == "running" {
			endpoint = check("endpoint", "passed", s.ID+" answers the controller")
		}
		if s.IdleKnown {
			metrics = check("metrics", "passed", s.ID+" reports running and waiting requests")
		}
	}
	return []CapabilityCheck{ssh, gpu, runtime, profile,
		check("model_files", "not_checked", "Queen does not read model files; the operator confirms them on the machine"),
		endpoint, metrics}
}

// Capabilities reports what may be done on every monitored machine. It only reads.
func Capabilities(c *Collector, f *Fleet, now time.Time) CapabilitiesView {
	revisions := map[string]string{}
	for _, n := range c.Registry.View().Nodes {
		revisions[n.ID] = n.Revision
	}
	engines := map[string]bool{}
	for _, n := range c.Config.Nodes {
		engines[n.ID] = n.EngineURL != ""
	}
	services := f.servicesByNode(now)
	out := CapabilitiesView{Enabled: true, Nodes: []NodeCapabilities{}}
	for _, sample := range c.Snapshot().Nodes {
		out.Nodes = append(out.Nodes, describeNode(sample, revisions[sample.ID], services[sample.ID], engines[sample.ID], now))
	}
	return out
}

// EngineEvidence is an engine that Queen's gateway calls directly.
type EngineEvidence struct{ Name, Node, Engine string }

// WithEngines adds engines registered in the gateway. They make a monitored machine
// external, never managed: calling an API gives no right to stop its process.
func (n NodeCapabilities) WithEngines(registered []EngineEvidence) NodeCapabilities {
	n.Services = append([]ServiceCapability{}, n.Services...)
	for _, e := range registered {
		if e.Node != n.NodeID {
			continue
		}
		s := ServiceCapability{ID: e.Name, Source: serviceFromEngine, Engine: e.Engine, Registered: true,
			Status: "unknown", Traffic: "direct", Models: []string{}, Actions: map[string]ActionCapability{}}
		for _, action := range serviceActions {
			s.Actions[action] = refuse(actionBlock{"external_engine", "Queen can call this engine, but did not start it and cannot stop it"})
		}
		n.Services = append(n.Services, s)
		if n.Mode == ModeMonitor {
			n.Mode = ModeExternal
		}
	}
	n.Actions = nodeActions(n.Mode, n.Services)
	return n
}

// WithDirectProviders refuses lifecycle actions on a service whose engine a provider
// calls without going through the pool, because draining the pool would not stop those
// requests. direct returns the provider's name, or "" when there is none.
func (n NodeCapabilities) WithDirectProviders(direct func(origin string) string) NodeCapabilities {
	n.Services = append([]ServiceCapability{}, n.Services...)
	for i, s := range n.Services {
		if s.Source != serviceFromFleet || s.Origin == "" {
			continue
		}
		provider := direct(s.Origin)
		if provider == "" {
			continue
		}
		actions := map[string]ActionCapability{}
		for action, capability := range s.Actions {
			if capability.Allowed && needsMachine(action) {
				capability = refuse(actionBlock{"direct_provider", "provider " + provider + " calls this engine directly; move it to the pool first"})
			}
			actions[action] = capability
		}
		n.Services[i].Actions = actions
	}
	n.Actions = nodeActions(n.Mode, n.Services)
	return n
}
