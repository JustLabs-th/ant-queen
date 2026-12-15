package infrastructure

import (
 "context"
 "encoding/json"
 "io"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync/atomic"
 "testing"
 "time"
)

type qualifyEngine struct {
 probes atomic.Int32
 mode atomic.Int32
 render atomic.Bool
 image atomic.Bool
 entered chan struct{}
 release chan struct{}
}
func qualificationEngine(t *testing.T,e *qualifyEngine)*httptest.Server{
 t.Helper()
 s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.Header.Get("Authorization")!="Bearer engine-secret"||r.Header.Get("Cookie")!=""{t.Error("qualification leaked caller headers")}
  switch r.URL.Path{
  case "/health":w.WriteHeader(200)
  case "/v1/models":_,_=io.WriteString(w,`{"data":[{"id":"model"}]}`)
  case "/metrics":_,_=io.WriteString(w,"vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n")
  case "/tokenize","/v1/chat/completions/render":
   n:=e.probes.Add(1)
   if e.entered!=nil&&n==1{close(e.entered);select{case <-e.release:case <-r.Context().Done():return}}
   var in struct{Model string `json:"model"`;Messages []json.RawMessage `json:"messages"`;MaxTokens int `json:"max_tokens"`}
   body,_:=io.ReadAll(r.Body)
   if r.Method!="POST"||json.Unmarshal(body,&in)!=nil||in.Model!="model"||len(in.Messages)==0{t.Error("invalid synthetic prompt")}
   if len(body)>8192{t.Error("unexpected large qualification request")}
   if e.mode.Load()==2{http.Error(w,"private renderer error!",500);return}
   ids:=[]int{0,1,2,3}
   if e.mode.Load()==1||(e.mode.Load()==3&&n%2==0){ids[2]=99}
   w.Header().Set("Content-Type","application/json")
   if r.URL.Path=="/tokenize"{
    if e.render.Load(){t.Error("wrong preflight endpoint")}
    limit:=4096;if e.mode.Load()==4{limit=64}
    _=json.NewEncoder(w).Encode(map[string]any{"count":len(ids),"max_model_len":limit,"tokens":ids})
   }else{
    if !e.render.Load()||in.MaxTokens!=1{t.Error("expected render contract")}
    out:=map[string]any{"model":"model","token_ids":ids,"sampling_params":map[string]int{"max_tokens":1}}
    if strings.Contains(string(body),"data:image/png;base64,"){
     e.image.Store(true);offset:=1;if e.mode.Load()==5{offset=0}
     out["features"]=map[string]any{"mm_placeholders":map[string]any{"image":[]map[string]int{{"offset":offset,"length":2}}}}
    }
    _=json.NewEncoder(w).Encode(out)
   }
  default:t.Error("qualification attempted generation or unknown route",r.URL.Path);http.Error(w,"unexpected",500)
  }
 }))
 t.Cleanup(s.Close);return s
}
func qualificationFleet(t *testing.T,a,b *qualifyEngine,render bool)*Fleet{
 t.Helper()
 a.render.Store(render);b.render.Store(render)
 x,y:=qualificationEngine(t,a),qualificationEngine(t,b)
 f:=testFleet(t,x.URL,y.URL)
 for _,r:=range f.replicas{r.view.State="active";r.spec.MaxInFlight=1}
 cfg:=&TokenAdmissionConfig{ReferenceReplica:"r0",SameTokenizer:true,TimeoutMS:1000}
 if render{cfg.RenderChat=&RenderAdmissionConfig{SameRenderer:true,AllowTools:true,AllowInlineImages:true}}
 f.initScheduling(Config{SchedulingPolicies:map[string]SchedulingPolicy{"pool":{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:500,InteractiveBytes:512,InteractiveOutput:32},TokenAdmission:cfg,Replicas:map[string]WorkloadCapability{
  "r0":{Model:"model",MaxRequestBytes:8192,MaxOutputTokens:64,ContextTokens:256},
  "r1":{Model:"model",MaxRequestBytes:8192,MaxOutputTokens:64,ContextTokens:512},
 }}}})
 return f
}
func waitQualification(t *testing.T,f *Fleet)*QualificationRun{
 t.Helper();deadline:=time.Now().Add(5*time.Second)
 for time.Now().Before(deadline){
  v:=f.SchedulingView().Pools[0]
  if v.Qualification!=nil&&v.Qualification.State!="running"&&!v.QualificationBusy{return v.Qualification}
  time.Sleep(time.Millisecond)
 }
 t.Fatal("qualification did not finish");return nil
}
func beginQualification(t *testing.T,f *Fleet){
 t.Helper();if status,err:=f.StartQualification("pool",QualificationRequest{Revision:1,Acknowledge:true});status!=202||err!=nil{t.Fatal(status,err)}
}
func TestQualificationTokenParityAndExpiry(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,false)
 if status,_:=f.StartQualification("pool",QualificationRequest{Revision:1});status!=400{t.Fatal("unapproved qualification accepted",status)}
 if status,_:=f.StartQualification("pool",QualificationRequest{Revision:2,Acknowledge:true});status!=409{t.Fatal("stale revision accepted",status)}
 beginQualification(t,f)
 run:=waitQualification(t,f)
 if run.State!="passed"||len(run.Results)!=2||a.probes.Load()!=4||b.probes.Load()!=2{t.Fatal("qualification parity failed",run,a.probes.Load(),b.probes.Load())}
 if run.Results[1].Checks[0].ReferenceTokens!=4||run.Results[1].Checks[0].ContextLimit!=4096{t.Fatal("missing counts",run.Results[1])}
 // GET returns a deep copy; modifying it must not alter retained evidence.
 run.Results[1].Checks[0].State="tampered"
 if f.SchedulingView().Pools[0].Qualification.Results[1].Checks[0].State!="passed"{t.Fatal("management response aliases live result")}
 view:=f.SchedulingView().Pools[0]
 if view.Tokenizing!=0||f.Views()[0].InFlight!=0||view.QualificationCooldownSeconds==0{t.Fatal("reservation/cooldown invalid",view)}
 if status,_:=f.StartQualification("pool",QualificationRequest{Revision:1,Acknowledge:true});status!=409{t.Fatal("cooldown ignored",status)}
 // Drain/resume does not resurrect outdated compatibility evidence.
 action(t,f,"r1","drain",200);action(t,f,"r1","resume",200)
 if f.SchedulingView().Pools[0].Qualification.State!="stale"{t.Fatal("lifecycle did not invalidate report")}
 f.mu.Lock();f.lastQualification=time.Now().Add(-2*time.Minute);f.mu.Unlock()
 beginQualification(t,f);run=waitQualification(t,f)
 if run.State!="passed"{t.Fatal(run)}
 f.mu.Lock();old:=time.Now().Add(-16*time.Minute);f.scheduler["pool"].qualification.FinishedAt=&old;f.mu.Unlock()
 if f.SchedulingView().Pools[0].Qualification.State!="stale"{t.Fatal("expired qualification not stale")}
}
func TestQualificationMismatchAndUnstableReference(t *testing.T){
 for _,tc:=range []struct{name string;refMode,targetMode int32;reason string;targetCalls int32}{
  {"equal_count_different_tokens",0,1,"token_sequence_or_image_span_mismatch",1},
  {"unstable_reference",3,0,"unstable_reference",0},
  {"reported_context_too_small",0,4,"declared_context_not_supported",1},
  {"engine_error",0,2,"engine_probe_failed_or_invalid_response",1},
 }{
  t.Run(tc.name,func(t *testing.T){
   a,b:=&qualifyEngine{},&qualifyEngine{};a.mode.Store(tc.refMode);b.mode.Store(tc.targetMode)
   f:=qualificationFleet(t,a,b,false);beginQualification(t,f);run:=waitQualification(t,f)
   target:=run.Results[1];if tc.refMode!=0{target=run.Results[0]}
   if run.State!="failed"||target.Reason!=tc.reason||b.probes.Load()!=tc.targetCalls{t.Fatal(run,b.probes.Load())}
   raw,_:=json.Marshal(run)
   if strings.Contains(string(raw),"private renderer error")||strings.Contains(string(raw),"digest")||strings.Contains(string(raw),"token_ids")||strings.Contains(string(raw),"tokens\": ["){t.Fatal("private preflight response exposed")}
  })
 }
}
func TestQualificationRenderSuite(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,true)
 for _,c:=range qualificationCases(*f.scheduler["pool"].policy.TokenAdmission,"model"){
  if _,err:=validateRenderInput(c.body,"model",*f.scheduler["pool"].policy.TokenAdmission.RenderChat);err!=nil{t.Fatal("invalid fixed fixture",c.name,err)}
 }
 beginQualification(t,f);run:=waitQualification(t,f)
 if run.State!="passed"||len(run.Cases)!=4||a.probes.Load()!=8||b.probes.Load()!=4||!a.image.Load()||!b.image.Load(){t.Fatal("tools/image qualification failed",run,a.probes.Load(),b.probes.Load())}
 // Identical token IDs, different image placeholder ranges must not pass.
 b.mode.Store(5)
 f.mu.Lock();f.lastQualification=time.Now().Add(-2*time.Minute);f.mu.Unlock()
 beginQualification(t,f);run=waitQualification(t,f)
 if run.State!="failed"||run.Results[1].Reason!="token_sequence_or_image_span_mismatch"||len(run.Results[1].Checks)!=4{t.Fatal("image span mismatch missed",run)}
}
func TestQualificationDrainAuthAndBusy(t *testing.T){
 a,b:=&qualifyEngine{entered:make(chan struct{}),release:make(chan struct{})},&qualifyEngine{}
 defer func(){select{case <-a.release:default:close(a.release)}}()
 f:=qualificationFleet(t,a,b,false)
 c:=&Collector{};management:=strings.Repeat("m",32);routing:=strings.Repeat("r",32)
 h:=Handler(c,f,management,routing)
 request:=func(token,body string)int{
  req:=httptest.NewRequest("POST","/scheduling/pool/qualification",strings.NewReader(body))
  req.Header.Set("Authorization","Bearer "+token);w:=httptest.NewRecorder();h.ServeHTTP(w,req);return w.Code
 }
 good:=`{"revision":1,"acknowledge":true}`
 if status:=request(routing,good);status!=401{t.Fatal("routing token allowed management action",status)}
 if status:=request(management,`{"revision":1,"acknowledge":true,"prompt":"private"}`);status!=400{t.Fatal("arbitrary prompt accepted",status)}
 if status:=request(management,good);status!=202{t.Fatal("start failed",status)}
 select{case <-a.entered:case <-time.After(time.Second):t.Fatal("qualification reservation missing")}
 if f.Views()[0].InFlight!=1||f.SchedulingView().Pools[0].Tokenizing!=1{t.Fatal("qualification bypassed in-flight accounting")}
 if status:=request(management,good);status!=409{t.Fatal("concurrent qualification accepted",status)}
 if _,_,status:=f.scheduledAdmission(context.Background(),"pool","model",false,schedulerBody("model",8,"hello"));status!=429{t.Fatal("customer preflight bypassed reserved slot",status)}
 action(t,f,"r0","drain",200)
 if f.Views()[0].State!="draining"{t.Fatal("drain did not wait")}
 close(a.release);run:=waitQualification(t,f)
 if run.State!="incomplete"||b.probes.Load()!=0||f.Views()[0].State!="drained"||f.Views()[0].InFlight!=0||f.SchedulingView().Pools[0].Tokenizing!=0{t.Fatal("unsafe lifecycle result",run,f.Views()[0])}
}

func TestQualificationSkipsInactiveAndBusyReplicas(t *testing.T){
 a,b:=&qualifyEngine{},&qualifyEngine{}
 f:=qualificationFleet(t,a,b,false)
 f.mu.Lock();f.replicas[0].view.InFlight=1;f.mu.Unlock()
 if status,_:=f.StartQualification("pool",QualificationRequest{Revision:1,Acknowledge:true});status!=409{t.Fatal("busy reference accepted")}
 f.mu.Lock();f.replicas[0].view.InFlight=0;f.replicas[1].view.State="drained";f.mu.Unlock()
 beginQualification(t,f);run:=waitQualification(t,f)
 if run.State!="incomplete"||run.Results[0].State!="passed"||run.Results[1].State!="skipped"||b.probes.Load()!=0{t.Fatal("inactive replica probed",run)}
 if f.Views()[0].State!="active"||f.Views()[1].State!="drained"{t.Fatal("qualification changed routing state")}
}
