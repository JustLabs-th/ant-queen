package infrastructure

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"
)

const (
	WeightedRouting = "weighted_least_inflight"
	AdaptiveRouting = "adaptive"
	latencyFreshness = 5*time.Minute
	nodePressureFreshness = 45*time.Second
	maxLatencyKeys = 64
)

// A zero limit disables that gate. Any enabled pressure gate requires a
// fresh observed gauge; an absent gauge is never interpreted as idle.
type RoutingPolicy struct {
	Strategy string `json:"strategy"`
	MaxInFlight int `json:"max_in_flight"`
	MaxWaiting int `json:"max_waiting_requests"`
	MaxKVRatio float64 `json:"max_kv_cache_ratio"`
}
func DefaultRoutingPolicy() RoutingPolicy { return RoutingPolicy{Strategy:WeightedRouting} }
func ValidateRoutingPolicy(p RoutingPolicy) error {
	if p.Strategy!=WeightedRouting && p.Strategy!=AdaptiveRouting && p.Strategy!=CacheAwareRouting { return errors.New("unknown routing strategy") }
	if p.MaxInFlight<0 || p.MaxInFlight>640000 || p.MaxWaiting<0 || p.MaxWaiting>10000 ||
		math.IsNaN(p.MaxKVRatio) || math.IsInf(p.MaxKVRatio,0) || p.MaxKVRatio<0 || p.MaxKVRatio>1 {
		return errors.New("invalid routing limits")
	}
	return nil
}
type latencyKey struct { Model string; Stream bool }
type latencySample struct { MS float64; Count uint64; At time.Time }
type nodeRoutingPressure struct { Ratio float64; Kind string; At time.Time }
type poolRoutingStats struct { Admitted,Rejected,CapacityRejected uint64; LastReplica string; Headers poolHeaderStats }
type RoutingCandidate struct {
	ID string `json:"id"`
	Node string `json:"node"`
	Eligible bool `json:"eligible"`
	Reason string `json:"reason,omitempty"`
	Score *float64 `json:"score"`
	InFlight int `json:"in_flight"`
	Weight int `json:"weight"`
	MaxInFlight int `json:"max_in_flight"`
	Running *float64 `json:"running_requests"`
	Waiting *float64 `json:"waiting_requests"`
	KVCache *float64 `json:"kv_cache_ratio"`
	PrefixHitRatio *float64 `json:"prefix_cache_hit_ratio"`
	PrefixQueriedTokens *float64 `json:"prefix_cache_queried_tokens"`
	MemoryPressure *float64 `json:"memory_pressure"`
	MemoryKind string `json:"memory_kind,omitempty"`
	HeaderLatencyMS *float64 `json:"header_latency_ms"`
	LatencySamples uint64 `json:"latency_samples"`
	Admissions uint64 `json:"admissions"`
}
type RoutingDecision struct {
	Pool string `json:"pool"`
	Model string `json:"model"`
	Stream bool `json:"stream"`
	Strategy string `json:"strategy"`
	Selected string `json:"selected,omitempty"`
	Signals []string `json:"signals"`
	Candidates []RoutingCandidate `json:"candidates"`
	PoolInFlight int `json:"pool_in_flight"`
	PoolMaxInFlight int `json:"pool_max_in_flight"`
	CapacityBlocked bool `json:"capacity_blocked"`
	ObservedAt time.Time `json:"observed_at"`
}
type PoolRoutingView struct {
	Pool string `json:"pool"`
	Policy RoutingPolicy `json:"policy"`
	Revision string `json:"revision"`
	Models []string `json:"models"`
	ModelsTruncated bool `json:"models_truncated"`
	Registered int `json:"registered"`
	Available int `json:"available"`
	InFlight int `json:"in_flight"`
	Admitted uint64 `json:"admitted"`
	Rejected uint64 `json:"rejected"`
	CapacityRejected uint64 `json:"capacity_rejected"`
	LastReplica string `json:"last_replica,omitempty"`
}
type RoutingView struct { Editable bool `json:"editable"`; Pools []PoolRoutingView `json:"pools"` }

func (f *Fleet) policy(pool string) RoutingPolicy {
	if p,ok:=f.policies[pool];ok { return p }
	return DefaultRoutingPolicy()
}
func validGauge(p *float64,ratio bool) bool {
	return p!=nil && !math.IsNaN(*p) && !math.IsInf(*p,0) && *p>=0 && (!ratio || *p<=1)
}
func freshAt(at,now time.Time,max time.Duration) bool { return !at.IsZero() && !at.After(now) && now.Sub(at)<=max }
func (f *Fleet) poolInFlight(pool string) int {
	total:=0
	for _,r:=range f.replicas { if r.visible() && r.view.Pool==pool { total+=r.view.InFlight } }
	return total
}
func (f *Fleet) poolAtCapacity(pool string) bool {
	p:=f.policy(pool)
	return p.MaxInFlight>0 && f.poolInFlight(pool)>=p.MaxInFlight
}

