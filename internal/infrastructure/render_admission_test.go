package infrastructure

import (
 "bytes"
 "context"
 "encoding/base64"
 "encoding/json"
 "image"
 "image/png"
 "io"
 "net/http"
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "ant-queen/internal/config"
 "ant-queen/internal/provider"
)

const toolsJSON=`[{"type":"function","function":{"name":"lookup","description":"Find a record","parameters":{"type":"object","properties":{"key":{"type":"string"}}}}}]`
const historyJSON=`[{"role":"user","content":"Find a record"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"key\":\"x\"}"}}]},{"role":"tool","tool_call_id":"call_1","content":"Found"}]`
func renderImageURL(t *testing.T,w,h int)string{
 t.Helper();var b bytes.Buffer
 if err:=png.Encode(&b,image.NewRGBA(image.Rect(0,0,w,h)));err!=nil{t.Fatal(err)}
 return "data:image/png;base64,"+base64.StdEncoding.EncodeToString(b.Bytes())
}
func renderBody(messages,tools string)[]byte{
 extra:=""
 if tools!=""{extra=",\"tools\":"+tools+",\"tool_choice\":\"auto\""}
 return []byte(`{"model":"model","max_tokens":20,"messages":`+messages+extra+`}`)
}
func imageMessages(url string)string{
 return `[{"role":"user","content":[{"type":"text","text":"Describe"},{"type":"image_url","image_url":{"url":`+string(mustJSON(url))+`}}]}]`
}
func mustJSON(s string)[]byte{b,_:=json.Marshal(s);return b}

func enableRender(f *Fleet,tools,images bool){
 s:=f.scheduler["pool"]
 s.policy.TokenAdmission.RenderChat=&RenderAdmissionConfig{SameRenderer:true,AllowTools:tools,AllowInlineImages:images}
 a,b:=s.policy.Replicas["r0"],s.policy.Replicas["r1"]
 a.ContextTokens=1024;a.MaxRequestBytes=1<<20
 b.ContextTokens=1024;b.MaxRequestBytes=1<<20
 s.policy.Replicas["r0"],s.policy.Replicas["r1"]=a,b
}
func TestRenderWorkloadsAndFailClosed(t *testing.T){
 imageBody:=renderBody(imageMessages(renderImageURL(t,32,32)),"")
 // Use the actual provider wire contract (alias -> engine model), including
 // the tool result and null assistant content.
 req,err:=provider.Decode(renderBody(historyJSON,toolsJSON));if err!=nil{t.Fatal(err)}
 toolBody,err:=provider.Build(req,config.Model{Model:"model"},config.Provider{Type:"openai"});if err!=nil{t.Fatal(err)}
 var probes atomic.Int32
 var state atomic.Int32
 var expected atomic.Value
 expected.Store(string(toolBody))
 f,a,b:=tokenFleet(t,func(w http.ResponseWriter,r *http.Request){
  probes.Add(1)
  raw,_:=io.ReadAll(r.Body)
  if r.URL.Path!="/v1/chat/completions/render"||string(raw)!=expected.Load().(string){t.Error("render must see unchanged full provider request")}
  if state.Load()==3{http.Error(w,"private renderer diagnostic",500);return}
  output:=20;if state.Load()==2{output=5}
  count:=100;if state.Load()==4{count=1020}
  out:=map[string]any{"model":"model","token_ids":make([]int,count),"sampling_params":map[string]int{"max_tokens":output}}
  if state.Load()==1{out["features"]=map[string]any{"mm_placeholders":map[string]any{"image":[]map[string]int{{"offset":10,"length":70}}}}}
  w.Header().Set("Content-Type","application/json");_=json.NewEncoder(w).Encode(out)
 })
 enableRender(f,true,true)
 if w:=tokenRoute(f,context.Background(),toolBody);w.Code!=200||a.Load()+b.Load()!=1||probes.Load()!=1{t.Fatal("tool request rejected",w.Code,w.Body.String())}
 tr:=f.SchedulingView().Pools[0].Trace[0]
 if tr.CountMethod!="render"||tr.InputTokens==nil||*tr.InputTokens!=100||tr.ToolDefinitions!=1||tr.HistoryToolCalls!=1||tr.InlineImages!=0||*tr.ReferenceContextLimit!=1024{t.Fatal("bad tool summary",tr)}
 expected.Store(string(imageBody));state.Store(1)
 if w:=tokenRoute(f,context.Background(),imageBody);w.Code!=200||a.Load()+b.Load()!=2{t.Fatal("image request rejected",w.Code,w.Body.String())}
 tr=f.SchedulingView().Pools[0].Trace[1]
 if tr.InlineImages!=1||*tr.InputTokens!=100{t.Fatal("image placeholders double counted",tr)}
 expected.Store(string(toolBody));state.Store(2)
 if w:=tokenRoute(f,context.Background(),toolBody);w.Code!=422||a.Load()+b.Load()!=2{t.Fatal("clamped output accepted",w.Code)}
 state.Store(3)
 if w:=tokenRoute(f,context.Background(),toolBody);w.Code!=503||strings.Contains(w.Body.String(),"private renderer")||a.Load()+b.Load()!=2{t.Fatal("renderer failure not closed",w.Code)}
 state.Store(4)
 if w:=tokenRoute(f,context.Background(),toolBody);w.Code!=422||a.Load()+b.Load()!=2{t.Fatal("configured context bypass",w.Code)}
 if f.tokenizing!=0||f.SchedulingView().Pools[0].Tokenizing!=0{t.Fatal("reservation leaked")}
}

