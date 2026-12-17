package infrastructure

import (
	"errors"
	"fmt"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

// ClusterConfig enables node-level maintenance; capacity limits are independently opt-in.
type ClusterConfig struct {
	MinReadyReplicas int  `json:"min_ready_replicas,omitempty"`
	Diagnostics      bool `json:"diagnostics,omitempty"`
	RollingMaintenance bool `json:"rolling_maintenance,omitempty"`
}

func validateCluster(c Config) error {
	if c.ClusterManagement != nil && (c.ClusterManagement.MinReadyReplicas < 0 || c.ClusterManagement.MinReadyReplicas > 64) {
		return errors.New("min_ready_replicas must be between 0 and 64")
	}
	for _, n := range c.Nodes {
		if n.Cluster != "" && !nodeID.MatchString(n.Cluster) {
			return fmt.Errorf("invalid cluster for node %s", n.ID)
		}
	}
	return nil
}

func weight(r ReplicaConfig) int {
	if r.Weight == 0 { return 1 }
	return r.Weight
}

// Caller holds f.mu; an admission cap includes streaming requests and benchmarks.
func (f *Fleet) available(r *replica, now time.Time) bool {
	return f.replicaRoutingReason(r,now)==""
}

type ClusterView struct {
	Enabled bool          `json:"enabled"`
	MinReadyReplicas int  `json:"min_ready_replicas"`
	Nodes []ClusterNode   `json:"nodes"`
}

type ClusterNode struct {
	ID string             `json:"id"`
	Cluster string        `json:"cluster"`
	State string          `json:"state"`
	Replicas []string     `json:"replicas"`
	Pools []string        `json:"pools"`
	InFlight int          `json:"in_flight"`
	Ready int             `json:"ready"`
	Available int         `json:"available"`
	IdleObserved bool     `json:"idle_observed"`
}

func (f *Fleet) minimumReady() int {
	if f.cluster != nil && f.cluster.MinReadyReplicas > 0 { return f.cluster.MinReadyReplicas }
	return 1
}

func (f *Fleet) Topology() ClusterView {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := ClusterView{Enabled: f.cluster != nil, MinReadyReplicas: f.minimumReady(), Nodes: []ClusterNode{}}
	now := time.Now()
	for _, n := range f.nodes {
		group := n.Cluster
		if group == "" { group = "default" }
		v := ClusterNode{ID:n.ID, Cluster:group, State:"available", Replicas:[]string{}, Pools:[]string{}}
		// An unmanaged standalone engine cannot be declared idle by this controller.
		idle := true
		pools := map[string]bool{}
		for _, r := range f.replicas {
			if r.view.Node != n.ID || !r.visible() { continue }
			v.Replicas = append(v.Replicas, r.view.ID)
			if !pools[r.view.Pool] { pools[r.view.Pool] = true; v.Pools = append(v.Pools, r.view.Pool) }
			v.InFlight += r.view.InFlight
			if ready(r.view, now) { v.Ready++ }
			if f.available(r, now) && !f.poolAtCapacity(r.view.Pool) { v.Available++ }
			if r.view.State != "stopped" && (r.view.State != "drained" || !ready(r.view, now) || !r.view.Metrics.Idle()) { idle = false }
			if r.view.InFlight != 0 { idle = false }
		}
		if f.cordoned[n.ID] {
			v.State = "drained"
			if v.InFlight > 0 { v.State = "draining" }
			for _, r := range f.replicas {
				if r.visible() && r.view.Node == n.ID && (changingLifecycle(r.view.State) || r.view.State == "draining") { v.State = "draining" }
			}
			v.IdleObserved = v.State == "drained" && idle && len(v.Replicas)>0
		}
		out.Nodes = append(out.Nodes, v)
	}
	return out
}

func ValidNodeAction(id, action string) bool {
	return nodeID.MatchString(id) && (action == "cordon" || action == "uncordon")
}

// NodeAction cordons and drains all active replicas in one critical section.
// No remote command runs and no inflight requests are cancelled.
func (f *Fleet) NodeAction(id, action string) (int, error) {
	if !ValidNodeAction(id, action) { return 400, errors.New("invalid node action") }
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cluster == nil { return 409, errors.New("cluster management is disabled") }
	if f.maintenanceLocked() { return 409,errors.New("maintenance step owns fleet lifecycle; finish or cancel it first") }
	found := false
	for _, n := range f.nodes { if n.ID == id { found = true; break } }
	if !found { return 404, errors.New("node not found") }
	if action == "uncordon" {
		for _, r := range f.replicas {
			if r.visible() && r.view.Node == id && (r.view.InFlight != 0 || changingLifecycle(r.view.State) || r.view.State == "draining") {
				return 409, errors.New("node still draining or changing lifecycle")
			}
		}
		delete(f.cordoned, id)
		// Explicit per-replica resume/start required. Never restart stopped engines.
		return 200, nil
	}
	if f.cordoned[id] { return 200, nil }
	now := time.Now()
	for _, r := range f.replicas {
		v := r.view
		if v.Node != id || !r.visible() { continue }
		if changingLifecycle(v.State) { return 409, errors.New("node has a lifecycle operation in progress") }
		if v.State != "active" { continue }
		// Token admission uses a fixed reference before choosing an inference replica.
		if scheduler := f.scheduler[v.Pool]; scheduler != nil &&
			scheduler.policy.TokenAdmission != nil &&
			scheduler.policy.TokenAdmission.ReferenceReplica == v.ID {
			return 409, errors.New("node hosts an active token-admission reference")
		}
		if f.poolAtCapacity(v.Pool) {
			return 409, errors.New("pool admission capacity reached")
		}
		// Discovery failure is not permission to remove an unknown model.
		if !ready(v, now) || len(v.Models) == 0 { return 409, errors.New("active replica model discovery is unavailable or stale") }
		for _, model := range v.Models {
			count := 0
			for _, other := range f.replicas {
				if other.view.Node != id && other.view.Pool == v.Pool && f.cordonAlternate(other, model, now) {
					count++
				}
			}
			if count < f.minimumReady() { return 409, errors.New("insufficient available matching replicas on other nodes") }
		}
	}
	f.cordoned[id] = true
	for _, r := range f.replicas {
		if r.view.Node != id || !r.visible() { continue }
		clearIdleObservation(r)
		if r.view.State == "active" {
			r.view.State = "draining"
			if r.view.InFlight == 0 { r.view.State = "drained" }
		}
	}
	return 200, nil
}

// Called with f.mu held. Coverage requires a regular inference replica, so
// canaries and replicas excluded by the pool's scheduling policy do not count.
func (f *Fleet) cordonAlternate(r *replica, model string, now time.Time) bool {
	if !f.available(r, now) || !exactModel(r.view.Models, model) || f.rolloutOwned(r) {
		return false
	}
	scheduler := f.scheduler[r.view.Pool]
	if scheduler == nil {
		return true
	}
	capability, ok := scheduler.policy.Replicas[r.view.ID]
	if !ok || capability.Model != model || f.schedulerPressureReason(r, scheduler, now) != "" {
		return false
	}
	return !scheduler.requireQualification() ||
		f.qualificationEvidenceReasonLocked(r.view.Pool, scheduler, r.view.ID, now) == ""
}

// Discard a scrape that may predate the final request; a new poll must observe idle.
func clearIdleObservation(r *replica) {
	r.epoch++
	r.view.Metrics = engines.Metrics{}
	r.view.Capabilities = engines.Capabilities{}
}
