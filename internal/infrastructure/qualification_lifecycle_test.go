package infrastructure

import (
 "context"
 "crypto/rand"
 "testing"
 "time"
)

func lifecycleFleet(t *testing.T,a,b *qualifyEngine,rollout,render bool)(*Fleet,*replica,*replica){
 t.Helper()
 f:=qualificationFleet(t,a,b,render)
 configureQualificationRouting(f,true,false)
 // Give both replicas the same workload envelope for canary traffic.
 f.scheduler["pool"].policy.Replicas["r0"]=f.scheduler["pool"].policy.Replicas["r1"]
 r0,r1:=f.replicas[0],f.replicas[1]
 action(t,f,"r1","drain",200)
 beginQualification(t,f)
 if run:=waitQualification(t,f);run.Results[0].State!="passed"{t.Fatal(run)}
 resetQualificationCooldown(f)
 if rollout{
  r1.profile,r1.registered=true,true
  r1.spec.BenchmarkModel="model";r1.view.BenchmarkModel="model"
  now:=time.Now()
  r1.activation=&ActivationRun{ID:rand.Text(),State:"verified",Model:"model",SmokePassed:true,VerifiedAt:&now,verifiedEpoch:r1.epoch}
 }
 return f,r0,r1
}

func lifecycleView(t *testing.T,f *Fleet,r *replica)*RolloutRun{
 t.Helper()
 for _,target:=range f.RolloutView().Targets{if target.ID==r.view.ID&&target.Run!=nil{return target.Run}}
 t.Fatal("rollout view missing");return nil
}

func TestLifecycleQualifiedRollout(t *testing.T){
 f,stable,candidate:=lifecycleFleet(t,&qualifyEngine{},&qualifyEngine{},true,false)
 first:=callRollout(t,f,candidate,"start","",200).Run
 if first.Qualification==nil||first.Qualification.State!="pending"||first.Stage.Percent!=0||candidate.view.State!="drained"{t.Fatal(first)}
 callRollout(t,f,candidate,"advance",first.ID,409)
 callRollout(t,f,candidate,"promote",first.ID,409)
 if status,_:=f.Action(candidate.view.ID,"resume");status!=409{t.Fatal("manual resume bypassed preflight")}
 qualificationAdmission(t,f,4,200,stable.view.ID)
 f.reconcileQualification()
 if report:=waitQualification(t,f);report.State!="passed"||report.Source!="rollout"{t.Fatal(report)}
 run:=lifecycleView(t,f,candidate)
 if run.Qualification.State!="passed"||run.Stage.Percent!=5||candidate.view.State!="active"{t.Fatal(run)}
 for i:=0;i<20;i++{
  r,ticket,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",4,"hello"))
  if status!=200||ticket==nil{t.Fatal(status,ticket)}
  f.release(r);f.recordRolloutOutcome(ticket,200,false,time.Millisecond,time.Now())
 }
 run=lifecycleView(t,f,candidate)
 if run.Stage.Canary.Admitted!=1||run.Stage.Baseline.Admitted!=19{t.Fatal(run.Stage)}
 // Expired candidate evidence must trigger existing safe drain and rollback.
 f.mu.Lock()
 ev:=f.scheduler["pool"].qualificationEvidence[candidate.view.ID];ev.checkedAt=time.Now().Add(-16*time.Minute);f.scheduler["pool"].qualificationEvidence[candidate.view.ID]=ev
 candidate.view.InFlight++
 f.mu.Unlock()
 f.reconcileQualification()
 run=lifecycleView(t,f,candidate)
 if run.State!="rolled_back"||candidate.view.State!="draining"{t.Fatal(run,candidate.view)}
 f.release(candidate)
 if candidate.view.State!="drained"{t.Fatal("in-flight request was not drained safely")}
}

func TestLifecycleRolloutMismatchAndCancel(t *testing.T){
 for _,cancel:=range []bool{false,true}{
  t.Run(map[bool]string{false:"mismatch",true:"rollback_during_probe"}[cancel],func(t *testing.T){
   a,b:=&qualifyEngine{},&qualifyEngine{}
   if cancel{b.entered,b.release=make(chan struct{}),make(chan struct{})}
   f,stable,candidate:=lifecycleFleet(t,a,b,true,false)
   if cancel{defer func(){select{case <-b.release:default:close(b.release)}}()}else{b.mode.Store(1)}
   first:=callRollout(t,f,candidate,"start","",200).Run
   f.reconcileQualification()
   if cancel{
    select{case <-b.entered:case <-time.After(3*time.Second):t.Fatal("candidate probe not started")}
    callRollout(t,f,candidate,"rollback",first.ID,200)
    close(b.release)
   }
   waitQualification(t,f)
   run:=lifecycleView(t,f,candidate)
   want:="failed";if cancel{want="cancelled"}
   if run.State!="rolled_back"||run.Qualification.State!=want||candidate.view.State!="drained"||candidate.view.InFlight!=0{t.Fatal(run,candidate.view)}
   qualificationAdmission(t,f,4,200,stable.view.ID)
  })
 }
}

