package infrastructure

import (
 "sort"
 "time"
)

// Lifecycle qualification is an internal continuation of an acknowledged
// rollout/scaling window, not an additional public action or authorization.
type LifecycleQualification struct {
 Replica string `json:"replica"`
 State string `json:"state"`
 Reason string `json:"reason,omitempty"`
 RequestedAt time.Time `json:"requested_at"`
 FinishedAt *time.Time `json:"finished_at,omitempty"`
 stamp qualificationStamp
}
type qualificationLifecycle struct {
 kind, id, candidate string
 preflight bool
}
const lifecycleQualificationWait=3*time.Minute

func (f *Fleet) strictScheduling(pool string)*schedulingPool{
 s:=f.scheduler[pool];if s!=nil&&s.requireQualification(){return s};return nil
}
func newLifecycleQualification(r *replica,now time.Time)*LifecycleQualification{
 return &LifecycleQualification{Replica:r.view.ID,State:"pending",RequestedAt:now,stamp:qualificationIdentity(r)}
}
func (q *LifecycleQualification) waiting()bool{
 return q!=nil&&(q.State=="pending"||q.State=="checking")
}
func (q *LifecycleQualification) finish(state,reason string,now time.Time){
 if q==nil{return};q.State,q.Reason,q.FinishedAt=state,reason,&now
}
func (q *LifecycleQualification) snapshot()*LifecycleQualification{
 if q==nil{return nil};v:=*q;return &v
}
func (f *Fleet) qualificationReadyLocked(r *replica,model string,stamp qualificationStamp,now time.Time,state string)bool{
 return stamp.found&&qualificationIdentity(r)==stamp&&r.view.State==state&&!f.cordoned[r.view.Node]&&!r.view.Benchmarking&&ready(r.view,now)&&freshAt(r.view.ObservedAt,now,freshness)&&activationExactModel(r.view.Models,model)
}
func (f *Fleet) qualifiedBaselineCountLocked(r *replica,model string,now time.Time)int{
 s:=f.strictScheduling(r.view.Pool)
 if s==nil{return f.rolloutBaselineCount(r,model,now)}
 n:=0
 for _,other:=range f.replicas{
  v:=other.view
  if other!=r&&v.Node!=r.view.Node&&v.Pool==r.view.Pool&&activationExactModel(v.Models,model)&&!v.Benchmarking&&f.qualificationEvidenceReasonLocked(v.Pool,s,v.ID,now)==""{n++}
 }
 return n
}

// Only the exact live owner-approved operation may relax its own operation
// conflict. No other run, manual qualification or arbitrary drained member
// acquires this exception.
func (f *Fleet) lifecycleScopeValidLocked(pool string,l *qualificationLifecycle,now time.Time)bool{
 if l==nil{return true}
 s:=f.strictScheduling(pool);if s==nil||f.maintenanceLocked(){return false}
 switch l.kind{
 case "rollout":
  r:=f.rollouts[pool]
  if r==nil||r.ID!=l.id||r.State!="running"||r.Candidate!=l.candidate||r.qualificationRevision!=s.revision||f.rolloutGuardReason(r,now)!=""{return false}
  return l.preflight==r.Qualification.waiting()
 case "scaling":
  r:=f.scaling[pool]
  if r==nil||r.ID!=l.id||r.State!="running"||r.qualificationRevision!=s.revision||!now.Before(r.ExpiresAt)||f.scalingConflict()||r.policyRevision!=f.policyRevision(f.policy(pool))||r.Plan.MinReplicas<f.minimumReady(){return false}
  if l.preflight{
   q:=r.Qualification
   if !q.waiting()||q.Replica!=l.candidate||!now.Before(q.RequestedAt.Add(lifecycleQualificationWait)){return false}
   member:=f.qualificationReplicaLocked(pool,q.Replica)
   m,ok:=r.members[q.Replica]
   return ok&&member!=nil&&member.origin!=nil&&member.origin.String()==m.origin&&member.epoch==m.epoch&&m.state=="drained"&&f.replicaTuning(member).MaxInFlight==m.capacity&&f.qualificationReadyLocked(member,r.Model,q.stamp,now,"drained")&&!activationOwned(member)
  }
  return !r.Qualification.waiting()
 }
 return false
}

