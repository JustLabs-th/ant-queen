package infrastructure

import (
 "context"
 "fmt"
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "time"
)
func schedulerBody(model string,n int,padding string)[]byte{
 return []byte(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}],"max_tokens":%d}`,model,padding,n))
}
func schedulerFleet(t *testing.T)*Fleet{
 t.Helper()
 eng:=func()*httptest.Server{return testEngine(t,"model",func(w http.ResponseWriter,_ *http.Request){_,_=w.Write([]byte("{}"))},nil)}
 a,b:=eng(),eng()
 f:=testFleet(t,a.URL,b.URL)
 f.initScheduling(Config{SchedulingPolicies:map[string]SchedulingPolicy{"pool":{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:1000,InteractiveBytes:512,InteractiveOutput:32},Replicas:map[string]WorkloadCapability{
  "r0":{Model:"model",MaxRequestBytes:512,MaxOutputTokens:64,ContextTokens:2048},
  "r1":{Model:"model",MaxRequestBytes:4096,MaxOutputTokens:512,ContextTokens:8192},
 }}}})
 for _,r:=range f.replicas{r.view.State="active";r.spec.MaxInFlight=1}
 return f
}
func TestSchedulingEnvelopeAndLegacy(t *testing.T){
 f:=schedulerFleet(t)
 ctx:=context.Background()
 r,_,status:=f.scheduledAdmission(ctx,"pool","model",false,schedulerBody("model",100,strings.Repeat("x",600)))
 if status!=200||r!=f.replicas[1]{t.Fatalf("long request selected %v status %d",r,status)};f.release(r)
 if _,_,status=f.scheduledAdmission(ctx,"pool","model",false,schedulerBody("model",513,"hello"));status!=422{t.Fatal("accepted oversized output")}
 for _,body:=range []string{
  `{"model":"model","messages":[{"role":"user","content":"x"}]}`,
  `{"model":"model","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}],"max_tokens":5}`,
  `{"model":"model","messages":[{"role":"user","content":"x"}],"max_tokens":4,"max_tokens":5}`,
  `{"model":"model","messages":[{"role":"user","content":"x"}],"max_tokens":4,"max_completion_tokens":5}`,
  `{"model":"model","messages":[{"role":"user","content":"x"}],"max_tokens":4,"n":2}`,
 }{if _,_,status=f.scheduledAdmission(ctx,"pool","model",false,[]byte(body));status!=400{t.Fatalf("accepted invalid envelope %d",status)}}
 // HTTP integration preserves existing engine credential and body. Legacy
 // pools still accept requests without an explicit output budget.
 w0:=httptest.NewRecorder();f.Route(w0,httptest.NewRequest("POST","/v1/chat/completions",strings.NewReader(string(schedulerBody("model",100,strings.Repeat("x",600))))),"pool")
 if w0.Code!=200{t.Fatal(w0.Code,w0.Body.String())}
 w1:=httptest.NewRecorder();f.Route(w1,httptest.NewRequest("POST","/v1/chat/completions",strings.NewReader(string(schedulerBody("model",513,"hello")))),"pool")
 if w1.Code!=422{t.Fatal(w1.Code,w1.Body.String())}
 f.scheduler=nil
 w:=httptest.NewRecorder();f.Route(w,httptest.NewRequest("POST","/v1/chat/completions",strings.NewReader(`{"model":"model"}`)),"pool")
 if w.Code!=200{t.Fatal(w.Code,w.Body.String())}
}
func TestSchedulingPressureAndCanaryGate(t *testing.T){
 f:=schedulerFleet(t)
 s:=f.scheduler["pool"];s.policy.MaxMemoryRatio=.9
 now:=time.Now()
 f.nodePressure["r0"]=nodeRoutingPressure{Ratio:.95,At:now,Kind:"peak_gpu"}
 f.nodePressure["r1"]=nodeRoutingPressure{Ratio:.5,At:now,Kind:"peak_gpu"}
 w:=schedulingWork{model:"model",bytes:200,output:20}
 best,d:=f.chooseWorkloadLocked("pool","model",false,now,&w)
 if best!=f.replicas[1]||candidateByID(t,d,"r0").Reason!="scheduler_memory_limit"{t.Fatal("pressure gate missing")}
 delete(f.nodePressure,"r1")
 if best,_=f.chooseWorkloadLocked("pool","model",false,now,&w);best!=nil{t.Fatal("unknown pressure admitted")}
 // Even a designated canary slot must retain a workload-compatible baseline.
 f2,stable,candidate:=testRolloutFleet(t)
 f2.initScheduling(Config{SchedulingPolicies:map[string]SchedulingPolicy{"coding":{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:1000,InteractiveBytes:512,InteractiveOutput:32},Replicas:map[string]WorkloadCapability{
  stable.view.ID:{Model:"qwen/coder",MaxRequestBytes:4096,MaxOutputTokens:512,ContextTokens:8192},
  candidate.view.ID:{Model:"qwen/coder",MaxRequestBytes:512,MaxOutputTokens:64,ContextTokens:2048},
 }}}})
 callRollout(t,f2,candidate,"start","",200)
 f2.rollouts["coding"].Stage.Baseline.Admitted=19
 work:=schedulingWork{model:"qwen/coder",bytes:1024,output:100}
 best,_=f2.chooseWorkloadLocked("coding",work.model,false,time.Now(),&work)
 if best!=stable{t.Fatal("incompatible canary blocked baseline")}
 // Switching capabilities must not make the canary the only route on a canary slot.
 p:=f2.scheduler["coding"].policy
 p.Replicas[stable.view.ID],p.Replicas[candidate.view.ID]=p.Replicas[candidate.view.ID],p.Replicas[stable.view.ID]
 if best,_=f2.chooseWorkloadLocked("coding",work.model,false,time.Now(),&work);best!=nil{t.Fatal("canary bypassed baseline eligibility")}
}
func TestSchedulingQueueCancellationTimeoutAndFairness(t *testing.T){
 f:=schedulerFleet(t)
 for _,r:=range f.replicas{r.view.InFlight=1}
 // FIFO within each class; waiting bulk receives a turn after three interactive admissions.
 s:=f.scheduler["pool"]
 small,large:=&schedulingWaiter{interactive:true},&schedulingWaiter{}
 s.queue=[]*schedulingWaiter{large,small}
 if s.next()!=small{t.Fatal("interactive priority missing")}
 s.interactiveStreak=3;if s.next()!=large{t.Fatal("bulk starvation")}
 s.queue=nil;s.interactiveStreak=0
 ctx,cancel:=context.WithCancel(context.Background())
 done:=make(chan int,1)
 go func(){_,_,status:=f.scheduledAdmission(ctx,"pool","model",false,schedulerBody("model",8,"hello"));done<-status}()
 deadline:=time.Now().Add(500*time.Millisecond)
 for f.SchedulingView().Pools[0].Queued==0 && time.Now().Before(deadline){time.Sleep(time.Millisecond)}
 if f.SchedulingView().Pools[0].Queued!=1{t.Fatal("not queued")}
 if status,_:=f.UpdateScheduling("pool",SchedulingUpdate{Revision:1,Acknowledge:true,Tuning:s.policy.Tuning});status!=409{t.Fatal("mutated live queue")}
 cancel()
 if status:=<-done;status!=499{t.Fatal(status)}
 if f.schedulerQueued!=0||f.schedulerBytes!=0{t.Fatal("queue leak after cancellation")}
 _,_,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",8,"hello"))
 if status!=503||f.schedulerQueued!=0||f.schedulerBytes!=0{t.Fatal("deadline or cleanup failed")}
 if status,_:=f.UpdateScheduling("pool",SchedulingUpdate{Revision:1,Acknowledge:true,Tuning:SchedulingTuning{QueueLimit:1,WaitMS:1000,InteractiveBytes:512,InteractiveOutput:32}});status!=200{t.Fatal("tuning failed")}
 if status,_:=f.UpdateScheduling("pool",SchedulingUpdate{Revision:1,Acknowledge:true,Tuning:s.policy.Tuning});status!=409{t.Fatal("stale revision accepted")}
 done2:=make(chan *replica,1)
 go func(){r,_,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",8,"hello"));if status!=200{done2<-nil;return};done2<-r}()
 deadline=time.Now().Add(500*time.Millisecond)
 for f.SchedulingView().Pools[0].Queued==0&&time.Now().Before(deadline){time.Sleep(time.Millisecond)}
 if _,_,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",8,"hello"));status!=429{t.Fatal("queue limit ignored",status)}
 f.release(f.replicas[0])
 r:=<-done2;if r!=f.replicas[0]{t.Fatal("queued admission did not resume")};f.release(r)
 if f.schedulerQueued!=0||f.schedulerBytes!=0{t.Fatal("queue leak")}
}
func TestSchedulingConfigValidation(t *testing.T){
 t1:=SchedulingTuning{QueueLimit:4,WaitMS:100,InteractiveBytes:512,InteractiveOutput:32}
 c:=Config{Replicas:[]ReplicaConfig{{ID:"r",Pool:"pool"}},SchedulingPolicies:map[string]SchedulingPolicy{"pool":{Tuning:t1,Replicas:map[string]WorkloadCapability{"r":{Model:"model",MaxRequestBytes:1024,MaxOutputTokens:64,ContextTokens:4096}}}}}
 if err:=validateScheduling(c);err!=nil{t.Fatal(err)}
 c.Replicas=append(c.Replicas,ReplicaConfig{ID:"unconfigured",Pool:"pool"})
 if validateScheduling(c)==nil{t.Fatal("missing envelope accepted")}
}
