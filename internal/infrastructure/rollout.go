package infrastructure

import (
	"crypto/rand"
	"errors"
	"math"
	"time"
)

var rolloutPercents = [...]int{5,10,25,50}

type RolloutPlan struct {
	MinSamples int64 `json:"min_samples"`
	MinStageSeconds int64 `json:"min_stage_seconds"`
	MaxErrorPercent float64 `json:"max_error_percent"`
	MaxLatencyRatio float64 `json:"max_latency_ratio"`
	WindowMinutes int64 `json:"window_minutes"`
}
func ValidateRolloutPlan(p RolloutPlan) error {
	if !between(p.MinSamples,3,1000) || !between(p.MinStageSeconds,10,600) || !between(p.WindowMinutes,5,120) ||
		p.WindowMinutes*60 < p.MinStageSeconds*int64(len(rolloutPercents)) ||
		math.IsNaN(p.MaxErrorPercent) || math.IsInf(p.MaxErrorPercent,0) || p.MaxErrorPercent<0 || p.MaxErrorPercent>25 ||
		math.IsNaN(p.MaxLatencyRatio) || math.IsInf(p.MaxLatencyRatio,0) || p.MaxLatencyRatio<1 || p.MaxLatencyRatio>5 {
		return errors.New("invalid rollout thresholds or window")
	}
	return nil
}
type RolloutDraft struct {
	Plan *RolloutPlan `json:"plan,omitempty"`
	RunID string `json:"run_id,omitempty"`
	Acknowledge bool `json:"acknowledge"`
}
type RolloutRequest struct {
	Draft RolloutDraft `json:"draft"`
	ExpectedOrigin string `json:"expected_origin"`
}
func ValidRolloutAction(id,action string,d RolloutDraft) bool {
	if !nodeID.MatchString(id) || !d.Acknowledge {return false}
	switch action {
	case "start":return d.RunID=="" && d.Plan!=nil && ValidateRolloutPlan(*d.Plan)==nil
	case "advance","promote","rollback":return d.Plan==nil && ValidIncidentID(d.RunID)
	}
	return false
}

type RolloutCohort struct {
	Admitted int64 `json:"admitted"`
	Success int64 `json:"success"`
	Errors int64 `json:"errors"`
	CallerCancelled int64 `json:"caller_cancelled"`
	MeanHeaderMS *float64 `json:"mean_header_ms,omitempty"`
	ErrorPercent *float64 `json:"error_percent,omitempty"`
	OutcomesPerSecond *float64 `json:"outcomes_per_second,omitempty"`
	headerSum float64
}
func (c RolloutCohort) samples() int64 {return c.Success+c.Errors}
func (c RolloutCohort) snapshot(elapsed float64) RolloutCohort {
	if c.Success>0 {v:=c.headerSum/float64(c.Success);c.MeanHeaderMS=&v}
	if c.samples()>0 {v:=100*float64(c.Errors)/float64(c.samples());c.ErrorPercent=&v}
	if elapsed>0 {v:=float64(c.samples())/elapsed;c.OutcomesPerSecond=&v}
	return c
}
type RolloutStage struct {
	Percent int `json:"percent"`
	StartedAt time.Time `json:"started_at"`
	ElapsedSeconds float64 `json:"elapsed_seconds"`
	Baseline RolloutCohort `json:"baseline"`
	Canary RolloutCohort `json:"canary"`
}
func (s RolloutStage) snapshot(now time.Time) RolloutStage {
	s.ElapsedSeconds=max(0,now.Sub(s.StartedAt).Seconds())
	s.Baseline=s.Baseline.snapshot(s.ElapsedSeconds)
	s.Canary=s.Canary.snapshot(s.ElapsedSeconds)
	return s
}
type RolloutRun struct {
	ID string `json:"id"`
	Pool string `json:"pool"`
	Candidate string `json:"candidate"`
	Model string `json:"model"`
	State string `json:"state"`
	Message string `json:"message"`
	Plan RolloutPlan `json:"plan"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	StageIndex int `json:"stage_index"`
	Stage RolloutStage `json:"stage"`
	History []RolloutStage `json:"history"`
	CanAdvance bool `json:"can_advance"`
	CanPromote bool `json:"can_promote"`
	GateReason string `json:"gate_reason,omitempty"`
 Qualification *LifecycleQualification `json:"qualification,omitempty"`
 qualificationRevision uint64
	candidateEpoch uint64
	policyRevision string
}
type RolloutTarget struct {
	ID string `json:"id"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	Model string `json:"model"`
	State string `json:"replica_state"`
	InFlight int `json:"in_flight"`
	CanStart bool `json:"can_start"`
	Reason string `json:"reason,omitempty"`
	Run *RolloutRun `json:"run,omitempty"`
}
type RolloutView struct {
	SchemaVersion int `json:"schema_version"`
	Targets []RolloutTarget `json:"targets"`
}