func (f *Fleet) qualificationRunCurrentLocked(run *QualificationRun,id string,stamp qualificationStamp,now time.Time)bool{
 if run.lifecycle!=nil{
  if !f.lifecycleScopeValidLocked(run.Pool,run.lifecycle,now){return false}
  if run.lifecycle.preflight&&id==run.lifecycle.candidate{
   return f.qualificationReadyLocked(f.qualificationReplicaLocked(run.Pool,id),run.Model,stamp,now,"drained")
  }
 }
 return f.qualificationCurrentLocked(run.Pool,id,run.Model,stamp,now)
}

// Evidence checked while still drained is valid for precisely the controlled
// routing-only resume under this mutex. Normal/manual resume always invalidates
// qualification. No engine lifecycle, configuration or observation changes
// are masked.
func (f *Fleet) qualifiedResumeLocked(s *schedulingPool,report *QualificationRun,r *replica,now time.Time)bool{
 l:=report.lifecycle
 if l==nil||!l.preflight||r==nil||r.view.ID!=l.candidate||!f.lifecycleScopeValidLocked(report.Pool,l,now)||s.revision!=report.Revision||r.view.InFlight!=0||!r.view.Metrics.Idle(){return false}
 ev,ok:=s.qualificationEvidence[r.view.ID]
 ref:=s.policy.TokenAdmission.ReferenceReplica
 reference:=s.qualificationEvidence[ref]
 if !ok||ev.revision!=s.revision||ev.referenceStamp!=reference.stamp||ev.signature!=reference.signature||!now.Before(ev.checkedAt.Add(qualificationTTL))||!f.qualificationRunCurrentLocked(report,r.view.ID,ev.stamp,now)||f.qualificationEvidenceReasonLocked(report.Pool,s,ref,now)!=""{return false}
 view:=*r;view.view.State="active"
 if f.replicaRoutingReason(&view,now)!=""||f.schedulerPressureReason(r,s,now)!=""||f.poolAtCapacity(report.Pool){return false}
 if _,err:=f.actionLocked(r,"resume",OperationOrigin{Source:"qualification"});err!=nil{return false}
 ev.stamp=qualificationIdentity(r)
 s.qualificationEvidence[r.view.ID]=ev
 for i:=range report.Results{if report.Results[i].Replica==r.view.ID{report.Results[i].stamp=ev.stamp}}
 return true
}

func (f *Fleet) finishLifecycleQualificationLocked(s *schedulingPool,report *QualificationRun,now time.Time){
 l:=report.lifecycle
 if l==nil||!l.preflight{return}
 var q *LifecycleQualification
 var admit func()
 var fail func(string)
 switch l.kind{
 case "rollout":
  run:=f.rollouts[report.Pool];if run==nil||run.ID!=l.id||run.State!="running"{return}
  q=run.Qualification
  admit=func(){
   r:=f.rolloutReplica(run)
   run.Stage=RolloutStage{Percent:rolloutPercents[0],StartedAt:now}
   run.Message="qualification passed; first canary stage started"
   r.activation.State,r.activation.Message="activated","routing controlled by qualified canary rollout"
  }
  fail=func(reason string){f.rollbackRolloutLocked(run,reason,now)}
 case "scaling":
  run:=f.scaling[report.Pool];if run==nil||run.ID!=l.id||run.State!="running"{return}
  q=run.Qualification
  admit=func(){
   r:=f.qualificationReplicaLocked(run.Pool,l.candidate)
   m:=run.members[l.candidate];m.state,m.added=r.view.State,true;run.members[l.candidate]=m
   run.Active++;run.Capacity+=m.capacity
   if limit:=f.policy(run.Pool).MaxInFlight;limit>0{run.Capacity=min(run.Capacity,limit)}
   run.Events=append(run.Events,ScalingEvent{At:now,Action:"resume",Replica:l.candidate})
   if len(run.Events)>32{run.Events=run.Events[len(run.Events)-32:]}
   run.lastAction,run.samples=now,0
   run.Message="qualification passed; warm replica added to routing"
  }
  fail=func(reason string){run.State,run.Message="suspended",reason}
 default:return
 }
 if !q.waiting(){return}
 if report.State=="failed"{
  q.finish("failed","synthetic qualification failed; replica remains drained",now)
  fail(q.Reason);return
 }
 if !f.lifecycleScopeValidLocked(report.Pool,l,now){
  q.finish("failed","operation or replica changed during qualification",now)
  fail(q.Reason);return
 }
 if report.State=="incomplete"{
  q.State,q.Reason="pending","check incomplete; waiting for next bounded attempt";return
 }
 r:=f.qualificationReplicaLocked(report.Pool,l.candidate)
 if l.kind=="scaling"{
  // Revalidate the approved inventory before changing routing membership.
  run:=f.scaling[report.Pool]
  if !f.scalingQualifiedInventoryLocked(run,now){
   q.finish("failed","approved inventory or qualification changed",now);fail(q.Reason);return
  }
 }
 if !f.qualifiedResumeLocked(s,report,r,now){
  q.finish("failed","qualification or resume guard changed; replica remains drained",now);fail(q.Reason);return
 }
 q.finish("passed","qualified and admitted to controlled routing",now)
 admit()
}

