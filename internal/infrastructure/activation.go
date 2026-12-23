package infrastructure

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

const activationVerificationTTL = 60*time.Second

// A wizard is deliberately limited to dedicated registered profiles and the
// operator's exact, opted-in benchmark model. Browser prompts, commands,
// credentials, engine URLs and arbitrary model IDs are never accepted.
type ActivationDraft struct {
	RunID string `json:"run_id,omitempty"`
	Acknowledge bool `json:"acknowledge"`
	// AcceptDowntime confirms a rollback that leaves the pool nothing to serve its model with.
	AcceptDowntime bool `json:"accept_downtime,omitempty"`
}
type ActivationRequest struct {
	Draft ActivationDraft `json:"draft"`
	ExpectedOrigin string `json:"expected_origin"`
	Actor string `json:"-"`
}
func (r ActivationRequest) origin() OperationOrigin {return OperationOrigin{Actor:r.Actor,Source:"activation"}}
type ActivationRun struct {
	ID string `json:"id"`
	Model string `json:"model"`
	State string `json:"state"`
	Message string `json:"message"`
	StartedAt time.Time `json:"started_at"`
	StartedByWizard bool `json:"started_by_wizard"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
	SmokePassed bool `json:"smoke_passed"`
	SmokeLatencyMS *float64 `json:"smoke_latency_ms,omitempty"`
	verifiedEpoch uint64
}
type ActivationTarget struct {
	ID string `json:"id"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	Model string `json:"model"`
	ReplicaState string `json:"replica_state"`
	Ready bool `json:"ready"`
	ObservedAt time.Time `json:"observed_at"`
	ExactModelObserved bool `json:"exact_model_observed"`
	IdleObserved bool `json:"idle_observed"`
	InFlight int `json:"in_flight"`
	LastInPool bool `json:"last_in_pool,omitempty"`
	CanStart bool `json:"can_start"`
	CanPrepare bool `json:"can_prepare"`
	CanVerify bool `json:"can_verify"`
	CanActivate bool `json:"can_activate"`
	CanRollback bool `json:"can_rollback"`
	CanCancel bool `json:"can_cancel"`
	Reason string `json:"reason,omitempty"`
	Run *ActivationRun `json:"run,omitempty"`
}
type ActivationView struct {
	SchemaVersion int `json:"schema_version"`
	Targets []ActivationTarget `json:"targets"`
}

func ValidActivationAction(id,action string,d ActivationDraft) bool {
	if !nodeID.MatchString(id) || !d.Acknowledge {return false}
	switch action {
	case "start","prepare":return d.RunID==""
	case "verify","activate","rollback","cancel":return ValidIncidentID(d.RunID)
	}
	return false
}

func activationOwned(r *replica) bool {
	if r.activation==nil {return false}
	switch r.activation.State {
	case "activated","cancelled","rolled_back","routing_drained":return false
	case "routing_draining":return r.view.State!="drained"
	default:return true
	}
}
func activationEngineSupported(kind string)bool {
	for _,e:=range engines.Registry(){if e.Name==kind{return e.MetricContract}}
	return false
}
func activationExactModel(models []string,model string)bool {return len(models)==1 && models[0]==model}
func (f *Fleet) activationMaintenance() bool {
	run:=f.currentMaintenance()
	return run!=nil && !maintenanceTerminal(run.State)
}

// Lock-held check shared with the UI and action handler. No I/O.
func (f *Fleet) activationBaseReason(r *replica) string {
	v:=r.view
	switch {
	case f.rolloutOwned(r)||f.scalingQualificationOwned(r):return "canary rollout or scaling qualification owns replica"
	case !r.profile || !r.registered:return "registered dedicated deployment profile required"
	case !placementLabel(v.BenchmarkModel,512) || v.BenchmarkModel!=r.spec.BenchmarkModel:return "enable analytics.benchmark and configure an exact benchmark_model for smoke testing"
	case !activationEngineSupported(v.Engine):return "engine adapter cannot establish idle request metrics"
	case f.activationMaintenance():return "fleet maintenance window is active"
	case f.cordoned[v.Node]:return "node is cordoned"
	case v.InFlight!=0 || v.Benchmarking:return "replica has in-flight work"
	case changingLifecycle(v.State) || v.State=="draining":return "replica lifecycle or drain is in progress"
	}
	return ""
}