// Called under f.mu. These gates are shared with topology/maintenance
// availability; no new requests can bypass drain, cordon, or capacity.
func (f *Fleet) replicaRoutingReason(r *replica,now time.Time) string {
	v:=r.view
	switch {
	case !r.visible():return "not_registered"
	case f.cordoned[v.Node]:return "cordoned"
	case v.State!="active":return "not_active"
	case v.Benchmarking:return "benchmarking"
	case !ready(v,now):return "unready_or_stale"
	case f.replicaTuning(r).MaxInFlight>0 && v.InFlight>=f.replicaTuning(r).MaxInFlight:return "replica_capacity"
	}
	p:=f.policy(v.Pool)
	fresh:=freshAt(v.ObservedAt,now,freshness)
	if p.MaxWaiting>0 {
		if !fresh || !validGauge(v.Metrics.Waiting,false) {return "queue_unknown"}
		if *v.Metrics.Waiting>=float64(p.MaxWaiting) {return "queue_limit"}
	}
	if p.MaxKVRatio>0 {
		if !fresh || !validGauge(v.Metrics.KVCache,true) {return "kv_unknown"}
		if *v.Metrics.KVCache>=p.MaxKVRatio {return "kv_limit"}
	}
	return ""
}
func exactModel(models []string,model string) bool {
	for _,m:=range models { if m==model {return true} }
	return false
}
func (f *Fleet) routingCandidate(r *replica,model string,stream bool,now time.Time) RoutingCandidate {
	v:=r.view
	c:=RoutingCandidate{ID:v.ID,Node:v.Node,InFlight:v.InFlight,Weight:f.replicaTuning(r).Weight,MaxInFlight:f.replicaTuning(r).MaxInFlight,Admissions:r.admissions}
	c.Reason=f.replicaRoutingReason(r,now)
	if c.Reason=="" && !exactModel(v.Models,model) { c.Reason="model_not_advertised" }
	c.Eligible=c.Reason==""
	if ready(v,now) && freshAt(v.ObservedAt,now,freshness) {
		if validGauge(v.Metrics.Running,false) {c.Running=v.Metrics.Running}
		if validGauge(v.Metrics.Waiting,false) {c.Waiting=v.Metrics.Waiting}
		if validGauge(v.Metrics.KVCache,true) {c.KVCache=v.Metrics.KVCache}
		c.PrefixHitRatio,c.PrefixQueriedTokens=r.cacheObservation(model,now)
	}
	if p,ok:=f.nodePressure[v.Node];ok && freshAt(p.At,now,nodePressureFreshness) {
		value:=p.Ratio;c.MemoryPressure=&value;c.MemoryKind=p.Kind
	}
	if l,ok:=r.latencies[latencyKey{model,stream}];ok && freshAt(l.At,now,latencyFreshness) {
		value:=l.MS;c.HeaderLatencyMS=&value;c.LatencySamples=l.Count
	}
	return c
}