// All run state belongs to f.mu. One bounded latest run per configured pool.
// A restart drops runs and restores replica membership drained as before.
func (f *Fleet) rolloutOwned(r *replica) bool {
	run:=f.rollouts[r.view.Pool]
	return run!=nil && run.State=="running" && run.Candidate==r.view.ID
}
func (f *Fleet) runningRollout() bool {
	for _,run:=range f.rollouts {if run.State=="running" {return true}}
	return false
}
func (f *Fleet) rolloutReplica(run *RolloutRun)*replica {
	for _,r:=range f.replicas {if r.view.ID==run.Candidate && r.view.Pool==run.Pool {return r}}
	return nil
}
func (f *Fleet) rolloutBaselineCount(r *replica,model string,now time.Time)int {
	count:=0
	for _,other:=range f.replicas {
		v:=other.view
		// A temporarily full healthy baseline does not trigger rollback, but
		// admission still requires current capacity on another node.
		if other!=r && other.visible() && v.Pool==r.view.Pool && v.Node!=r.view.Node &&
			v.State=="active" && !v.Benchmarking && !f.cordoned[v.Node] && v.Ready && freshAt(v.ObservedAt,now,freshness) && exactModel(v.Models,model) {count++}
	}
	return count
}
func (f *Fleet) rolloutStartReason(r *replica,now time.Time) string {
	if !r.profile || !r.registered {return "registered dedicated profile required"}
	if run:=f.rollouts[r.view.Pool];run!=nil && run.State=="running" {return "pool already has an active rollout"}
	if why:=f.activationResumeReason(r,now);why!="" {return why}
	if f.rolloutBaselineCount(r,r.activation.Model,now)<f.minimumReady() {return "fresh active matching baseline replicas on other nodes required"}
 if s:=f.strictScheduling(r.view.Pool);s!=nil{
  if existing:=f.scaling[r.view.Pool];existing!=nil&&existing.State=="running"{return "stop scaling window before qualified rollout"}
  if _,ok:=s.policy.Replicas[r.view.ID];!ok{return "candidate is outside the qualification policy"}
  if f.qualifiedBaselineCountLocked(r,r.activation.Model,now)<f.minimumReady(){return "fresh qualified baseline replicas required"}
 }
	return ""
}
func (f *Fleet) rolloutGuardReason(run *RolloutRun,now time.Time) string {
	r:=f.rolloutReplica(run)
	if !now.Before(run.ExpiresAt) {return "rollout window expired"}
	if f.activationMaintenance() {return "maintenance window started"}
	state:="active"
 if run.Qualification.waiting(){
  state="drained"
  if !now.Before(run.Qualification.RequestedAt.Add(lifecycleQualificationWait)){return "candidate qualification deadline exceeded"}
  if r==nil||qualificationIdentity(r)!=run.Qualification.stamp||r.activation==nil||r.activation.State!="verified"||!r.activation.SmokePassed||r.activation.VerifiedAt==nil||!freshAt(*r.activation.VerifiedAt,now,activationVerificationTTL)||r.activation.verifiedEpoch!=r.epoch{return "candidate verification or identity changed"}
 }
 if r==nil || !r.visible() || r.view.State!=state || f.cordoned[r.view.Node] || r.view.Benchmarking ||
		r.epoch!=run.candidateEpoch || !r.view.Ready || !freshAt(r.view.ObservedAt,now,freshness) || !activationExactModel(r.view.Models,run.Model) {return "candidate readiness, exact model or lifecycle changed"}
	if f.policyRevision(f.policy(run.Pool))!=run.policyRevision {return "routing configuration changed"}
	if f.rolloutBaselineCount(r,run.Model,now)<f.minimumReady() {return "insufficient healthy baseline on other nodes"}
 if run.Qualification!=nil{
  s:=f.strictScheduling(run.Pool)
  if s==nil||s.revision!=run.qualificationRevision{return "qualification policy changed"}
  if f.qualifiedBaselineCountLocked(r,run.Model,now)<f.minimumReady(){return "insufficient qualified baseline"}
  if !run.Qualification.waiting()&&f.qualificationEvidenceReasonLocked(run.Pool,s,run.Candidate,now)!=""{return "candidate qualification no longer current"}
 }
	return ""
}
func rolloutThresholdFailure(run *RolloutRun) string {
	p,s:=run.Plan,run.Stage
	if s.Canary.samples()>=p.MinSamples && 100*float64(s.Canary.Errors)/float64(s.Canary.samples())>p.MaxErrorPercent {return "canary HTTP header error threshold exceeded"}
	if s.Canary.Success>=p.MinSamples && s.Baseline.Success>=p.MinSamples &&
		s.Canary.headerSum/float64(s.Canary.Success)>p.MaxLatencyRatio*s.Baseline.headerSum/float64(s.Baseline.Success) {
		return "canary mean header latency threshold exceeded"
	}
	return ""
}
func (f *Fleet) rolloutGate(run *RolloutRun,now time.Time) string {
	if run.State!="running" {return "rollout is not running"}
	if why:=f.rolloutGuardReason(run,now);why!="" {return why}
	if run.Qualification.waiting(){return "waiting for candidate qualification before canary traffic"}
 if why:=rolloutThresholdFailure(run);why!="" {return why}
	p,s:=run.Plan,run.Stage
	if now.Sub(s.StartedAt)<time.Duration(p.MinStageSeconds)*time.Second {return "minimum observation duration not reached"}
	if s.Canary.Success<p.MinSamples || s.Baseline.Success<p.MinSamples {return "insufficient successful header samples in both cohorts"}
	if 100*float64(s.Baseline.Errors)/float64(s.Baseline.samples())>p.MaxErrorPercent {return "baseline HTTP header error threshold exceeded"}
	// Do not cross a stage boundary while earlier canary header outcomes are pending.
	if s.Canary.Admitted!=s.Canary.samples()+s.Canary.CallerCancelled {return "waiting for admitted canary requests to return headers"}
	return ""
}
func (f *Fleet) rollbackRolloutLocked(run *RolloutRun,reason string,now time.Time) {
	if run.State!="running" {return}
	run.State,run.Message,run.FinishedAt="rolled_back",reason,&now
 if run.Qualification.waiting(){run.Qualification.finish("cancelled",reason,now)}
	run.Stage=run.Stage.snapshot(now)
	r:=f.rolloutReplica(run)
	if r==nil {return}
	// Stop new admissions atomically, never cancel or stop the engine.
	if r.view.State=="active" {_,_=f.actionLocked(r,"drain",OperationOrigin{Source:"rollout"})}
	if r.activation!=nil {
		if r.view.State=="draining" {r.activation.State="routing_draining"} else {r.activation.State="routing_drained"}
		r.activation.Message="canary rollback: routing disabled; existing inference may finish"
	}
}
func (f *Fleet) refreshRolloutsLocked(now time.Time) {
	for _,run:=range f.rollouts {
		if run.State!="running" {continue}
		reason:=f.rolloutGuardReason(run,now)
		if reason=="" {reason=rolloutThresholdFailure(run)}
		if reason!="" {f.rollbackRolloutLocked(run,reason,now)}
	}
}
func (f *Fleet) rolloutTargetLocked(r *replica,now time.Time)RolloutTarget {
	t:=RolloutTarget{ID:r.view.ID,Node:r.view.Node,Pool:r.view.Pool,Engine:r.view.Engine,Model:r.view.BenchmarkModel,State:r.view.State,InFlight:r.view.InFlight}
	t.Reason=f.rolloutStartReason(r,now)
	t.CanStart=t.Reason==""
	if run:=f.rollouts[r.view.Pool];run!=nil && run.Candidate==t.ID {
		x:=*run
		x.History=append([]RolloutStage{},run.History...)
  x.Qualification=run.Qualification.snapshot()
		if run.State=="running" {x.Stage=run.Stage.snapshot(now)}
		x.GateReason=f.rolloutGate(run,now)
		x.CanAdvance=x.GateReason=="" && run.StageIndex<len(rolloutPercents)-1
		x.CanPromote=x.GateReason=="" && run.StageIndex==len(rolloutPercents)-1
		t.Run=&x
	}
	return t
}
func (f *Fleet) RolloutView() RolloutView {
	out:=RolloutView{SchemaVersion:1,Targets:[]RolloutTarget{}}
	if f==nil {return out}
	f.mu.Lock();defer f.mu.Unlock()
	now:=time.Now().UTC()
	for _,r:=range f.replicas {if r.profile && r.registered {out.Targets=append(out.Targets,f.rolloutTargetLocked(r,now))}}
	return out
}
func (f *Fleet) RolloutAction(id,action string,req RolloutRequest)(RolloutTarget,int,error) {
	if !ValidRolloutAction(id,action,req.Draft) {return RolloutTarget{},400,errors.New("invalid rollout action or acknowledgement")}
	if f==nil {return RolloutTarget{},409,errors.New("rollout controller unavailable")}
	f.mu.Lock();defer f.mu.Unlock()
	now:=time.Now().UTC()
	f.refreshRolloutsLocked(time.Now())
	var r *replica
	for _,x:=range f.replicas {if x.profile && x.registered && x.view.ID==id {r=x;break}}
	if r==nil {return RolloutTarget{},404,errors.New("registered profile not found")}
	if r.origin==nil || r.origin.String()!=req.ExpectedOrigin {return RolloutTarget{},409,errors.New("profile origin changed; refresh")}
	run:=f.rollouts[r.view.Pool]
	if action=="start" {
		if reason:=f.rolloutStartReason(r,now);reason!="" {return RolloutTarget{},409,errors.New(reason)}
		run=&RolloutRun{ID:rand.Text(),Pool:r.view.Pool,Candidate:id,Model:r.activation.Model,State:"running",Message:"canary limited to first stage; baseline preserved",
			Plan:*req.Draft.Plan,StartedAt:now,ExpiresAt:now.Add(time.Duration(req.Draft.Plan.WindowMinutes)*time.Minute),Stage:RolloutStage{Percent:rolloutPercents[0],StartedAt:now},
			History:[]RolloutStage{},candidateEpoch:r.epoch,policyRevision:f.policyRevision(f.policy(r.view.Pool))}
		if s:=f.strictScheduling(r.view.Pool);s!=nil{
   run.qualificationRevision=s.revision
   run.Qualification=newLifecycleQualification(r,now)
   run.Stage.Percent=0
   run.Message="candidate drained while waiting for compatibility qualification"
  }else{
   if status,err:=f.actionLocked(r,"resume",OperationOrigin{Source:"rollout"});err!=nil {return RolloutTarget{},status,err}
   r.activation.State,r.activation.Message="activated","routing controlled by canary rollout"
  }
		if f.rollouts==nil {f.rollouts=map[string]*RolloutRun{}}
		f.rollouts[run.Pool]=run
	} else {
		if run==nil || run.Candidate!=id || run.ID!=req.Draft.RunID || run.State!="running" {return RolloutTarget{},409,errors.New("rollout changed or finished; refresh")}
		switch action {
		case "rollback":f.rollbackRolloutLocked(run,"owner requested rollback",now)
		case "advance","promote":
			if reason:=f.rolloutGate(run,now);reason!="" {return RolloutTarget{},409,errors.New(reason)}
			if action=="advance" && run.StageIndex<len(rolloutPercents)-1 {
				run.History=append(run.History,run.Stage.snapshot(now))
				run.StageIndex++
				run.Stage=RolloutStage{Percent:rolloutPercents[run.StageIndex],StartedAt:now}
				run.Message="next bounded traffic stage started"
			} else if action=="promote" && run.StageIndex==len(rolloutPercents)-1 {
				run.State,run.Message,run.FinishedAt="promoted","candidate returned to normal pool routing; baseline remains active",&now
				run.Stage=run.Stage.snapshot(now)
				r.activation.Message="canary passed; normal pool routing restored"
			} else {return RolloutTarget{},409,errors.New("finish each traffic stage in order")}
		}
	}
	return f.rolloutTargetLocked(r,now),200,nil
}