func requestScaleOut(t *testing.T,f *Fleet,stable,candidate *replica)*ScalingRun{
 t.Helper()
 p:=ScalingPlan{MinReplicas:1,MaxReplicas:2,HighPercent:80,LowPercent:30,CooldownSeconds:30,WindowMinutes:5}
 _,status,err:=f.ScalingAction("pool","start",ScalingRequest{Draft:ScalingDraft{Plan:&p,Acknowledge:true},Origins:map[string]string{stable.view.ID:stable.origin.String(),candidate.view.ID:candidate.origin.String()}})
 if status!=200||err!=nil{t.Fatal(status,err)}
 f.mu.Lock();run:=f.scaling["pool"];run.lastAction=time.Now().Add(-time.Minute);stable.view.InFlight=1;f.mu.Unlock()
 for i:=0;i<3;i++{
  f.mu.Lock();now:=time.Now();stable.view.ObservedAt,candidate.view.ObservedAt=now,now;f.mu.Unlock()
  f.reconcileScaling(now)
 }
 f.mu.Lock();stable.view.InFlight=0;f.mu.Unlock()
 if run.Qualification==nil||run.Qualification.State!="pending"||candidate.view.State!="drained"||run.Active!=1||len(run.Events)!=0{t.Fatal(run)}
 return run
}

func TestLifecycleQualifiedScaling(t *testing.T){
 for _,mode:=range []string{"passed","mismatch","cancel"}{
  t.Run(mode,func(t *testing.T){
   a,b:=&qualifyEngine{},&qualifyEngine{}
   if mode=="cancel"{b.entered,b.release=make(chan struct{}),make(chan struct{})}
   f,stable,candidate:=lifecycleFleet(t,a,b,false,false)
   if mode=="cancel"{defer func(){select{case <-b.release:default:close(b.release)}}()}
   run:=requestScaleOut(t,f,stable,candidate)
   if status,_:=f.Action(candidate.view.ID,"resume");status!=409{t.Fatal("scale-out qualification ownership bypass")}
   if mode=="mismatch"{b.mode.Store(1)}
   f.reconcileQualification()
   if mode=="cancel"{
    select{case <-b.entered:case <-time.After(3*time.Second):t.Fatal("candidate probe not started")}
    if _,status,_:=f.ScalingAction("pool","stop",ScalingRequest{Draft:ScalingDraft{RunID:run.ID,Acknowledge:true}});status!=200{t.Fatal(status)}
    close(b.release)
   }
   waitQualification(t,f)
   if mode=="passed"{
    if run.Qualification.State!="passed"||run.Active!=2||len(run.Events)!=1||candidate.view.State!="active"{t.Fatal(run)}
    f.mu.Lock();why:=f.qualificationEvidenceReasonLocked("pool",f.scheduler["pool"],candidate.view.ID,time.Now());f.mu.Unlock()
    if why!=""{t.Fatal("qualified resume did not preserve evidence",why)}
   }else{
    want:="suspended";if mode=="cancel"{want="stopped"}
    if run.State!=want||candidate.view.State!="drained"||run.Active!=1||len(run.Events)!=0{t.Fatal(run)}
   }
  })
 }
}

func TestLifecycleQualificationWaitTimeout(t *testing.T){
 f,stable,candidate:=lifecycleFleet(t,&qualifyEngine{},&qualifyEngine{},false,false)
 run:=requestScaleOut(t,f,stable,candidate)
 f.mu.Lock();run.Qualification.RequestedAt=time.Now().Add(-4*time.Minute);f.mu.Unlock()
 f.reconcileScaling(time.Now())
 if run.State!="suspended"||run.Qualification.State!="failed"||candidate.view.State!="drained"{t.Fatal(run)}
}

func TestLifecycleAutoRenewalAndRenderPreflight(t *testing.T){
 f,_,candidate:=lifecycleFleet(t,&qualifyEngine{},&qualifyEngine{},true,true)
 callRollout(t,f,candidate,"start","",200)
 f.reconcileQualification()
 if report:=waitQualification(t,f);report.State!="passed"||report.Method!="render"{t.Fatal(report)}
 f.mu.Lock()
 s:=f.scheduler["pool"];s.policy.TokenAdmission.QualificationRouting.AutoRevalidate=true
 ev:=s.qualificationEvidence[candidate.view.ID];ev.checkedAt=time.Now().Add(-14*time.Minute);s.qualificationEvidence[candidate.view.ID]=ev
 stage:=f.rollouts["pool"].Stage.StartedAt
 f.mu.Unlock()
 resetQualificationCooldown(f);f.reconcileQualification()
 if report:=waitQualification(t,f);report.State!="passed"||report.Source!="rollout"{t.Fatal(report)}
 run:=lifecycleView(t,f,candidate)
 if run.State!="running"||run.Qualification.State!="passed"||!run.Stage.StartedAt.Equal(stage)||run.Stage.Percent!=5{t.Fatal("renewal reset the canary",run)}
}

func TestLifecyclePolicyChangeDuringProbe(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{entered:make(chan struct{}),release:make(chan struct{})}
 defer func(){select{case <-b.release:default:close(b.release)}}()
 f,stable,candidate:=lifecycleFleet(t,a,b,false,false)
 run:=requestScaleOut(t,f,stable,candidate)
 f.reconcileQualification()
 select{case <-b.entered:case <-time.After(3*time.Second):t.Fatal("candidate probe not started")}
 f.mu.Lock();f.scheduler["pool"].revision++;f.mu.Unlock()
 close(b.release)
 waitQualification(t,f)
 if run.State!="suspended"||run.Qualification.State!="failed"||candidate.view.State!="drained"||len(run.Events)!=0{t.Fatal(run)}
}
