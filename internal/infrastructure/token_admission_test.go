package infrastructure

import (
 "context"
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync/atomic"
 "testing"
 "time"
)

func tokenFleet(t *testing.T, count http.HandlerFunc)(*Fleet,*atomic.Int32,*atomic.Int32) {
 t.Helper()
 var genA,genB atomic.Int32
 makeEngine:=func(reference bool,gen *atomic.Int32)*httptest.Server{
  s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
   if r.Header.Get("Authorization")!="Bearer engine-secret"||r.Header.Get("Cookie")!=""||r.Header.Get("X-Queen-Admin")!=""{t.Error("engine credential isolation violated");http.Error(w,"unauthorized",401);return}
   switch r.URL.Path {
   case "/health":w.WriteHeader(200)
   case "/v1/models":_,_=w.Write([]byte(`{"data":[{"id":"model"}]}`))
   case "/metrics":_,_=w.Write([]byte("vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"))
   case "/tokenize","/v1/chat/completions/render":if !reference{t.Error("prompt fanned out");http.Error(w,"unexpected",500);return};count(w,r)
   case "/v1/chat/completions":gen.Add(1);_,_=w.Write([]byte("{}"))
   default:http.NotFound(w,r)
   }
  }));t.Cleanup(s.Close);return s
 }
 a,b:=makeEngine(true,&genA),makeEngine(false,&genB)
 f:=testFleet(t,a.URL,b.URL)
 for _,r:=range f.replicas{r.spec.MaxInFlight=1;r.view.State="active"}
 f.initScheduling(Config{SchedulingPolicies:map[string]SchedulingPolicy{"pool":{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:1000,InteractiveBytes:512,InteractiveOutput:32},TokenAdmission:&TokenAdmissionConfig{ReferenceReplica:"r0",SameTokenizer:true,TimeoutMS:2000},Replicas:map[string]WorkloadCapability{
  "r0":{Model:"model",MaxRequestBytes:4096,MaxOutputTokens:64,ContextTokens:64},
  "r1":{Model:"model",MaxRequestBytes:4096,MaxOutputTokens:128,ContextTokens:256},
 }}}})
 return f,&genA,&genB
}
func writeTokenCount(w http.ResponseWriter,count,limit int){
 w.Header().Set("Content-Type","application/json")
 _=json.NewEncoder(w).Encode(map[string]any{"count":count,"max_model_len":limit,"tokens":make([]int,count)})
}
func tokenRoute(f *Fleet,ctx context.Context,body []byte)*httptest.ResponseRecorder{
 req:=httptest.NewRequest("POST","/v1/chat/completions",strings.NewReader(string(body))).WithContext(ctx)
 req.Header.Set("Authorization","Bearer gateway");req.Header.Set("Cookie","caller=secret");req.Header.Set("X-Queen-Admin","secret")
 w:=httptest.NewRecorder();f.Route(w,req,"pool");return w
}
func TestTokenContextRoutingAndFailClosed(t *testing.T){
 var probes atomic.Int32
 var limit atomic.Int32;limit.Store(256)
 var fail atomic.Bool
 f,a,b:=tokenFleet(t,func(w http.ResponseWriter,r *http.Request){
  probes.Add(1)
  var in struct{Model string `json:"model"`;Messages []struct{Role,Content string} `json:"messages"`;AddGenerationPrompt bool `json:"add_generation_prompt"`}
  if r.Method!="POST"||json.NewDecoder(r.Body).Decode(&in)!=nil||in.Model!="model"||!in.AddGenerationPrompt||len(in.Messages)!=1||in.Messages[0].Content!=strings.Repeat("x",500){t.Error("incorrect tokenize request")}
  if fail.Load(){http.Error(w,"engine private error",500);return}
  writeTokenCount(w,100,int(limit.Load()))
 })
 body:=schedulerBody("model",20,strings.Repeat("x",500))
 w:=tokenRoute(f,context.Background(),body)
 if w.Code!=200||a.Load()!=0||b.Load()!=1||probes.Load()!=1{t.Fatal("actual tokens should select larger context",w.Code,a.Load(),b.Load(),probes.Load())}
 v:=f.SchedulingView().Pools[0]
 if v.Tokenizing!=0||v.Trace[0].InputTokens==nil||*v.Trace[0].InputTokens!=100||v.Trace[0].ReferenceContextLimit==nil||*v.Trace[0].ReferenceContextLimit!=256||v.Trace[0].Selected!="r1"{t.Fatal("bad token trace",v.Trace)}
 limit.Store(110)
 if w=tokenRoute(f,context.Background(),body);w.Code!=422||b.Load()!=1{t.Fatal("engine context limit bypass",w.Code)}
 fail.Store(true)
 if w=tokenRoute(f,context.Background(),body);w.Code!=503||strings.Contains(w.Body.String(),"engine private error")||b.Load()!=1{t.Fatal("unavailable tokenizer did not fail closed",w.Code)}
 before:=probes.Load()
 for _,unsupported:=range []string{
  `{"model":"model","messages":[{"role":"user","content":"x"}],"max_tokens":20,"tools":[]}`,
  `{"model":"model","messages":[{"role":"user","content":"x","content":"y"}],"max_tokens":20}`,
  `{"model":"model","messages":[{"role":"user","content":[{"type":"text","text":"x"}]}],"max_tokens":20}`,
  `{"model":"model","messages":[{"role":"user","content":"x"}],"max_tokens":20,"reasoning_effort":"high"}`,
 }{
  if w=tokenRoute(f,context.Background(),[]byte(unsupported));w.Code!=400{t.Fatal("unsupported input accepted",w.Code)}
 }
 if probes.Load()!=before||f.tokenizing!=0||f.replicas[0].view.InFlight!=0{t.Fatal("unexpected preflight or reservation leak")}
}
func TestTokenProbeDrainsAndBounds(t *testing.T){
 entered,release:=make(chan struct{}),make(chan struct{})
 defer func(){select{case <-release:default:close(release)}}()
 f,a,b:=tokenFleet(t,func(w http.ResponseWriter,r *http.Request){close(entered);select{case <-release:case <-r.Context().Done():return};writeTokenCount(w,100,256)})
 body:=schedulerBody("model",20,"hello")
 done:=make(chan int,1)
 go func(){done<-tokenRoute(f,context.Background(),body).Code}()
 select{case <-entered:case <-time.After(time.Second):t.Fatal("tokenizer did not enter")}
 if f.Views()[0].InFlight!=1||f.SchedulingView().Pools[0].Tokenizing!=1{t.Fatal("probe not reserved")}
 if w:=tokenRoute(f,context.Background(),body);w.Code!=429{t.Fatal("probe concurrency limit",w.Code)}
 v:=f.SchedulingView().Pools[0]
 if status,_:=f.UpdateScheduling("pool",SchedulingUpdate{Revision:v.Revision,Acknowledge:true,Tuning:v.Tuning});status!=409{t.Fatal("updated live tokenizer")}
 action(t,f,"r0","drain",200)
 if f.Views()[0].State!="draining"{t.Fatal("drain did not wait for token probe")}
 close(release)
 if status:=<-done;status!=503{t.Fatal("generation after tokenizer drain",status)}
 if a.Load()!=0||b.Load()!=0||f.Views()[0].State!="drained"||f.Views()[0].InFlight!=0||f.SchedulingView().Pools[0].Tokenizing!=0{t.Fatal("drain reservation not released")}
}
func TestTokenAdmissionConfig(t *testing.T){
 p:=SchedulingPolicy{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:500,InteractiveBytes:512,InteractiveOutput:32},TokenAdmission:&TokenAdmissionConfig{ReferenceReplica:"r0",SameTokenizer:true,TimeoutMS:1000},Replicas:map[string]WorkloadCapability{"r0":{Model:"model",MaxRequestBytes:4096,MaxOutputTokens:64,ContextTokens:256}}}
 c:=Config{Nodes:[]Node{{ID:"node",EngineType:"vllm"}},Replicas:[]ReplicaConfig{{ID:"r0",Node:"node",Pool:"pool"}},SchedulingPolicies:map[string]SchedulingPolicy{"pool":p}}
 if err:=validateScheduling(c);err!=nil{t.Fatal(err)}
 p.TokenAdmission.SameTokenizer=false
 if validateScheduling(c)==nil{t.Fatal("missing operator acknowledgement accepted")}
 p.TokenAdmission.SameTokenizer=true;c.Nodes[0].EngineType="sglang"
 if validateScheduling(c)==nil{t.Fatal("unverified engine accepted")}
 c.Nodes[0].EngineType="vllm";c.DeploymentProfiles=c.Replicas;c.Replicas=nil
 if validateScheduling(c)==nil{t.Fatal("replaceable reference accepted")}
}

