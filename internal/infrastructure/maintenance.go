package infrastructure

import (
	"crypto/rand"
	"errors"
	"sort"
	"time"
)

const maintenanceHistoryLimit=16

type MaintenancePlan struct {
	Replicas []string `json:"replicas"`
	WindowMinutes int `json:"window_minutes"`
	DrainTimeoutSeconds int `json:"drain_timeout_seconds"`
	ReadyTimeoutSeconds int `json:"ready_timeout_seconds"`
}

func ValidateMaintenancePlan(p MaintenancePlan) error {
	if len(p.Replicas)<1 || len(p.Replicas)>16 || p.WindowMinutes<5 || p.WindowMinutes>120 ||
		p.DrainTimeoutSeconds<15 || p.DrainTimeoutSeconds>900 || p.ReadyTimeoutSeconds<30 || p.ReadyTimeoutSeconds>900 {
		return errors.New("invalid maintenance plan limits")
	}
	seen:=map[string]bool{}
	for _,id:=range p.Replicas {
		if !nodeID.MatchString(id) || seen[id] {return errors.New("invalid or duplicate replica ID")}
		seen[id]=true
	}
	return nil
}

type MaintenanceCandidate struct {
	Replica string `json:"replica"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	Eligible bool `json:"eligible"`
	Reason string `json:"reason,omitempty"`
	ModelCount int `json:"model_count"`
}

type MaintenanceStep struct {
	Replica string `json:"replica"`
	State string `json:"state"`
	Message string `json:"message,omitempty"`
	ModelCount int `json:"model_count"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	models []string
}