func TestRenderRejectsInputsBeforeNetwork(t *testing.T){
 f,a,b:=tokenFleet(t,func(w http.ResponseWriter,r *http.Request){t.Error("unexpected renderer probe")})
 enableRender(f,true,true)
 url:=renderImageURL(t,1,1)
 invalid:=[][]byte{
  renderBody(imageMessages("http://127.0.0.1/private"),""),
  renderBody(imageMessages("file:///etc/passwd"),""),
  renderBody(imageMessages("data:image/png;base64,invalid"),""),
  renderBody(imageMessages(strings.Replace(url,"image/png","image/jpeg",1)),""),
  renderBody(imageMessages(renderImageURL(t,2049,1)),""),
  renderBody(`[{"role":"user","content":[{"type":"image_url","image_url":{"url":`+string(mustJSON(url))+`}},{"type":"image_url","image_url":{"url":`+string(mustJSON(url))+`}},{"type":"image_url","image_url":{"url":`+string(mustJSON(url))+`}}]}]`,""),
  renderBody(`[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://invalid.test","URL":`+string(mustJSON(url))+`}}]}]`,""),
  renderBody(`[{"role":"user","content":[{"type":"image_url","image_url":{"url":`+string(mustJSON(url))+`,"detail":"invalid"}}]}]`,""),
  renderBody(`[{"role":"user","content":"x","content":"y"}]`,""),
  renderBody(`[{"role":"user","content":[{"type":"video_url","video_url":{"url":"https://invalid.test"}}]}]`,""),
  []byte(`{"model":"model","max_tokens":20,"messages":[{"role":"user","content":"x"}],"chat_template":"override"}`),
  renderBody(historyJSON,`[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","type":"array"}}}]`),
 }
 for _,body:=range invalid{if w:=tokenRoute(f,context.Background(),body);w.Code!=400{t.Fatal("unsafe input accepted",w.Code,w.Body.String())}}
 enableRender(f,false,true)
 if w:=tokenRoute(f,context.Background(),renderBody(historyJSON,toolsJSON));w.Code!=400{t.Fatal("tool gate bypass",w.Code)}
 enableRender(f,true,false)
 if w:=tokenRoute(f,context.Background(),renderBody(imageMessages(url),""));w.Code!=400{t.Fatal("vision gate bypass",w.Code)}
 if a.Load()+b.Load()!=0||f.tokenizing!=0{t.Fatal("rejected workload reserved or generated")}
}

func TestRenderProbeDrainAndCancel(t *testing.T){
 entered,release:=make(chan struct{}),make(chan struct{})
 defer func(){select{case <-release:default:close(release)}}()
 f,a,b:=tokenFleet(t,func(w http.ResponseWriter,r *http.Request){close(entered);select{case <-release:case <-r.Context().Done():return};w.Header().Set("Content-Type","application/json");_,_=w.Write([]byte(`{"model":"model","token_ids":[1,2],"sampling_params":{"max_tokens":20}}`))})
 enableRender(f,true,false)
 ctx,cancel:=context.WithCancel(context.Background());defer cancel()
 body:=renderBody(historyJSON,toolsJSON)
 done:=make(chan int,1)
 go func(){done<-tokenRoute(f,ctx,body).Code}()
 select{case <-entered:case <-time.After(time.Second):t.Fatal("render did not start")}
 if f.Views()[0].InFlight!=1||f.SchedulingView().Pools[0].Tokenizing!=1{t.Fatal("render not reserved")}
 if w:=tokenRoute(f,context.Background(),body);w.Code!=429{t.Fatal("concurrent render admitted",w.Code)}
 action(t,f,"r0","drain",200)
 if f.Views()[0].State!="draining"{t.Fatal("drain ignored render reservation")}
 cancel()
 if status:=<-done;status!=499{t.Fatal("cancel status",status)}
 if a.Load()+b.Load()!=0||f.Views()[0].State!="drained"||f.Views()[0].InFlight!=0||f.SchedulingView().Pools[0].Tokenizing!=0{t.Fatal("render reservation leaked")}
}
func TestRenderPolicyOptIn(t *testing.T){
 p:=SchedulingPolicy{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:500,InteractiveBytes:512,InteractiveOutput:32},TokenAdmission:&TokenAdmissionConfig{ReferenceReplica:"r0",SameTokenizer:true,TimeoutMS:1000,RenderChat:&RenderAdmissionConfig{SameRenderer:true,AllowTools:true}},Replicas:map[string]WorkloadCapability{"r0":{Model:"model",MaxRequestBytes:4096,MaxOutputTokens:64,ContextTokens:256}}}
 c:=Config{Nodes:[]Node{{ID:"node",EngineType:"vllm"}},Replicas:[]ReplicaConfig{{ID:"r0",Node:"node",Pool:"pool"}},SchedulingPolicies:map[string]SchedulingPolicy{"pool":p}}
 if err:=validateScheduling(c);err!=nil{t.Fatal(err)}
 p.TokenAdmission.RenderChat.SameRenderer=false
 if validateScheduling(c)==nil{t.Fatal("unverified render parity accepted")}
 p.TokenAdmission.RenderChat.SameRenderer=true;p.TokenAdmission.RenderChat.AllowTools=false
 if validateScheduling(c)==nil{t.Fatal("empty render feature set accepted")}
}
