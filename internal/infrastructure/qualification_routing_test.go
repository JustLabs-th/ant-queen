package infrastructure

import (
 "context"
 "testing"
 "time"
)

func configureQualificationRouting(f *Fleet,required,auto bool){
 f.mu.Lock();defer f.mu.Unlock()
 s:=f.scheduler["pool"]
 s.policy.TokenAdmission.QualificationRouting=&QualificationRoutingConfig{RequirePassed:required,AutoRevalidate:auto}
 cap:=s.policy.Replicas["r0"];cap.MaxOutputTokens=8;s.policy.Replicas["r0"]=cap
}
func resetQualificationCooldown(f *Fleet){
 f.mu.Lock();defer f.mu.Unlock()
 f.lastQualification=time.Now().Add(-3*time.Minute)
 if run:=f.scheduler["pool"].qualification;run!=nil{run.StartedAt=f.lastQualification}
}
func qualificationAdmission(t *testing.T,f *Fleet,output,want int,id string){
 t.Helper()
 r,_,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",output,"hello"))
 if r!=nil{defer f.release(r)}
 if status!=want||(want==200&&(r==nil||r.view.ID!=id))||(want!=200&&r!=nil){t.Fatalf("admission: status %d, replica %v, want %d %s",status,r,want,id)}
}
func TestQualificationRoutingFailClosed(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,false);configureQualificationRouting(f,true,false)
 qualificationAdmission(t,f,20,503,"")
 if a.probes.Load()!=0{t.Fatal("customer input sent to unqualified reference")}
 beginQualification(t,f);if run:=waitQualification(t,f);run.State!="passed"{t.Fatal(run)}
 qualificationAdmission(t,f,20,200,"r1")
 // A same-count token mismatch revokes only that candidate.
 b.mode.Store(1);resetQualificationCooldown(f)
 beginQualification(t,f);if run:=waitQualification(t,f);run.State!="failed"{t.Fatal(run)}
 qualificationAdmission(t,f,20,503,"")
 qualificationAdmission(t,f,4,200,"r0")
 view:=f.SchedulingView().Pools[0];gate:=view.QualificationRouting
 if gate==nil||!gate.RequirePassed||gate.AutoRevalidate||!gate.Replicas[0].Passed||gate.Replicas[0].ValidUntil==nil||gate.Replicas[1].Passed{t.Fatal(gate)}
 action(t,f,"r0","drain",200);action(t,f,"r0","resume",200)
 n:=a.probes.Load();qualificationAdmission(t,f,4,503,"")
 if a.probes.Load()!=n{t.Fatal("stale reference received customer prompt")}
}
func TestQualificationRoutingReferenceChangeAndExpiry(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,false);configureQualificationRouting(f,true,true)
 f.reconcileQualification()
 if run:=waitQualification(t,f);run.State!="passed"||run.Source!="automatic"{t.Fatal(run)}
 qualificationAdmission(t,f,20,200,"r1")
 f.mu.Lock()
 s:=f.scheduler["pool"];ev:=s.qualificationEvidence["r1"];ev.checkedAt=time.Now().Add(-16*time.Minute);s.qualificationEvidence["r1"]=ev
 f.mu.Unlock()
 qualificationAdmission(t,f,20,503,"")
 resetQualificationCooldown(f);f.reconcileQualification()
 if run:=waitQualification(t,f);run.State!="passed"{t.Fatal(run)}
 qualificationAdmission(t,f,20,200,"r1")
 // A new stable reference token sequence must not reuse the prior baseline.
 a.mode.Store(1)
 // Enter the renewal window; a remote change that is not visible in health
 // observations is detected at the next scheduled synthetic comparison.
 f.mu.Lock();ref:=s.qualificationEvidence["r0"];ref.checkedAt=time.Now().Add(-14*time.Minute);s.qualificationEvidence["r0"]=ref;f.mu.Unlock()
 resetQualificationCooldown(f);f.reconcileQualification()
 if run:=waitQualification(t,f);run.State!="failed"{t.Fatal(run)}
 qualificationAdmission(t,f,20,503,"")
 qualificationAdmission(t,f,4,200,"r0")
 // Policy revisions invalidate both records even if the engines are unchanged.
 f.mu.Lock();s.revision++;f.mu.Unlock()
 n:=a.probes.Load();qualificationAdmission(t,f,4,503,"")
 if a.probes.Load()!=n{t.Fatal("obsolete policy evidence permitted probe")}
}
func TestQualificationRoutingAdvisoryAndBusy(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,false);configureQualificationRouting(f,false,true)
 qualificationAdmission(t,f,20,200,"r1")
 f.mu.Lock();r:=f.replicas[1];r.view.InFlight++;f.mu.Unlock()
 f.reconcileQualification()
 if f.SchedulingView().Pools[0].Qualification!=nil{t.Fatal("auto revalidation ran while inference active")}
 f.release(r)
 f.reconcileQualification()
 if run:=waitQualification(t,f);run.State!="passed"{t.Fatal(run)}
 n:=a.probes.Load()
 f.reconcileQualification()
 if a.probes.Load()!=n||f.SchedulingView().Pools[0].QualificationBusy{t.Fatal("cooldown or fresh evidence ignored")}
 // Advisory mode preserves original admission even on mismatch.
 b.mode.Store(2);resetQualificationCooldown(f);beginQualification(t,f)
 if run:=waitQualification(t,f);run.State!="failed"{t.Fatal(run)}
 qualificationAdmission(t,f,20,200,"r1")
}
func TestQualificationRoutingQueuedExpiry(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,false);configureQualificationRouting(f,true,false)
 beginQualification(t,f);if run:=waitQualification(t,f);run.State!="passed"{t.Fatal(run)}
 f.mu.Lock();r:=f.replicas[1];r.view.InFlight++;f.scheduler["pool"].policy.Tuning.WaitMS=2000;f.mu.Unlock()
 defer f.release(r)
 done:=make(chan int,1)
 go func(){
  selected,_,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",20,"queued"))
  if selected!=nil{f.release(selected)}
  done<-status
 }()
 deadline:=time.Now().Add(time.Second)
 for f.SchedulingView().Pools[0].Queued!=1&&time.Now().Before(deadline){time.Sleep(time.Millisecond)}
 if f.SchedulingView().Pools[0].Queued!=1{t.Fatal("request never queued")}
 f.mu.Lock();delete(f.scheduler["pool"].qualificationEvidence,"r1");f.mu.Unlock()
 select{case status:=<-done:if status!=503{t.Fatal(status)};case <-time.After(time.Second):t.Fatal("unqualified queue not released")}
 view:=f.SchedulingView().Pools[0]
 if view.Queued!=0||view.Trace[len(view.Trace)-1].Outcome!="qualification_required"{t.Fatal(view)}
}