// Decision is read-only and deterministic. It cannot accumulate catch-up
// traffic: each percentage slot is used at most once per admitted request.
func (f *Fleet) rolloutSlotLocked(run *RolloutRun,model string,now time.Time)bool {
	if run==nil || run.State!="running" || run.Qualification.waiting() || run.Model!=model || f.rolloutGuardReason(run,now)!="" || rolloutThresholdFailure(run)!="" {return false}
	r:=f.rolloutReplica(run)
	if r==nil || f.replicaRoutingReason(r,now)!="" || f.poolAtCapacity(run.Pool) {return false}
	baseline:=false
	for _,other:=range f.replicas {
		if other!=r && other.view.Node!=r.view.Node && other.view.Pool==run.Pool && f.replicaRoutingReason(other,now)=="" && exactModel(other.view.Models,model) {baseline=true;break}
	}
	if !baseline {return false}
	n:=run.Stage.Baseline.Admitted+run.Stage.Canary.Admitted
	p:=int64(run.Stage.Percent)
	return ((n%100+1)*p)/100>(n%100*p)/100
}

type rolloutTicket struct {Pool,RunID string; StageIndex int; Canary bool}
func (f *Fleet) rolloutAdmissionLocked(r *replica,pool,model string)*rolloutTicket {
	run:=f.rollouts[pool]
	if run==nil || run.State!="running" || run.Qualification.waiting() || run.Model!=model {return nil}
	canary:=r.view.ID==run.Candidate
	if canary {run.Stage.Canary.Admitted++} else {run.Stage.Baseline.Admitted++}
	return &rolloutTicket{Pool:pool,RunID:run.ID,StageIndex:run.StageIndex,Canary:canary}
}
func (f *Fleet) recordRolloutOutcome(ticket *rolloutTicket,status int,callerEnded bool,latency time.Duration,now time.Time) {
	if ticket==nil {return}
	f.mu.Lock();defer f.mu.Unlock()
	run:=f.rollouts[ticket.Pool]
	if run==nil || run.State!="running" || run.ID!=ticket.RunID || run.StageIndex!=ticket.StageIndex {return}
	c:=&run.Stage.Baseline
	if ticket.Canary {c=&run.Stage.Canary}
	switch {
	case callerEnded:c.CallerCancelled++
	case status>=200 && status<300:c.Success++;c.headerSum+=float64(max(0,latency))/float64(time.Millisecond)
	default:c.Errors++
	}
	f.refreshRolloutsLocked(time.Now())
}