// Score only dimensions observed on every eligible candidate, so a backend
// without metrics cannot gain an unfair zero. Exact model/stream separation
// avoids comparing the header latency of different workloads.
func (f *Fleet) chooseLocked(pool,model string,stream bool,now time.Time) (*replica,RoutingDecision) {
	return f.chooseWorkloadLocked(pool,model,stream,now,nil)
}
func (f *Fleet) chooseWorkloadLocked(pool,model string,stream bool,now time.Time,work *schedulingWork) (*replica,RoutingDecision) {
 p:=f.policy(pool)
	d:=RoutingDecision{Pool:pool,Model:model,Stream:stream,Strategy:p.Strategy,Signals:[]string{"weighted_in_flight"},Candidates:[]RoutingCandidate{},PoolInFlight:f.poolInFlight(pool),PoolMaxInFlight:p.MaxInFlight,ObservedAt:now.UTC()}
	d.CapacityBlocked=p.MaxInFlight>0 && d.PoolInFlight>=p.MaxInFlight
	var choices []*replica
	rollout:=f.rollouts[pool]
	canarySlot:=f.rolloutSlotLocked(rollout,model,now)
 if canarySlot && work!=nil {
  candidate:=f.rolloutReplica(rollout)
  canarySlot=candidate!=nil && f.workloadReason(candidate,work,now)==""
  baseline:=false
  if canarySlot {for _,r:=range f.replicas {if r!=candidate && r.view.Pool==pool && r.view.Node!=candidate.view.Node && f.replicaRoutingReason(r,now)=="" && exactModel(r.view.Models,model) && f.workloadReason(r,work,now)=="" {baseline=true;break}}}
  canarySlot=canarySlot&&baseline
 }
	running,queue,kv,memory,latency,cache:=true,true,true,true,true,true
	for _,r:=range f.replicas {
		if !r.visible() || r.view.Pool!=pool {continue}
		c:=f.routingCandidate(r,model,stream,now)
		if c.Eligible && work!=nil {if why:=f.workloadReason(r,work,now);why!=""{c.Eligible=false;c.Reason=why}}
  if d.CapacityBlocked && c.Eligible {c.Eligible=false;c.Reason="pool_capacity"}
		if c.Eligible && rollout!=nil && rollout.State=="running" {
			if r.view.ID==rollout.Candidate && !canarySlot {c.Eligible=false;c.Reason="canary_traffic_gate"}
			if r.view.ID!=rollout.Candidate && canarySlot {c.Eligible=false;c.Reason="canary_slot"}
		}
		if c.Eligible {
			running=running && c.Running!=nil
			queue=queue && c.Waiting!=nil
			kv=kv && c.KVCache!=nil
			memory=memory && c.MemoryPressure!=nil
			latency=latency && c.HeaderLatencyMS!=nil && c.LatencySamples>=2
			cache=cache && c.PrefixHitRatio!=nil && c.KVCache!=nil
		}
		d.Candidates=append(d.Candidates,c);choices=append(choices,r)
	}
	adaptive:=p.Strategy==AdaptiveRouting || p.Strategy==CacheAwareRouting || work!=nil
 if work!=nil {d.Signals=append(d.Signals,"workload_envelope");d.Strategy="workload_adaptive"}
	count:=0
	for _,c:=range d.Candidates {if c.Eligible {count++}}
	cache=cache && p.Strategy==CacheAwareRouting && count>1
	if adaptive && count>0 {
		if running {d.Signals=append(d.Signals,"engine_running")}
		if queue {d.Signals=append(d.Signals,"engine_queue")}
		if kv {d.Signals=append(d.Signals,"kv_cache")}
		if memory {d.Signals=append(d.Signals,"node_memory_pressure")}
		if latency {d.Signals=append(d.Signals,"header_latency")}
		if cache {d.Signals=append(d.Signals,"prefix_cache_hit_ratio")}
	}
	var best *replica
	bestScore:=0.0
	for i:=range d.Candidates {
		c:=&d.Candidates[i]
		if !c.Eligible {continue}
		r:=choices[i]
		score:=float64(c.InFlight)/float64(c.Weight)
		if adaptive {
			if running {score=math.Max(score,math.Min(*c.Running,640000)/float64(c.Weight))}
			if queue {score+=2*math.Min(*c.Waiting/float64(c.Weight),10000)}
			if kv {score+=4*(*c.KVCache)}
			if memory {score+=2*(*c.MemoryPressure)}
			if latency {score+=math.Min(*c.HeaderLatencyMS/1000,10)}
			// Small bounded preference only; high KV pressure gets no bonus.
			if cache {score+=maxCacheScoreBonus;if *c.KVCache<.9 {score-=maxCacheScoreBonus*(*c.PrefixHitRatio)}}
		}
		c.Score=&score
		if best==nil || score<bestScore || (score==bestScore && r.last<best.last) {best,bestScore=r,score}
	}
	if best!=nil {d.Selected=best.view.ID}
	return best,d
}
func (f *Fleet) admitMode(pool,model string,stream bool) *replica {
	r,_:=f.admitModeTracked(pool,model,stream)
	return r
}
func (f *Fleet) admitModeTracked(pool,model string,stream bool) (*replica,*rolloutTicket) {
	f.mu.Lock();defer f.mu.Unlock()
	now:=time.Now()
	f.refreshRolloutsLocked(now)
	best,d:=f.chooseLocked(pool,model,stream,now)
	stats:=f.routingStats[pool]
	if best!=nil {
		return best,f.commitAdmissionLocked(best,pool,model)
	} else if stats!=nil {
		stats.Rejected++
		if d.CapacityBlocked {stats.CapacityRejected++}
	}
	return nil,nil
}
func (f *Fleet) commitAdmissionLocked(best *replica,pool,model string)*rolloutTicket {
 f.seq++;best.last=f.seq;best.view.InFlight++;best.admissions++
 if stats:=f.routingStats[pool];stats!=nil{stats.Admitted++;stats.LastReplica=best.view.ID}
 return f.rolloutAdmissionLocked(best,pool,model)
}
func (f *Fleet) PreviewRouting(pool,model string,stream bool) (RoutingDecision,bool) {
	f.mu.Lock();defer f.mu.Unlock()
	if _,ok:=f.policies[pool];!ok || len(model)==0 || len(model)>512 {return RoutingDecision{},false}
	_,d:=f.chooseLocked(pool,model,stream,time.Now())
	return d,true
}
func (f *Fleet) RoutingOverview() RoutingView {
	f.mu.Lock();defer f.mu.Unlock()
	out:=RoutingView{Editable:f.routingPath!="" || f.configJournal!=nil,Pools:[]PoolRoutingView{}}
	now:=time.Now()
	for pool,p:=range f.policies {
		v:=PoolRoutingView{Pool:pool,Policy:p,Revision:f.policyRevision(p),Models:[]string{},InFlight:f.poolInFlight(pool)}
		models:=map[string]bool{}
		for _,r:=range f.replicas {
			if r.view.Pool!=pool || !r.visible() {continue}
			v.Registered++
			if f.available(r,now) && !f.poolAtCapacity(pool) {v.Available++}
			if ready(r.view,now) {for _,m:=range r.view.Models {models[m]=true}}
		}
		for m:=range models {v.Models=append(v.Models,m)}
		sort.Strings(v.Models)
		if stats:=f.routingStats[pool];stats!=nil {
			v.Admitted,v.Rejected,v.CapacityRejected,v.LastReplica=stats.Admitted,stats.Rejected,stats.CapacityRejected,stats.LastReplica
		}
		out.Pools=append(out.Pools,v)
	}
	sort.Slice(out.Pools,func(i,j int)bool{return out.Pools[i].Pool<out.Pools[j].Pool})
	// Bound the admin response even when upstream model lists are unusually large.
	remaining:=256
	for i:=range out.Pools {
		if len(out.Pools[i].Models)>remaining {
			out.Pools[i].Models=out.Pools[i].Models[:remaining]
			out.Pools[i].ModelsTruncated=true
		}
		remaining-=len(out.Pools[i].Models)
	}
	return out
}
func (f *Fleet) recordHeaderLatency(r *replica,epoch uint64,model string,stream bool,d time.Duration,now time.Time) {
	if len(model)==0 || len(model)>512 || d<0 {return}
	f.mu.Lock();defer f.mu.Unlock()
	if !r.visible() || r.epoch!=epoch || changingLifecycle(r.view.State) {return}
	if r.latencies==nil {r.latencies=map[latencyKey]latencySample{}}
	key:=latencyKey{model,stream}
	s,ok:=r.latencies[key]
	if !ok && len(r.latencies)>=maxLatencyKeys {
		var oldest latencyKey;var at time.Time
		for k,v:=range r.latencies {if at.IsZero() || v.At.Before(at) {oldest,at=k,v.At}}
		delete(r.latencies,oldest)
	}
	ms:=float64(d)/float64(time.Millisecond)
	if !ok || !freshAt(s.At,now,latencyFreshness) {s=latencySample{MS:ms,Count:1,At:now}} else {s.MS=.75*s.MS+.25*ms;s.Count++;s.At=now}
	r.latencies[key]=s
}