func (f *Fleet) activationResumeReason(r *replica,now time.Time) string {
	run,v:=r.activation,r.view
	if why:=f.activationBaseReason(r);why!="" {return why}
	if run==nil || run.State!="verified" || !run.SmokePassed || run.VerifiedAt==nil ||
		!freshAt(*run.VerifiedAt,now,activationVerificationTTL) || run.verifiedEpoch!=r.epoch {
		return "verification missing, expired or changed; run verification again"
	}
	if v.State!="drained" || !v.Ready || !freshAt(v.ObservedAt,now,freshness) ||
		!activationExactModel(v.Models,run.Model) || !v.Metrics.Idle() {
		return "fresh exact single-model discovery and idle engine required"
	}
	if block:=r.evidenceBlock(now);block.blocked() {return block.message}
	// Test existing routing policy on a local copy; do not mutate admissions.
	candidate:=*r
	candidate.view.State="active"
	if why:=f.replicaRoutingReason(&candidate,now);why!="" {return "routing policy blocks activation: "+why}
	if f.poolAtCapacity(v.Pool) {return "pool admission limit reached"}
	return ""
}

func (f *Fleet) activationTargetLocked(r *replica,now time.Time) ActivationTarget {
	v:=r.view
	t:=ActivationTarget{ID:v.ID,Node:v.Node,Pool:v.Pool,Engine:v.Engine,Model:v.BenchmarkModel,
		ReplicaState:v.State,Ready:v.Ready && freshAt(v.ObservedAt,now,freshness),ObservedAt:v.ObservedAt,InFlight:v.InFlight,LastInPool:f.lastInPool(r,now)}
	t.ExactModelObserved=t.Ready && activationExactModel(v.Models,t.Model)
	t.IdleObserved=t.Ready && v.Metrics.Idle()
	t.Reason=f.activationBaseReason(r)
	base:=t.Reason==""
	owned:=activationOwned(r)
	machine:=f.machineBlock(v.Node)
	if r.activation!=nil {
		copy:=*r.activation
		if copy.State=="routing_draining" && v.State=="drained" {copy.State,copy.Message="routing_drained","routing drained; no process stop was performed"}
		t.Run=&copy
	}
	if !owned {
		t.CanPrepare=base && v.State=="drained"
		t.CanStart=base && (v.State=="stopped" || (v.State=="drained" && !t.Ready)) && v.CanStart && v.CanStop
		if t.CanStart {
			if block:=f.transitionBlock(r,"start",now);block.blocked() {t.CanStart,t.Reason=false,block.message}
		}
		if t.Reason=="" && !t.CanPrepare && !t.CanStart && v.State!="active" {t.Reason="profile must be drained, or stopped with operator start and stop scripts"}
	}
	if run:=r.activation;run!=nil {
		idleState:=!changingLifecycle(v.State) && v.State!="draining" && v.InFlight==0 && !v.Benchmarking
		switch run.State {
		case "awaiting_verification","verification_failed","verified":
			t.CanVerify=base && v.State=="drained" && !f.poolAtCapacity(v.Pool)
			t.CanActivate=f.activationResumeReason(r,now)==""
			if t.Reason=="" && run.State=="verified" && !t.CanActivate {t.Reason=f.activationResumeReason(r,now)}
			t.CanCancel=idleState
			t.CanRollback=base && idleState && run.StartedByWizard && v.State=="drained" && v.CanStop && !machine.blocked()
		case "start_failed","rollback_failed":
			t.CanCancel=idleState
			t.CanRollback=base && idleState && run.StartedByWizard && v.State=="drained" && v.CanStop && !machine.blocked()
		case "activated":
			// After production admission has opened, rollback only drains;
			// an engine stop is a separate explicitly authorized operation.
			t.CanRollback=!f.rolloutOwned(r) && !f.scalingQualificationOwned(r) && !f.activationMaintenance() && v.State=="active"
		}
	}
	return t
}

