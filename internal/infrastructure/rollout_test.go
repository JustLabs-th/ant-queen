package infrastructure

import (
 "context"
 "crypto/rand"
 "net/http"
 "net/http/httptest"
 "os"
 "path/filepath"
 "strings"
 "testing"
 "time"

 "ant-queen/internal/infrastructure/engines"
)

func testRolloutFleet(t *testing.T)(*Fleet,*replica,*replica){
 t.Helper()
 t.Setenv("TEST_ENGINE_KEY","engine-secret")
 chat:=func(w http.ResponseWriter,_ *http.Request){_,_=w.Write([]byte("{}"))}
 metrics:=func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"}
 old,next:=testEngine(t,"qwen/coder",chat,metrics),testEngine(t,"qwen/coder",chat,metrics)
 ctx,cancel:=context.WithCancel(context.Background());t.Cleanup(cancel)
 dir:=t.TempDir();if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
 f,err:=NewFleet(ctx,Config{
 Nodes:[]Node{{ID:"old",Kind:"nvidia",EngineURL:old.URL},{ID:"new",Kind:"nvidia",EngineURL:next.URL}},
 Replicas:[]ReplicaConfig{{ID:"stable",Node:"old",Pool:"coding",APIKeyEnv:"TEST_ENGINE_KEY"}},
 DeploymentProfiles:[]ReplicaConfig{{ID:"canary",Node:"new",Pool:"coding",APIKeyEnv:"TEST_ENGINE_KEY",BenchmarkModel:"qwen/coder",Start:"/opt/start",Stop:"/opt/stop"}},
 DeploymentRegistryPath:filepath.Join(dir,"deploy.json"),Analytics:&AnalyticsConfig{Benchmark:true},
 })
 if err!=nil {t.Fatal(err)}
 if status,err:=f.SetDeployment("canary",true);status!=200 || err!=nil {t.Fatal(status,err)}
 stable,candidate:=f.replicas[0],f.replicas[1]
 now:=time.Now();zero:=float64(0)
 for _,r:=range f.replicas {r.view.Ready=true;r.view.ObservedAt=now;r.view.Models=[]string{"qwen/coder"};r.view.Metrics=engines.Metrics{Running:&zero,Waiting:&zero}}
 stable.view.State="active"
 candidate.activation=&ActivationRun{ID:rand.Text(),Model:"qwen/coder",State:"verified",SmokePassed:true,VerifiedAt:&now,verifiedEpoch:candidate.epoch}
 return f,stable,candidate
}
var rolloutTestPlan=RolloutPlan{MinSamples:3,MinStageSeconds:10,MaxErrorPercent:5,MaxLatencyRatio:2,WindowMinutes:5}
func callRollout(t *testing.T,f *Fleet,r *replica,action,id string,want int)RolloutTarget{
 t.Helper()
 d:=RolloutDraft{RunID:id,Acknowledge:true}
 if action=="start"{p:=rolloutTestPlan;d.Plan=&p}
 v,status,err:=f.RolloutAction(r.view.ID,action,RolloutRequest{Draft:d,ExpectedOrigin:r.origin.String()})
 if status!=want || (err==nil)!=(want==200){t.Fatalf("%s: %d want %d (%v)",action,status,want,err)}
 return v
}
func rolloutObserve(t *testing.T,f *Fleet,candidate *replica,count,percent int,status int){
 t.Helper()
 canary:=0
 for i:=1;i<=count;i++ {
  for j:=0;j<2;j++ {f.PreviewRouting("coding","qwen/coder",false)}
  r,ticket:=f.admitModeTracked("coding","qwen/coder",false)
  if r==nil || ticket==nil {t.Fatalf("missing route/ticket %d",i)}
  code:=200
  if r==candidate {canary++;code=status}
  if canary>i*percent/100 {t.Fatal("prefix traffic cap exceeded")}
  f.recordRolloutOutcome(ticket,code,false,10*time.Millisecond,time.Now())
  f.release(r)
 }
 if canary!=count*percent/100 {t.Fatalf("got %d canary requests want %d",canary,count*percent/100)}
}
func TestRolloutStagesAndPromotion(t *testing.T){
 f,stable,candidate:=testRolloutFleet(t)
 v:=callRollout(t,f,candidate,"start","",200);id:=v.Run.ID
 callRollout(t,f,candidate,"advance",id,409)
 callRollout(t,f,candidate,"promote",id,409)
 callRollout(t,f,candidate,"rollback",rand.Text(),409)
 if status,_:=f.Action("canary","resume");status!=409 {t.Fatal("legacy lifecycle bypass")}
 if status,_:=f.SetDeployment("canary",false);status!=409 {t.Fatal("registry bypass")}
 for i,p:=range rolloutPercents {
  rolloutObserve(t,f,candidate,100,p,200)
  f.rollouts["coding"].Stage.StartedAt=time.Now().Add(-11*time.Second)
  v=f.RolloutView().Targets[0]
  if v.Run.Stage.Canary.Success!=int64(p)||v.Run.Stage.Canary.MeanHeaderMS==nil || *v.Run.Stage.Canary.MeanHeaderMS!=10 {t.Fatalf("bad metrics %+v",v.Run.Stage)}
  if i<3 {if !v.Run.CanAdvance || v.Run.CanPromote {t.Fatal("invalid gate")};v=callRollout(t,f,candidate,"advance",id,200);if len(v.Run.History)!=i+1 {t.Fatal("stage history lost")}} else {
    if !v.Run.CanPromote {t.Fatalf("promotion blocked: %s",v.Run.GateReason)}
    v=callRollout(t,f,candidate,"promote",id,200)
  }
 }
 if v.Run.State!="promoted" || candidate.view.State!="active" || stable.view.State!="active" {t.Fatal("promotion retired a replica")}
}
func TestRolloutDrainsPendingRequest(t *testing.T){
 f,stable,candidate:=testRolloutFleet(t)
 id:=callRollout(t,f,candidate,"start","",200).Run.ID
 rolloutObserve(t,f,candidate,19,5,200)
 r,ticket:=f.admitModeTracked("coding","qwen/coder",true)
 if r!=candidate || ticket==nil {t.Fatal("missing canary slot")}
 v:=callRollout(t,f,candidate,"rollback",id,200)
 if v.Run.State!="rolled_back" || candidate.view.State!="draining" || candidate.view.InFlight!=1 {t.Fatal("unsafe rollback")}
 for i:=0;i<25;i++ {r:=f.admit("coding","qwen/coder");if r!=stable {t.Fatal("canary admitted after rollback")};f.release(r)}
 f.release(candidate)
 if candidate.view.State!="drained"{t.Fatal("drain never finished")}
}
func TestRolloutAutomaticallyFailsClosed(t *testing.T){
 for _,reason:=range []string{"error","latency","baseline","epoch","expiry","policy"}{
  t.Run(reason,func(t *testing.T){
   f,stable,candidate:=testRolloutFleet(t)
   callRollout(t,f,candidate,"start","",200)
   run:=f.rollouts["coding"]
   switch reason{
   case "error":run.Stage.Canary.Errors=3
   case "latency":run.Stage.Canary.Success=3;run.Stage.Canary.headerSum=300;run.Stage.Baseline.Success=3;run.Stage.Baseline.headerSum=30
   case "baseline":stable.view.Ready=false
   case "epoch":candidate.epoch++
   case "expiry":run.ExpiresAt=time.Now().Add(-time.Second)
   case "policy":p:=f.policies["coding"];p.MaxInFlight=1;f.policies["coding"]=p
   }
   r:=f.admit("coding","qwen/coder")
   if r!=nil {f.release(r)}
   if r==candidate || run.State!="rolled_back" || candidate.view.State!="drained" {t.Fatalf("failed closed: %s %+v",reason,run)}
  })
 }
}
func TestRolloutPreflightAndHeaders(t *testing.T){
 f,stable,candidate:=testRolloutFleet(t)
 stable.view.Ready=false
 callRollout(t,f,candidate,"start","",409)
 stable.view.Ready=true
 candidate.activation.SmokePassed=false
 callRollout(t,f,candidate,"start","",409)
 candidate.activation.SmokePassed=true
 callRollout(t,f,candidate,"start","",200)
 for i:=0;i<20;i++ {
  req:=httptest.NewRequest(http.MethodPost,"/v1/chat/completions",strings.NewReader(`{"model":"qwen/coder"}`))
  w:=httptest.NewRecorder()
  f.Route(w,req,"coding")
  if w.Code!=200 {t.Fatalf("route %d: %d %s",i,w.Code,w.Body.String())}
 }
 s:=f.RolloutView().Targets[0].Run.Stage
 if s.Baseline.Success!=19 || s.Canary.Success!=1 || s.Canary.MeanHeaderMS==nil {t.Fatalf("header outcomes missing %+v",s)}
}