// Node-wide observational pressure, not an estimate of tokens that fit in an
// engine. GB10 uses host unified-memory usage; discrete GPU uses the peak GPU
// memory ratio only when all GPU memory readings are present.
func pressureOf(s Sample,now time.Time) (nodeRoutingPressure,bool) {
	p:=nodeRoutingPressure{At:s.ObservedAt}
	if s.Status!="online" || !freshAt(s.ObservedAt,now,nodePressureFreshness) {return p,false}
	ratio:=func(used,total *float64)(float64,bool){
		if !validGauge(used,false) || !validGauge(total,false) || *total<=0 || *used>*total {return 0,false}
		return *used / *total,true
	}
	if s.Kind=="gb10" {v,ok:=ratio(s.MemoryUsed,s.MemoryTotal);p.Ratio,p.Kind=v,"unified_host";return p,ok}
	if s.Kind!="nvidia" || len(s.GPUs)==0 {return p,false}
	for _,g:=range s.GPUs {v,ok:=ratio(g.MemoryUsed,g.MemoryTotal);if !ok {return p,false};p.Ratio=math.Max(p.Ratio,v)}
	p.Kind="peak_gpu"
	return p,true
}
func (f *Fleet) updateRoutingTelemetry(snapshot Snapshot,now time.Time) {
	next:=map[string]nodeRoutingPressure{}
	for _,s:=range snapshot.Nodes {if p,ok:=pressureOf(s,now);ok {next[s.ID]=p}}
	f.mu.Lock();f.nodePressure=next;f.refreshRolloutsLocked(time.Now());f.mu.Unlock()
}
// Reuse the collector's cached snapshot, without extra GPU/SSH probes and
// without a collector lock in the request admission critical section.
func (f *Fleet) RunRoutingTelemetry(ctx context.Context,collector *Collector) {
	t:=time.NewTicker(5*time.Second);defer t.Stop()
	for {
		f.updateRoutingTelemetry(collector.Snapshot(),time.Now())
		select {case <-ctx.Done():return;case <-t.C:}
	}
}