func (f *Fleet) ActivationView() ActivationView {
	out:=ActivationView{SchemaVersion:1,Targets:[]ActivationTarget{}}
	if f==nil {return out}
	f.mu.Lock();defer f.mu.Unlock()
	now:=time.Now().UTC()
	for _,r:=range f.replicas {if r.profile && r.registered {out.Targets=append(out.Targets,f.activationTargetLocked(r,now))}}
	return out
}

func (f *Fleet) ActivationAction(id,action string,req ActivationRequest)(ActivationTarget,int,error) {
	if !ValidActivationAction(id,action,req.Draft) {return ActivationTarget{},400,errors.New("invalid activation action or acknowledgement")}
	if f==nil {return ActivationTarget{},409,errors.New("activation controller unavailable")}
	f.mu.Lock();defer f.mu.Unlock()
	now:=time.Now().UTC()
	var r *replica
	for _,x:=range f.replicas {if x.profile && x.registered && x.view.ID==id {r=x;break}}
	if r==nil {return ActivationTarget{},404,errors.New("registered profile not found")}
	if f.rolloutOwned(r)||f.scalingQualificationOwned(r) {return ActivationTarget{},409,errors.New("canary rollout or scaling qualification owns replica")}
	if r.origin==nil || r.origin.String()!=req.ExpectedOrigin {return ActivationTarget{},409,errors.New("profile origin changed; refresh inventory")}
	v:=&r.view
	t:=f.activationTargetLocked(r,now)
	run:=r.activation
	isNew:=action=="start" || action=="prepare"
	if !isNew && (run==nil || run.ID!=req.Draft.RunID) {return t,409,errors.New("activation session changed; refresh")}
	switch action {
	case "start","prepare":
		if (action=="start" && !t.CanStart) || (action=="prepare" && !t.CanPrepare) {return t,409,errors.New("activation preflight blocked; inspect current profile and node state")}
		run=&ActivationRun{ID:rand.Text(),Model:r.spec.BenchmarkModel,State:"awaiting_verification",Message:"profile remains drained; verify exact model and smoke test",StartedAt:now}
		r.activation=run
		r.requireReady=true
		if action=="start" {
			run.State,run.Message,run.StartedByWizard="starting","running operator start script; traffic stays disabled",true
			if _,err:=f.actionLocked(r,"start",req.origin());err!=nil {r.activation=nil;return t,409,err}
		}
	case "verify":
		if !t.CanVerify {return t,409,errors.New("verification blocked; check drained state, pool capacity and maintenance")}
		// Reserve exactly one normal pool/replica admission for the isolated
		// smoke test while the replica remains drained. No customer routing.
		r.epoch++
		run.State,run.Message="verifying","checking health, exact model, fresh idle and bounded inference"
		run.VerifiedAt,run.SmokeLatencyMS,run.SmokePassed=nil,nil,false
		v.Benchmarking=true
		r.benchmarkSlots=1
		v.InFlight++
		go f.verifyActivation(r,run,r.epoch)
	case "activate":
		if why:=f.activationResumeReason(r,now);why!="" {return t,409,errors.New(why)}
		if status,err:=f.actionLocked(r,"resume",req.origin());err!=nil {return t,status,err}
		run.State,run.Message="activated","verified replica admitted under existing pool policy"
	case "rollback":
		if !t.CanRollback {return t,409,errors.New("rollback blocked; inspect lifecycle and maintenance")}
		if run.State=="activated" {
			if t.LastInPool && !req.Draft.AcceptDowntime {return t,409,lastReplicaBlock.err()}
			if status,err:=f.actionLocked(r,"drain",req.origin());err!=nil {return t,status,err}
			run.State,run.Message="routing_draining","draining routing; existing requests may finish, engine remains running"
			if v.State=="drained" {run.State,run.Message="routing_drained","routing drained; engine remains running"}
		} else {
			run.State,run.Message="rolling_back","safe stop requested using existing fresh idle checks; routing remains drained"
			if status,err:=f.actionLocked(r,"stop",req.origin());err!=nil {run.State,run.Message="rollback_failed","stop could not be started; replica remains drained";return t,status,err}
		}
	case "cancel":
		if !t.CanCancel {return t,409,errors.New("wait for in-progress action before cancelling")}
		run.State,run.Message="cancelled","wizard cancelled; routing remains drained; no stop was performed"
	}
	return f.activationTargetLocked(r,time.Now().UTC()),200,nil
}

