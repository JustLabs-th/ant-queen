package infrastructure

import (
 "bytes"
 "encoding/json"
 "errors"
 "time"

 "ant-queen/internal/infrastructure/engines"
)

const globalTokenProbes=4

// The reference receives customer text once before generation; an operator
// must attest that all replica tokenizers and default chat templates match.
type TokenAdmissionConfig struct {
 ReferenceReplica string `json:"reference_replica"`
 SameTokenizer bool `json:"same_tokenizer_and_template"`
 TimeoutMS int `json:"timeout_ms"`
 RenderChat *RenderAdmissionConfig `json:"render_chat,omitempty"`
 QualificationRouting *QualificationRoutingConfig `json:"qualification_routing,omitempty"`
}
func validateTokenAdmission(c Config,pool string,p SchedulingPolicy) error {
 q:=p.TokenAdmission
 if q==nil{return nil}
 if !q.SameTokenizer||!nodeID.MatchString(q.ReferenceReplica)||q.TimeoutMS<100||q.TimeoutMS>4000{return errors.New("token admission requires an approved reference, matching tokenizers and a bounded timeout")}
 if q.RenderChat!=nil && (!q.RenderChat.SameRenderer || (!q.RenderChat.AllowTools && !q.RenderChat.AllowInlineImages)){return errors.New("render admission requires verified equivalent renderers and at least one enabled workload type")}
 ref,ok:=p.Replicas[q.ReferenceReplica];if !ok{return errors.New("tokenizer reference is not a pool member")}
 regular:=false
 for _,r:=range c.Replicas{if r.ID==q.ReferenceReplica&&r.Pool==pool{regular=true}}
 if !regular{return errors.New("tokenizer reference must be a fixed replica")}
 nodes:=map[string]Node{}
 for _,n:=range c.Nodes{nodes[n.ID]=n}
 for _,r:=range allReplicaSpecs(c){
  if r.Pool!=pool{continue}
  n,ok:=nodes[r.Node]
  if !ok||replicaEngine(n,r)!="vllm"||p.Replicas[r.ID].Model!=ref.Model{return errors.New("token admission requires vLLM replicas serving the same exact model")}
 }
 return nil
}

// The supported contract deliberately excludes tools, reasoning parameters,
// response format overrides and non-string content. These can alter the
// final rendered prompt differently across engine versions. Strict mode
// rejects rather than silently under-counting. Legacy byte pools remain.
func tokenAdmissionRequest(body []byte,model string)(engines.TokenizeRequest,error) {
 bad:=errors.New("token admission supports plain text chat only")
 var fields map[string]json.RawMessage
 if json.Unmarshal(body,&fields)!=nil{return engines.TokenizeRequest{},bad}
 for _,k:=range []string{"tools","tool_choice","parallel_tool_calls","response_format","reasoning_effort"}{if _,ok:=fields[k];ok{return engines.TokenizeRequest{},bad}}
 var messages []json.RawMessage
 if json.Unmarshal(fields["messages"],&messages)!=nil||len(messages)==0{return engines.TokenizeRequest{},bad}
 out:=engines.TokenizeRequest{Model:model,AddGenerationPrompt:true,Messages:make([]engines.TokenizeMessage,0,len(messages))}
 for _,message:=range messages{
  d:=json.NewDecoder(bytes.NewReader(message))
  first,err:=d.Token();if err!=nil||first!=json.Delim('{'){return engines.TokenizeRequest{},bad}
  seen:=map[string]bool{};m:=engines.TokenizeMessage{}
  for d.More(){k,err:=d.Token();key,ok:=k.(string);if err!=nil||!ok||seen[key]{return engines.TokenizeRequest{},bad};seen[key]=true
   var raw json.RawMessage
   if d.Decode(&raw)!=nil||len(raw)==0||raw[0]!='"'{return engines.TokenizeRequest{},bad}
   switch key{case "role":if json.Unmarshal(raw,&m.Role)!=nil{return engines.TokenizeRequest{},bad};case "content":if json.Unmarshal(raw,&m.Content)!=nil{return engines.TokenizeRequest{},bad};default:return engines.TokenizeRequest{},bad}
  }
  if _,err=d.Token();err!=nil||!seen["role"]||!seen["content"]{return engines.TokenizeRequest{},bad}
  switch m.Role{case "system","developer","user","assistant":default:return engines.TokenizeRequest{},bad}
  out.Messages=append(out.Messages,m)
 }
 return out,nil
}

func basicWorkloadFits(cap WorkloadCapability,w schedulingWork)bool{
 return cap.Model==w.model&&w.bytes<=cap.MaxRequestBytes&&w.output<=cap.MaxOutputTokens
}

// A probe owns an ordinary in-flight slot until the HTTP call completes.
// Do not leapfrog an existing queue, benchmark, drain, or canary candidate.
func (f *Fleet) reserveTokenProbeLocked(s *schedulingPool,pool string,w schedulingWork,now time.Time)(*replica,int){
 if s.tokenizing!=0||f.tokenizing>=globalTokenProbes||len(s.queue)!=0{return nil,429}
 if f.poolAtCapacity(pool){return nil,429}
 for _,r:=range f.replicas {
  if r.view.ID!=s.policy.TokenAdmission.ReferenceReplica||r.view.Pool!=pool{continue}
  cap,ok:=s.policy.Replicas[r.view.ID]
  // No reference traffic beyond its independent byte envelope. Output is
  // not generated here; the selected inference replica owns its limit.
  if !ok||cap.Model!=w.model||w.bytes>cap.MaxRequestBytes{return nil,422}
  _,tokenizerOK:=r.adapter.(engines.ChatTokenizer)
  _,rendererOK:=r.adapter.(engines.ChatRenderer)
  supported:=tokenizerOK
  if s.policy.TokenAdmission.RenderChat!=nil{supported=rendererOK}
  if !supported||r.adapter.Name()!="vllm"||len(r.view.Models)!=1||!exactModel(r.view.Models,w.model)||f.replicaRoutingReason(r,now)!=""||f.rolloutOwned(r)||f.schedulerPressureReason(r,s,now)!=""{return nil,503}
  r.view.InFlight++;s.tokenizing++;f.tokenizing++
  return r,200
 }
 return nil,503
}