// Count only qualified active capacity. The original reference stays active,
// and the window never automatically drains it.
func (f *Fleet) scalingQualifiedInventoryLocked(run *ScalingRun,now time.Time)bool{
 s:=f.strictScheduling(run.Pool)
 if s==nil{return true}
 if s.revision!=run.qualificationRevision{return false}
 count,active:=0,0
 for _,r:=range f.replicas{
  v:=r.view;if !r.visible()||v.Pool!=run.Pool{continue}
  m,ok:=run.members[v.ID]
  if !ok||r.origin==nil||r.origin.String()!=m.origin||r.epoch!=m.epoch||m.state!=v.State||m.capacity!=f.replicaTuning(r).MaxInFlight||!f.scalingMemberReady(r,run.Model,now){return false}
  count++
  if v.State=="active"{
   if f.qualificationEvidenceReasonLocked(run.Pool,s,v.ID,now)!=""{return false};active++
  }
 }
 return count==len(run.members)&&active>=run.Plan.MinReplicas&&active<=run.Plan.MaxReplicas
}

// Pending lifecycle requests get the same fleet cooldown and bounded probe
// worker. Existing auto-revalidation may renew active members during the exact
// approved operation, but no arbitrary standby probes or other conflicts.
func (f *Fleet) lifecycleQualificationWorkLocked(pool string,s *schedulingPool,now time.Time)(*qualificationLifecycle,[]string){
 if !s.requireQualification(){return nil,nil}
 var l *qualificationLifecycle
 var q *LifecycleQualification
 if r:=f.rollouts[pool];r!=nil&&r.State=="running"{
  l=&qualificationLifecycle{kind:"rollout",id:r.ID,candidate:r.Candidate,preflight:r.Qualification.waiting()};q=r.Qualification
 }else if r:=f.scaling[pool];r!=nil&&r.State=="running"{
  l=&qualificationLifecycle{kind:"scaling",id:r.ID,preflight:r.Qualification.waiting()};q=r.Qualification
  if l.preflight{l.candidate=q.Replica}
 }
 if l==nil||!f.lifecycleScopeValidLocked(pool,l,now){return nil,nil}
 if l.preflight{
  if q.State!="pending"{return nil,nil}
  return l,[]string{l.candidate}
 }
 if !s.qualificationRouting().AutoRevalidate{return nil,nil}
 ids:=[]string{}
 needed:=false
 for id:=range s.policy.Replicas{
  r:=f.qualificationReplicaLocked(pool,id)
  if !f.qualificationCurrentLocked(pool,id,s.policy.Replicas[id].Model,qualificationIdentity(r),now){continue}
  ids=append(ids,id)
  if f.qualificationEvidenceReasonLocked(pool,s,id,now)!=""||!now.Before(s.qualificationEvidence[id].checkedAt.Add(qualificationTTL-qualificationRenewal)){needed=true}
 }
 if !needed{return nil,nil}
 sort.Strings(ids);return l,ids
}

func (f *Fleet) markLifecycleCheckingLocked(pool string,l *qualificationLifecycle){
 if !l.preflight{return}
 if l.kind=="rollout"{f.rollouts[pool].Qualification.State="checking"}else{f.scaling[pool].Qualification.State="checking"}
}

// A pending scale-out owns only its approved standby. Explicitly stopping the
// scaling window releases ownership; an already started probe still accounts
// for its in-flight slot and cannot publish a late resume.
func (f *Fleet) scalingQualificationOwned(r *replica)bool{
 run:=f.scaling[r.view.Pool]
 return run!=nil&&run.State=="running"&&run.Qualification.waiting()&&run.Qualification.Replica==r.view.ID
}