type MaintenanceRun struct {
	ID string `json:"id"`
	Actor string `json:"-"`
	Plan MaintenancePlan `json:"plan"`
	State string `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Current int `json:"current"`
	Steps []MaintenanceStep `json:"steps"`
	CancelRequested bool `json:"cancel_requested"`
	Message string `json:"message,omitempty"`
}

type MaintenanceView struct {
	Enabled bool `json:"enabled"`
	Locked bool `json:"locked"`
	MinReadyReplicas int `json:"min_ready_replicas"`
	Candidates []MaintenanceCandidate `json:"candidates"`
	Runs []MaintenanceRun `json:"runs"`
}

func (f *Fleet) maintenanceEnabled() bool {return f.cluster!=nil && f.cluster.RollingMaintenance}

func maintenanceTerminal(state string) bool {
	return state=="completed" || state=="failed" || state=="cancelled" || state=="expired"
}

func (f *Fleet) currentMaintenance() *MaintenanceRun {
	if len(f.maintenanceRuns)==0 {return nil}
	return f.maintenanceRuns[0]
}

// All maintenance state belongs to f.mu. No controller lock is held while
// waiting for in-flight SSE, polling engines, or executing lifecycle scripts.
func finishMaintenance(run *MaintenanceRun,state,message string,now time.Time) {
	run.State,run.Message=state,message
	run.FinishedAt=&now
	for i:=range run.Steps {run.Steps[i].models=nil}
	if run.Current<len(run.Steps) && run.Steps[run.Current].State!="pending" && run.Steps[run.Current].State!="completed" {
		s:=&run.Steps[run.Current]
		s.State,s.Message,s.FinishedAt=state,message,&now
	}
}

func (f *Fleet) expireMaintenanceWaiting(now time.Time) {
	run:=f.currentMaintenance()
	if run!=nil && (run.State=="awaiting_step" || run.State=="awaiting_restart") && !now.Before(run.ExpiresAt) {
		finishMaintenance(run,"expired","maintenance window ended; any drained replica remains drained",now)
	}
}

func (f *Fleet) maintenanceLocked() bool {
	f.expireMaintenanceWaiting(time.Now().UTC())
	run:=f.currentMaintenance()
	if run==nil {return false}
	switch run.State {
	case "draining","awaiting_restart","restarting","verifying":return true
	}
	return false
}

func (f *Fleet) findMaintenanceReplica(id string) *replica {
	for _,r:=range f.replicas {if r.visible() && r.view.ID==id {return r}}
	return nil
}

// Alternates must be eligible for production, on other nodes, and advertise
// every exact model ID. The check is conservative under current pool limits.
func (f *Fleet) maintenanceAlternates(r *replica,models []string,now time.Time) string {
	if len(models)==0 {return "no fresh model discovery"}
	if f.poolAtCapacity(r.view.Pool) {return "pool admission capacity reached"}
	for _,model:=range models {
		count:=0
		for _,other:=range f.replicas {
			if other==r || other.view.Node==r.view.Node || other.view.Pool!=r.view.Pool ||
				!f.cordonAlternate(other,model,now) {continue}
			count++
		}
		if count<f.minimumReady() {return "insufficient available matching replicas on other nodes"}
	}
	return ""
}

func (f *Fleet) maintenanceReason(r *replica,now time.Time) string {
	if !f.maintenanceEnabled() {return "rolling maintenance disabled"}
	if r==nil {return "replica is not registered"}
	v:=r.view
	switch {
	case v.State!="active":return "replica must be active"
	case f.cordoned[v.Node]:return "node is cordoned"
	case v.Benchmarking:return "benchmark is running"
	case !ready(v,now) || len(v.Models)==0:return "fresh health and model discovery required"
	case r.spec.Start=="" || r.spec.Stop=="":return "operator start and stop scripts required"
	case !v.Capabilities.Idle || !v.Metrics.IdleKnown():return "engine request gauges unavailable"
	case len(v.Models)>256:return "too many discovered models for bounded maintenance"
	}
	return f.maintenanceAlternates(r,v.Models,now)
}

func copyMaintenanceRun(run *MaintenanceRun) MaintenanceRun {
	v:=*run
	v.Plan.Replicas=append([]string{},run.Plan.Replicas...)
	v.Steps=append([]MaintenanceStep{},run.Steps...)
	for i:=range v.Steps {v.Steps[i].models=nil}
	return v
}

func (f *Fleet) MaintenanceView() MaintenanceView {
	v:=MaintenanceView{Candidates:[]MaintenanceCandidate{},Runs:[]MaintenanceRun{}}
	if f==nil {return v}
	f.mu.Lock()
	defer f.mu.Unlock()
	now:=time.Now().UTC()
	v.Enabled,v.MinReadyReplicas=f.maintenanceEnabled(),f.minimumReady()
	v.Locked=f.maintenanceLocked()
	if v.Enabled {
		for _,r:=range f.replicas {
			if !r.visible() {continue}
			reason:=f.maintenanceReason(r,now)
			v.Candidates=append(v.Candidates,MaintenanceCandidate{Replica:r.view.ID,Node:r.view.Node,Pool:r.view.Pool,Engine:r.view.Engine,Eligible:reason=="",Reason:reason,ModelCount:len(r.view.Models)})
		}
		sort.Slice(v.Candidates,func(i,j int)bool{return v.Candidates[i].Replica<v.Candidates[j].Replica})
	}
	for _,run:=range f.maintenanceRuns {v.Runs=append(v.Runs,copyMaintenanceRun(run))}
	return v
}

func (f *Fleet) CreateMaintenance(p MaintenancePlan) (MaintenanceRun,int,error) {
	if err:=ValidateMaintenancePlan(p);err!=nil {return MaintenanceRun{},400,err}
	f.mu.Lock()
	defer f.mu.Unlock()
	now:=time.Now().UTC()
	f.expireMaintenanceWaiting(now)
	if !f.maintenanceEnabled() {return MaintenanceRun{},409,errors.New("rolling maintenance disabled")}
	if f.runningRollout() {return MaintenanceRun{},409,errors.New("finish active canary rollouts before maintenance")}
	if run:=f.currentMaintenance();run!=nil && !maintenanceTerminal(run.State) {return MaintenanceRun{},409,errors.New("another maintenance window is active")}
	steps:=[]MaintenanceStep{}
	for _,id:=range p.Replicas {
		r:=f.findMaintenanceReplica(id)
		if reason:=f.maintenanceReason(r,now);reason!="" {return MaintenanceRun{},409,errors.New(id+": "+reason)}
		steps=append(steps,MaintenanceStep{Replica:id,State:"pending"})
	}
	p.Replicas=append([]string{},p.Replicas...)
	run:=&MaintenanceRun{ID:rand.Text(),Plan:p,State:"awaiting_step",CreatedAt:now,ExpiresAt:now.Add(time.Duration(p.WindowMinutes)*time.Minute),Steps:steps,Message:"preflight passed; confirm first drain"}
	f.maintenanceRuns=append([]*MaintenanceRun{run},f.maintenanceRuns...)
	if len(f.maintenanceRuns)>maintenanceHistoryLimit {f.maintenanceRuns=f.maintenanceRuns[:maintenanceHistoryLimit]}
	return copyMaintenanceRun(run),200,nil
}

func sameMaintenanceModels(a,b []string) bool {
	if len(a)==0 || len(a)!=len(b) {return false}
	// Discovery is deduplicated; compare as a set instead of depending on order.
	for _,m:=range a {if !exactModel(b,m) {return false}}
	return true
}

func (f *Fleet) MaintenanceAction(id,replicaID,action,actor string) (int,error) {
	if !ValidIncidentID(id) || !nodeID.MatchString(replicaID) || (action!="drain" && action!="restart") {
		return 400,errors.New("invalid maintenance step")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now:=time.Now().UTC()
	f.expireMaintenanceWaiting(now)
	if !f.maintenanceEnabled() {return 409,errors.New("rolling maintenance disabled")}
	run:=f.currentMaintenance()
	if run==nil || run.ID!=id {return 404,errors.New("maintenance window not found")}
	if run.Current>=len(run.Steps) || run.Steps[run.Current].Replica!=replicaID {return 409,errors.New("not the current maintenance step")}
	run.Actor=actor
	step:=&run.Steps[run.Current]
	r:=f.findMaintenanceReplica(replicaID)
	if r==nil {return 409,errors.New("replica is no longer registered")}
	switch action {
	case "drain":
		if run.State!="awaiting_step" {return 409,errors.New("maintenance is not awaiting a drain")}
		if reason:=f.maintenanceReason(r,now);reason!="" {return 409,errors.New(reason)}
		step.models=append([]string{},r.view.Models...)
		step.ModelCount=len(step.models)
		// A failed/cancelled workflow must still require fresh health for manual resume.
		r.requireReady=true
		if status,err:=f.actionLocked(r,"drain",OperationOrigin{Actor:run.Actor,Source:"maintenance"});err!=nil {return status,err}
		step.State,step.StartedAt="draining",&now
		run.State,run.Message="draining","waiting for all Queen admissions and fresh engine idle"
		go f.waitMaintenanceDrain(run,r,now.Add(time.Duration(run.Plan.DrainTimeoutSeconds)*time.Second))
		return 202,nil
	case "restart":
		if run.State!="awaiting_restart" {return 409,errors.New("maintenance is not awaiting restart")}
		if r.view.State!="drained" || r.view.InFlight!=0 || r.view.Benchmarking || f.cordoned[r.view.Node] ||
			!ready(r.view,now) || !r.view.Metrics.Idle() || !sameMaintenanceModels(step.models,r.view.Models) {
			return 409,errors.New("replica no longer has fresh idle and matching model observations")
		}
		if reason:=f.maintenanceAlternates(r,step.models,now);reason!="" {return 409,errors.New(reason)}
		step.State,run.State="restarting","restarting"
		run.Message="running operator-configured stop/start after fresh idle checks"
		status,err:=f.actionLocked(r,"restart",OperationOrigin{Actor:run.Actor,Source:"maintenance"})
		if err!=nil {
			step.State,run.State="awaiting_restart","awaiting_restart"
			return status,err
		}
		go f.waitMaintenanceRestart(run,r)
		return 202,nil
	}
	return 400,errors.New("invalid maintenance action")
}

func (f *Fleet) CancelMaintenance(id string) (int,error) {
	if !ValidIncidentID(id) {return 400,errors.New("invalid maintenance ID")}
	f.mu.Lock()
	defer f.mu.Unlock()
	now:=time.Now().UTC()
	f.expireMaintenanceWaiting(now)
	run:=f.currentMaintenance()
	if run==nil || run.ID!=id {return 404,errors.New("maintenance window not found")}
	if maintenanceTerminal(run.State) {return 409,errors.New("maintenance window already finished")}
	run.CancelRequested=true
	if run.State=="restarting" {
		// Never cancel a committed stop/start command. Wait for it to end,
		// then keep the target drained and do not advance or auto-resume.
		run.Message="cancellation requested; waiting for committed lifecycle to finish"
		return 202,nil
	}
	finishMaintenance(run,"cancelled","cancelled; any draining or drained replica requires manual recovery",now)
	return 200,nil
}

func (f *Fleet) maintenanceLifecycleGuard(r *replica) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	run:=f.currentMaintenance()
	if run==nil || run.State!="restarting" || run.Current>=len(run.Steps) || run.Steps[run.Current].Replica!=r.view.ID {return ""}
	now:=time.Now().UTC()
	if run.CancelRequested || !now.Before(run.ExpiresAt) || f.ctx.Err()!=nil {return "maintenance cancelled or window ended before stop"}
	return f.maintenanceAlternates(r,run.Steps[run.Current].models,now)
}

// Consume only existing fleet health polls. Invalidate any scrape that may
// have started before the final Queen admission was released.
func (f *Fleet) waitMaintenanceDrain(run *MaintenanceRun,r *replica,deadline time.Time) {
	ticker:=time.NewTicker(250*time.Millisecond)
	defer ticker.Stop()
	var barrier time.Time
	for {
		f.mu.Lock()
		now:=time.Now().UTC()
		if f.currentMaintenance()!=run || run.State!="draining" {f.mu.Unlock();return}
		switch {
		case f.ctx.Err()!=nil || run.CancelRequested:
			finishMaintenance(run,"cancelled","drain cancelled; no lifecycle command sent",now)
		case !now.Before(run.ExpiresAt):
			finishMaintenance(run,"expired","window ended while draining; no lifecycle command sent",now)
		case !now.Before(deadline):
			finishMaintenance(run,"failed","drain/idle timeout; no lifecycle command sent",now)
		case r.view.State=="drained" && r.view.InFlight==0:
			if barrier.IsZero() {
				clearIdleObservation(r)
				barrier=now
			} else if r.view.ObservedAt.After(barrier) && ready(r.view,now) && r.view.Metrics.Idle() &&
				sameMaintenanceModels(run.Steps[run.Current].models,r.view.Models) {
				run.State,run.Steps[run.Current].State="awaiting_restart","awaiting_restart"
				run.Message="drained with fresh idle observation; confirm restart after checking provider exclusivity"
			}
		}
		done:=run.State!="draining"
		f.mu.Unlock()
		if done {return}
		select {case <-f.ctx.Done():case <-ticker.C:}
	}
}

func (f *Fleet) maintenanceResumeReady(r *replica,models []string,now time.Time) bool {
	v:=r.view
	if !r.visible() || v.State!="drained" || v.InFlight!=0 || f.cordoned[v.Node] ||
		!ready(v,now) || !v.Metrics.Idle() || !sameMaintenanceModels(models,v.Models) || r.evidenceBlock(now).blocked() {return false}
	p:=f.policy(v.Pool)
	if p.MaxWaiting>0 && (!validGauge(v.Metrics.Waiting,false) || *v.Metrics.Waiting>=float64(p.MaxWaiting)) {return false}
	if p.MaxKVRatio>0 && (!validGauge(v.Metrics.KVCache,true) || *v.Metrics.KVCache>=p.MaxKVRatio) {return false}
	return true
}

func (f *Fleet) waitMaintenanceRestart(run *MaintenanceRun,r *replica) {
	ticker:=time.NewTicker(250*time.Millisecond)
	defer ticker.Stop()
	var verifyDeadline,lastGood time.Time
	good:=0
	for {
		f.mu.Lock()
		now:=time.Now().UTC()
		if f.currentMaintenance()!=run || (run.State!="restarting" && run.State!="verifying") {f.mu.Unlock();return}
		if run.State=="restarting" && !changingLifecycle(r.view.State) {
			switch {
			case run.CancelRequested || f.ctx.Err()!=nil:
				finishMaintenance(run,"cancelled","lifecycle ended; inspect and recover drained replica manually",now)
			case !now.Before(run.ExpiresAt):
				finishMaintenance(run,"expired","window ended during restart; replica left drained",now)
			case r.view.State!="drained" || r.view.Error!="":
				msg:=r.view.Error
				if msg=="" {msg="unexpected lifecycle state"}
				finishMaintenance(run,"failed",msg+"; replica not automatically resumed",now)
			default:
				run.State,run.Steps[run.Current].State="verifying","verifying"
				run.Message="waiting for two fresh matching health, discovery and idle observations"
				verifyDeadline=now.Add(time.Duration(run.Plan.ReadyTimeoutSeconds)*time.Second)
			}
		}
		if run.State=="verifying" {
			step:=&run.Steps[run.Current]
			switch {
			case run.CancelRequested || f.ctx.Err()!=nil:
				finishMaintenance(run,"cancelled","verification cancelled; replica left drained",now)
			case !now.Before(run.ExpiresAt):
				finishMaintenance(run,"expired","window ended during verification; replica left drained",now)
			case !now.Before(verifyDeadline):
				finishMaintenance(run,"failed","readiness/model/idle verification timed out; replica left drained",now)
			case !f.maintenanceResumeReady(r,step.models,now):
				good=0
				lastGood=time.Time{}
			case r.view.ObservedAt.After(lastGood):
				lastGood=r.view.ObservedAt
				good++
				if good>=2 {
					if _,err:=f.actionLocked(r,"resume",OperationOrigin{Actor:run.Actor,Source:"maintenance"});err!=nil {
						finishMaintenance(run,"failed","verified but resume refused; inspect replica",now)
					} else {
						step.State,step.Message,step.FinishedAt="completed","fresh readiness passed; resumed",&now
						step.models=nil
						run.Current++
						if run.Current==len(run.Steps) {
							finishMaintenance(run,"completed","all selected replicas verified and resumed",now)
						} else {
							run.State,run.Message="awaiting_step","replica resumed; confirm next drain"
						}
					}
				}
			}
		}
		done:=run.State!="restarting" && run.State!="verifying"
		f.mu.Unlock()
		if done {return}
		// A committed lifecycle remains owned until it ends, even if the
		// window expires. Existing lifecycle context bounds the script.
		<-ticker.C
	}
}