// Called after legacy lifecycle completion, holding the same Fleet lock.
func activationLifecycleCompleted(r *replica,action,msg string) {
	run:=r.activation
	if run==nil {return}
	switch {
	case action=="start" && run.State=="starting":
		if msg=="" {run.State,run.Message="awaiting_verification","start completed; wait for engine and verify while drained"} else {run.State,run.Message="start_failed","start failed or timed out; routing remains drained"}
	case action=="stop" && run.State=="rolling_back":
		if msg=="" {run.State,run.Message="rolled_back","engine stopped safely; routing remains disabled"} else {run.State,run.Message="rollback_failed","safe stop refused or failed; replica remains drained; inspect engine"}
	}
}

func probeActivation(ctx context.Context,r *replica,model string)(engines.Metrics,error) {
	if r.adapter.Health(ctx)!=nil {return engines.Metrics{},errors.New("engine health check failed")}
	models,err:=r.adapter.Models(ctx)
	if err!=nil || !activationExactModel(models,model) {return engines.Metrics{},errors.New("health requires exactly the operator-configured single model")}
	m,err:=r.adapter.Metrics(ctx)
	if err!=nil || !m.Idle() {return engines.Metrics{},errors.New("engine idle cannot be confirmed; no further inference sent")}
	return m,nil
}

func (f *Fleet) activationSmokeAllowed(r *replica,run *ActivationRun,epoch uint64)bool {
	v:=r.view
	p:=f.policy(v.Pool)
	return r.activation==run && run.State=="verifying" && r.epoch==epoch && r.visible() &&
		v.State=="drained" && v.Benchmarking && v.InFlight==1 && !f.cordoned[v.Node] &&
		!f.activationMaintenance() && (p.MaxInFlight==0 || f.poolInFlight(v.Pool)<=p.MaxInFlight)
}

func (f *Fleet) verifyActivation(r *replica,run *ActivationRun,epoch uint64) {
	ctx,cancel:=context.WithTimeout(f.ctx,45*time.Second)
	defer cancel()
	msg:=""
	var sample BenchmarkSample
	var metrics engines.Metrics
	if _,err:=probeActivation(ctx,r,run.Model);err!=nil {msg=err.Error()}
	f.mu.Lock()
	allowed:=f.activationSmokeAllowed(r,run,epoch)
	f.mu.Unlock()
	if msg=="" && !allowed {msg="verification interrupted by changed fleet state"}
	if msg=="" {
		sample=f.benchmarkRequestWith(ctx,r,"Reply with a short greeting.",16,20*time.Second)
		if sample.Error!="" {msg="synthetic inference failed: "+sample.Error}
	}
	if msg=="" {
		var err error
		f.awaitIdle(ctx,r)
		metrics,err=probeActivation(ctx,r,run.Model)
		if err!=nil {msg="post-inference verification failed: "+err.Error()}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	allowed=f.activationSmokeAllowed(r,run,epoch)
	f.endBenchmarkLocked(r)
	if r.activation!=run {return}
	if msg=="" && (!allowed || r.epoch!=epoch || ctx.Err()!=nil) {msg="verification invalidated by changed fleet state or timeout"}
	if msg!="" {
		run.State,run.Message="verification_failed",msg
		return
	}
	now:=time.Now().UTC()
	// Store only bounded evidence (never prompt, response text or credentials).
	run.State,run.Message="verified","single exact model, health, idle, and smoke test passed; confirm routing separately"
	run.SmokePassed,run.SmokeLatencyMS,run.VerifiedAt,run.verifiedEpoch=true,&sample.LatencyMS,&now,r.epoch
	r.view.Ready,r.view.ObservedAt,r.view.Models=true,now,[]string{run.Model}
	r.view.Capabilities=engines.Capabilities{Health:true,Discovery:true}
	r.view.Capabilities.Observe(metrics)
	r.view.Metrics=metrics
}
