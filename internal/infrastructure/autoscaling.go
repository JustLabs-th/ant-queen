package infrastructure

import (
	"crypto/rand"
	"errors"
	"sort"
	"time"
)

// Autoscaling changes routing membership only. All engines must already be
// running, dedicated to the fleet and explicitly authorized for the window.
type ScalingPlan struct {
	MinReplicas int `json:"min_replicas"`
	MaxReplicas int `json:"max_replicas"`
	HighPercent int `json:"high_percent"`
	LowPercent int `json:"low_percent"`
	CooldownSeconds int `json:"cooldown_seconds"`
	WindowMinutes int `json:"window_minutes"`
}
func ValidateScalingPlan(p ScalingPlan) error {
	if p.MinReplicas<1 || p.MaxReplicas<p.MinReplicas || p.MaxReplicas>64 ||
		p.LowPercent<0 || p.HighPercent>100 || p.HighPercent<50 || p.LowPercent>p.HighPercent-20 ||
		p.CooldownSeconds<30 || p.CooldownSeconds>600 || p.WindowMinutes<5 || p.WindowMinutes>120 {
		return errors.New("invalid scaling bounds, hysteresis, cooldown or window")
	}
	return nil
}
type ScalingDraft struct {
	Plan *ScalingPlan `json:"plan,omitempty"`
	RunID string `json:"run_id,omitempty"`
	Acknowledge bool `json:"acknowledge"`
}
type ScalingRequest struct {
	Draft ScalingDraft `json:"draft"`
	Origins map[string]string `json:"origins,omitempty"`
}
func ValidScalingAction(pool,action string,d ScalingDraft) bool {
	if !nodeID.MatchString(pool) || !d.Acknowledge {return false}
	switch action {
	case "start":return d.RunID=="" && d.Plan!=nil && ValidateScalingPlan(*d.Plan)==nil
	case "stop":return d.Plan==nil && ValidIncidentID(d.RunID)
	}
	return false
}
type ScalingEvent struct {
	At time.Time `json:"at"`
	Action string `json:"action"`
	Replica string `json:"replica"`
}
type ScalingRun struct {
	ID string `json:"id"`
	Pool string `json:"pool"`
	Model string `json:"model"`
	Plan ScalingPlan `json:"plan"`
	State string `json:"state"`
	Message string `json:"message"`
	ExpiresAt time.Time `json:"expires_at"`
	Active int `json:"active"`
	Capacity int `json:"capacity"`
	InFlight int `json:"in_flight"`
	Waiting float64 `json:"waiting"`
	UtilizationPercent float64 `json:"utilization_percent"`
	Events []ScalingEvent `json:"events"`
 Qualification *LifecycleQualification `json:"qualification,omitempty"`
 qualificationRevision uint64
	members map[string]scalingMember
	policyRevision string
	lastAction time.Time
	direction int
	samples int
}
type scalingMember struct {
	origin string
	epoch uint64
	state string
	capacity int
	added bool
 observedAt time.Time
}
type ScalingPool struct {
	Pool string `json:"pool"`
	Replicas int `json:"replicas"`
	Active int `json:"active"`
	Run *ScalingRun `json:"run,omitempty"`
}
type ScalingView struct {
	SchemaVersion int `json:"schema_version"`
	Pools []ScalingPool `json:"pools"`
}
func (f *Fleet) scalingPoolsLocked() ScalingView {
	out:=ScalingView{SchemaVersion:1,Pools:[]ScalingPool{}}
	pools:=map[string]*ScalingPool{}
	for _,r:=range f.replicas {
		if !r.visible() {continue}
		v:=r.view
		if pools[v.Pool]==nil {pools[v.Pool]=&ScalingPool{Pool:v.Pool}}
		p:=pools[v.Pool];p.Replicas++
		if v.State=="active" {p.Active++}
	}
	for pool,p:=range pools {
		if run:=f.scaling[pool];run!=nil {
			copy:=*run
			copy.Events=append([]ScalingEvent{},run.Events...)
   copy.Qualification=run.Qualification.snapshot()
			copy.members=nil
			p.Run=&copy
		}
		out.Pools=append(out.Pools,*p)
	}
	sort.Slice(out.Pools,func(i,j int)bool{return out.Pools[i].Pool<out.Pools[j].Pool})
	return out
}
func (f *Fleet) ScalingView() ScalingView {
	if f==nil {return ScalingView{SchemaVersion:1,Pools:[]ScalingPool{}}}
	f.mu.Lock();defer f.mu.Unlock()
	return f.scalingPoolsLocked()
}
func (f *Fleet) scalingConflict() bool {
	return f.activationMaintenance() || f.runningRollout()
}
func (f *Fleet) scalingMemberReady(r *replica,model string,now time.Time) bool {
	v:=r.view
	return r.visible() && r.origin!=nil && !f.cordoned[v.Node] && !activationOwned(r) &&
		!f.rolloutOwned(r) && !v.Benchmarking && v.Ready && freshAt(v.ObservedAt,now,freshness) &&
		activationExactModel(v.Models,model) && validGauge(v.Metrics.Running,false) && validGauge(v.Metrics.Waiting,false) &&
 *v.Metrics.Running<=640000 && *v.Metrics.Waiting<=640000 &&
		f.replicaTuning(r).MaxInFlight>0 && (v.State=="active" || (v.State=="drained" && v.InFlight==0 && v.Metrics.Idle()))
}
func (f *Fleet) ScalingAction(pool,action string,req ScalingRequest)(ScalingView,int,error) {
	if !ValidScalingAction(pool,action,req.Draft) {return ScalingView{},400,errors.New("invalid scaling action or acknowledgement")}
	if f==nil {return ScalingView{},409,errors.New("scaling controller unavailable")}
	f.mu.Lock();defer f.mu.Unlock()
	now:=time.Now().UTC()
	run:=f.scaling[pool]
	if action=="stop" {
		if run==nil || run.ID!=req.Draft.RunID || run.State!="running" {return ScalingView{},409,errors.New("scaling window changed or ended")}
		run.State,run.Message="stopped","Owner stopped automation; current membership preserved"
  if run.Qualification.waiting(){run.Qualification.finish("cancelled",run.Message,now)}
		return f.scalingPoolsLocked(),200,nil
	}
	if run!=nil && run.State=="running" {return ScalingView{},409,errors.New("scaling window already active")}
	p:=*req.Draft.Plan
	if p.MinReplicas<f.minimumReady() || f.scalingConflict() {return ScalingView{},409,errors.New("minimum ready or maintenance/canary guard")}
	run=&ScalingRun{ID:rand.Text(),Pool:pool,Plan:p,State:"running",Message:"Collecting fresh capacity samples",ExpiresAt:now.Add(time.Duration(p.WindowMinutes)*time.Minute),Events:[]ScalingEvent{},members:map[string]scalingMember{},policyRevision:f.policyRevision(f.policy(pool)),lastAction:now}
	nodes:=map[string]bool{}
	for _,r:=range f.replicas {
		v:=r.view
		if !r.visible() || v.Pool!=pool {continue}
		if len(v.Models)==1 && run.Model=="" {run.Model=v.Models[0]}
		if run.Model=="" || !f.scalingMemberReady(r,run.Model,now) || nodes[v.Node] || req.Origins[v.ID]!=r.origin.String() {
			return ScalingView{},409,errors.New("pool requires distinct dedicated nodes, exact matching model, fresh metrics, positive replica limits and approved origins")
		}
		nodes[v.Node]=true
		run.members[v.ID]=scalingMember{origin:r.origin.String(),epoch:r.epoch,state:v.State,capacity:f.replicaTuning(r).MaxInFlight}
		if v.State=="active" {run.Active++;run.Capacity+=f.replicaTuning(r).MaxInFlight}
	}
	if len(run.members)!=len(req.Origins) || len(run.members)<p.MaxReplicas || run.Active<p.MinReplicas || run.Active>p.MaxReplicas {
		return ScalingView{},409,errors.New("initial active or standby inventory outside plan bounds")
	}
	if s:=f.strictScheduling(pool);s!=nil{
  run.qualificationRevision=s.revision
  if !f.scalingQualifiedInventoryLocked(run,now){return ScalingView{},409,errors.New("strict scaling requires fresh qualification on all active replicas")}
 }
 if limit:=f.policy(pool).MaxInFlight;limit>0 {run.Capacity=min(run.Capacity,limit)}
 if f.scaling==nil {f.scaling=map[string]*ScalingRun{}}
	f.scaling[pool]=run
	return f.scalingPoolsLocked(),200,nil
}
func scalingDirection(p ScalingPlan,util,waiting float64) int {
	if util>=float64(p.HighPercent) || waiting>0 {return 1}
	if util<=float64(p.LowPercent) && waiting==0 {return -1}
	return 0
}
func (f *Fleet) reconcileScaling(now time.Time) {
	f.mu.Lock();defer f.mu.Unlock()
 if now.IsZero() {now=time.Now().UTC()}
	for _,run:=range f.scaling {if run.State=="running" {f.reconcileScalingLocked(run,now)}}
}
func (f *Fleet) reconcileScalingLocked(run *ScalingRun,now time.Time) {
	stop:=func(reason string){run.State,run.Message="suspended",reason;if run.Qualification.waiting(){run.Qualification.finish("failed",reason,now)}}
	if !now.Before(run.ExpiresAt) {run.State,run.Message="expired","Window ended; current membership preserved";if run.Qualification.waiting(){run.Qualification.finish("cancelled",run.Message,now)};return}
	if f.scalingConflict() || run.policyRevision!=f.policyRevision(f.policy(run.Pool)) || run.Plan.MinReplicas<f.minimumReady() {
		stop("Maintenance, canary or policy changed; reauthorize");return
	}
 s:=f.strictScheduling(run.Pool)
 if run.qualificationRevision!=0&&(s==nil||s.revision!=run.qualificationRevision){stop("Qualification policy changed; reauthorize");return}
 if run.Qualification.waiting(){
  l:=&qualificationLifecycle{kind:"scaling",id:run.ID,candidate:run.Qualification.Replica,preflight:true}
  if !f.lifecycleScopeValidLocked(run.Pool,l,now){stop("Standby qualification expired or operation changed; reauthorize")}
  return
 }
 if s!=nil&&f.qualificationRunning&&s.qualification!=nil&&s.qualification.lifecycle!=nil&&s.qualification.lifecycle.kind=="scaling"&&s.qualification.lifecycle.id==run.ID{return}
 p:=run.Plan
 var standby,removable []*replica
	active,capacity,seen,inFlight:=0,0,0,0
	var load,waiting float64
	allNew:=true
 var readyActive int
	for _,r:=range f.replicas {
		v:=r.view
		if !r.visible() || v.Pool!=run.Pool {continue}
		seen++
		m,ok:=run.members[v.ID]
		if !ok || r.origin==nil || r.origin.String()!=m.origin || r.epoch!=m.epoch ||
			v.State!=m.state || f.replicaTuning(r).MaxInFlight!=m.capacity || !f.scalingMemberReady(r,run.Model,now) {
			stop("Replica membership, health, metrics, tuning or ownership changed; reauthorize");return
		}
		if !v.ObservedAt.After(m.observedAt) {allNew=false}
		if v.State=="active" {
   if s!=nil&&f.qualificationEvidenceReasonLocked(run.Pool,s,v.ID,now)!=""{stop("Active member qualification expired or changed; reauthorize");return}
   active++;capacity+=m.capacity;inFlight+=v.InFlight
   // Ignore temporary in-flight saturation, but preserve readiness and pressure gates.
   candidate:=*r;candidate.view.InFlight=0
   if f.replicaRoutingReason(&candidate,now)=="" {readyActive++}
			load+=max(float64(v.InFlight),*v.Metrics.Running)
			waiting+=*v.Metrics.Waiting
			if m.added && v.InFlight==0 && v.Metrics.Idle() {removable=append(removable,r)}
		} else {
			candidate:=*r;candidate.view.State="active"
			if f.replicaRoutingReason(&candidate,now)=="" {standby=append(standby,r)}
		}
	}
	if seen!=len(run.members) || active<p.MinReplicas || active>p.MaxReplicas || capacity<=0 {
		stop("Pool inventory or minimum capacity changed; reauthorize");return
	}
	run.Active,run.Capacity,run.InFlight,run.Waiting=active,capacity,inFlight,waiting
	limit:=f.policy(run.Pool).MaxInFlight
	if limit>0 {run.Capacity=min(capacity,limit)}
	run.UtilizationPercent=100*load/float64(run.Capacity)
	if !allNew {return}
 for _,r:=range f.replicas {
  if !r.visible() || r.view.Pool!=run.Pool {continue}
  m:=run.members[r.view.ID];m.observedAt=r.view.ObservedAt;run.members[r.view.ID]=m
 }
	dir:=scalingDirection(p,run.UtilizationPercent,waiting)
	if dir!=run.direction {run.direction,run.samples=dir,0}
	run.samples=min(3,run.samples+1)
	if dir==0 || run.samples<3 || now.Sub(run.lastAction)<time.Duration(p.CooldownSeconds)*time.Second {
		run.Message="Observing load; hysteresis or cooldown not satisfied";return
	}
	var chosen *replica
	action:=""
	if dir==1 && active<p.MaxReplicas && len(standby)>0 && (limit==0 || capacity<limit) {
		sort.Slice(standby,func(i,j int)bool{return standby[i].view.ID<standby[j].view.ID})
		chosen,action=standby[0],"resume"
	} else if dir==-1 && active>p.MinReplicas && len(removable)>0 {
		sort.Slice(removable,func(i,j int)bool{return removable[i].view.ID<removable[j].view.ID})
		for _,r:=range removable {
			remaining:=capacity-run.members[r.view.ID].capacity
			if limit>0 {remaining=min(remaining,limit)}
			candidate:=*r;candidate.view.InFlight=0
   remainingReady:=readyActive
   if f.replicaRoutingReason(&candidate,now)=="" {remainingReady--}
   if remainingReady>=p.MinReplicas && remaining>0 && 100*load/float64(remaining)<float64(p.HighPercent) {chosen,action=r,"drain";break}
		}
	}
	if chosen==nil {run.Message="No safe scaling action within replica and pool limits";return}
 if action=="resume"&&s!=nil{
  run.Qualification=newLifecycleQualification(chosen,now)
  run.Message="Standby remains drained pending compatibility qualification"
  return
 }
 if _,err:=f.actionLocked(chosen,action,OperationOrigin{Source:"autoscaling"});err!=nil {stop("Replica transition rejected; reauthorize");return}
	m:=run.members[chosen.view.ID]
	m.state,m.added=chosen.view.State,action=="resume"
	run.members[chosen.view.ID]=m
	if action=="resume" {run.Active++;capacity+=m.capacity} else {run.Active--;capacity-=m.capacity}
	run.Capacity=capacity
	if limit>0 {run.Capacity=min(capacity,limit)}
	run.UtilizationPercent=100*load/float64(run.Capacity)
	run.Events=append(run.Events,ScalingEvent{At:now,Action:action,Replica:chosen.view.ID})
	if len(run.Events)>32 {run.Events=run.Events[len(run.Events)-32:]}
	run.lastAction,run.samples=now,0
	run.Message="Applied one bounded routing membership change"
}
