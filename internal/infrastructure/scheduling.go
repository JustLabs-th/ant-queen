package infrastructure

import (
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "sort"
 "time"

 "ant-queen/internal/infrastructure/engines"
)

const (
 schedulingGlobalRequests=128
 schedulingGlobalBytes=32<<20
 schedulingMaxRequest=4<<20
)

// Operator-declared envelope, not tokenizer discovery or a VRAM prediction.
// The full JSON payload and requested output are bounded separately.
type WorkloadCapability struct {
 Model string `json:"model"`
 MaxRequestBytes int `json:"max_request_bytes"`
 MaxOutputTokens int `json:"max_output_tokens"`
 ContextTokens int `json:"context_tokens"`
}
type SchedulingTuning struct {
 QueueLimit int `json:"queue_limit"`
 WaitMS int `json:"wait_ms"`
 InteractiveBytes int `json:"interactive_bytes"`
 InteractiveOutput int `json:"interactive_output_tokens"`
}
type SchedulingPolicy struct {
 Tuning SchedulingTuning `json:"tuning"`
 Replicas map[string]WorkloadCapability `json:"replicas"`
 MaxMemoryRatio float64 `json:"max_memory_ratio"`
 MaxKVRatio float64 `json:"max_kv_ratio"`
 TokenAdmission *TokenAdmissionConfig `json:"token_admission,omitempty"`
}
func ValidateSchedulingTuning(t SchedulingTuning) error {
 if t.QueueLimit<0 || t.QueueLimit>64 || t.WaitMS<10 || t.WaitMS>10000 ||
  t.InteractiveBytes<256 || t.InteractiveBytes>schedulingMaxRequest || t.InteractiveOutput<1 || t.InteractiveOutput>32768 {
  return errors.New("invalid scheduling queue or priority bounds")
 }
 return nil
}
func validateScheduling(c Config) error {
 specs:=map[string]string{}
 for _,r:=range allReplicaSpecs(c){specs[r.ID]=r.Pool}
 for pool,p:=range c.SchedulingPolicies {
  if !nodeID.MatchString(pool) || len(p.Replicas)==0 || len(p.Replicas)>64 || ValidateSchedulingTuning(p.Tuning)!=nil ||
   !validGauge(&p.MaxMemoryRatio,true) || !validGauge(&p.MaxKVRatio,true) {return errors.New("invalid scheduling policy")}
  for id,cap:=range p.Replicas {
   if specs[id]!=pool || !placementLabel(cap.Model,512) || cap.MaxRequestBytes<256 || cap.MaxRequestBytes>schedulingMaxRequest ||
    cap.MaxOutputTokens<1 || cap.MaxOutputTokens>131072 || cap.ContextTokens<cap.MaxOutputTokens || cap.ContextTokens>4194304 {
    return errors.New("invalid scheduling replica capability or pool")
   }
  }
  if err:=validateTokenAdmission(c,pool,p);err!=nil{return err}
  // All configured replicas in an enabled pool must have an explicit envelope.
  for id,memberPool:=range specs {if memberPool==pool {if _,ok:=p.Replicas[id];!ok{return errors.New("missing scheduling replica capability")}}}
 }
 return nil
}
type schedulingWork struct { model string; stream bool; bytes,output int; counted bool; input,contextLimit int; method string; render renderInputSummary }
type schedulingWaiter struct { work schedulingWork; interactive bool }
type SchedulingTrace struct {
 At time.Time `json:"at"`
 Model string `json:"model"`
 Bytes int `json:"request_bytes"`
 Output int `json:"output_tokens"`
 InputTokens *int `json:"input_tokens,omitempty"`
 ReferenceContextLimit *int `json:"reference_context_limit,omitempty"`
 CountMethod string `json:"count_method,omitempty"`
 ToolDefinitions int `json:"tool_definitions,omitempty"`
 HistoryToolCalls int `json:"history_tool_calls,omitempty"`
 InlineImages int `json:"inline_images,omitempty"`
 Class string `json:"class"`
 Outcome string `json:"outcome"`
 Selected string `json:"selected,omitempty"`
 WaitMS int64 `json:"wait_ms"`
 Reasons []string `json:"reasons"`
}
type schedulingPool struct {
 policy SchedulingPolicy
 revision uint64
 queue []*schedulingWaiter
 interactiveStreak int
 tokenizing int
 admitted,rejected,timedOut,cancelled uint64
 trace []SchedulingTrace
 qualification *QualificationRun
 qualificationEvidence map[string]qualificationEvidence
}
type SchedulingReplicaView struct {
 ID string `json:"id"`
 Node string `json:"node"`
 Engine string `json:"engine"`
 Kind string `json:"kind"`
 Capability WorkloadCapability `json:"capability"`
 State string `json:"state"`
 MemoryRatio *float64 `json:"memory_ratio,omitempty"`
 KVRatio *float64 `json:"kv_ratio,omitempty"`
}
type SchedulingPoolView struct {
 Pool string `json:"pool"`
 Revision uint64 `json:"revision"`
 Tuning SchedulingTuning `json:"tuning"`
 MaxMemoryRatio float64 `json:"max_memory_ratio"`
 MaxKVRatio float64 `json:"max_kv_ratio"`
 Queued int `json:"queued"`
 TokenAdmission *TokenAdmissionConfig `json:"token_admission,omitempty"`
 Tokenizing int `json:"tokenizing"`
 QualificationAvailable bool `json:"qualification_available,omitempty"`
 QualificationBusy bool `json:"qualification_busy,omitempty"`
 QualificationCooldownSeconds int `json:"qualification_cooldown_seconds,omitempty"`
 Qualification *QualificationRun `json:"qualification,omitempty"`
 QualificationRouting *QualificationRoutingView `json:"qualification_routing,omitempty"`
 Admitted uint64 `json:"admitted"`
 Rejected uint64 `json:"rejected"`
 TimedOut uint64 `json:"timed_out"`
 Cancelled uint64 `json:"cancelled"`
 Replicas []SchedulingReplicaView `json:"replicas"`
 Trace []SchedulingTrace `json:"trace"`
}
type SchedulingView struct { SchemaVersion int `json:"schema_version"`; Pools []SchedulingPoolView `json:"pools"` }
type SchedulingUpdate struct { Revision uint64 `json:"revision"`; Acknowledge bool `json:"acknowledge"`; Tuning SchedulingTuning `json:"tuning"` }
func (f *Fleet) initScheduling(c Config) {
 f.scheduler=map[string]*schedulingPool{}
 for pool,p:=range c.SchedulingPolicies {
  copied:=map[string]WorkloadCapability{}
  for id,v:=range p.Replicas{copied[id]=v};p.Replicas=copied
  if p.TokenAdmission!=nil {q:=*p.TokenAdmission;if q.RenderChat!=nil{render:=*q.RenderChat;q.RenderChat=&render};if q.QualificationRouting!=nil{routing:=*q.QualificationRouting;q.QualificationRouting=&routing};p.TokenAdmission=&q}
  f.scheduler[pool]=&schedulingPool{policy:p,revision:1}
 }
}
func (f *Fleet) SchedulingView() SchedulingView {
 out:=SchedulingView{SchemaVersion:1,Pools:[]SchedulingPoolView{}}
 if f==nil{return out}
 f.mu.Lock();defer f.mu.Unlock()
 now:=time.Now()
 for pool,s:=range f.scheduler {
  v:=SchedulingPoolView{Pool:pool,Revision:s.revision,Tuning:s.policy.Tuning,MaxMemoryRatio:s.policy.MaxMemoryRatio,MaxKVRatio:s.policy.MaxKVRatio,Queued:len(s.queue),TokenAdmission:s.policy.TokenAdmission,Tokenizing:s.tokenizing,
   Admitted:s.admitted,Rejected:s.rejected,TimedOut:s.timedOut,Cancelled:s.cancelled,Replicas:[]SchedulingReplicaView{},Trace:append([]SchedulingTrace{},s.trace...)}
  if s.policy.TokenAdmission!=nil {
   v.QualificationAvailable=true;v.QualificationBusy=f.qualificationRunning
   if left:=qualificationCooldown-now.Sub(f.lastQualification);left>0{v.QualificationCooldownSeconds=int((left+time.Second-1)/time.Second)}
   v.Qualification=f.qualificationViewLocked(s,now)
   v.QualificationRouting=f.qualificationRoutingViewLocked(pool,s,now)
  }
  for _,r:=range f.replicas {
   cap,ok:=s.policy.Replicas[r.view.ID];if !ok || r.view.Pool!=pool {continue}
   x:=SchedulingReplicaView{ID:r.view.ID,Node:r.view.Node,Engine:r.view.Engine,Kind:r.node.Kind,Capability:cap,State:r.view.State}
   if pressure,ok:=f.nodePressure[r.view.Node];ok && freshAt(pressure.At,now,nodePressureFreshness){p:=pressure.Ratio;x.MemoryRatio=&p}
   if freshAt(r.view.ObservedAt,now,freshness)&&validGauge(r.view.Metrics.KVCache,true){p:=*r.view.Metrics.KVCache;x.KVRatio=&p}
   v.Replicas=append(v.Replicas,x)
  }
  out.Pools=append(out.Pools,v)
 }
 sort.Slice(out.Pools,func(i,j int)bool{return out.Pools[i].Pool<out.Pools[j].Pool})
 return out
}
func (f *Fleet) UpdateScheduling(pool string,u SchedulingUpdate)(int,error) {
 if !nodeID.MatchString(pool)||!u.Acknowledge||u.Revision==0||ValidateSchedulingTuning(u.Tuning)!=nil{return 400,errors.New("invalid scheduling update")}
 if f==nil{return 409,errors.New("scheduler unavailable")}
 f.mu.Lock();defer f.mu.Unlock()
 s:=f.scheduler[pool];if s==nil{return 404,errors.New("scheduling not configured for pool")}
 if s.revision!=u.Revision||len(s.queue)!=0||s.tokenizing!=0{return 409,errors.New("schedule changed or queue/probe active; refresh")}
 s.policy.Tuning=u.Tuning;s.revision++;s.interactiveStreak=0
 return 200,nil
}

// Opt-in scheduler supports text chat only. A configured token budget is a
// conservative byte-based estimate, not an exact tokenizer/context guarantee.
// Never rewrite prompts or generation parameters. Unknown fields are rejected
// rather than allowing engine-specific context or output overrides.
func parseSchedulingWork(body []byte,model string,stream bool,render bool)(schedulingWork,error) {
 w:=schedulingWork{model:model,stream:stream,bytes:len(body)}
 if len(body)>schedulingMaxRequest || !placementLabel(model,512){return w,errors.New("request outside scheduling envelope")}
 var fields map[string]json.RawMessage
 if json.Unmarshal(body,&fields)!=nil{return w,errors.New("invalid request")}
 // Strict duplicate top-level keys, which different engines may interpret differently.
 dec:=json.NewDecoder(bytes.NewReader(body));if _,err:=dec.Token();err!=nil{return w,err}
 seen:=map[string]bool{}
 for dec.More(){key,err:=dec.Token();if err!=nil{return w,err};k,ok:=key.(string);if !ok||seen[k]{return w,errors.New("duplicate request field")};seen[k]=true;var raw json.RawMessage;if dec.Decode(&raw)!=nil{return w,errors.New("invalid request field")}}
 for k:=range fields {switch k {
 case "model","messages","stream","stream_options","max_tokens","max_completion_tokens","temperature","top_p","stop","seed","frequency_penalty","presence_penalty","logit_bias","logprobs","top_logprobs","tools","tool_choice","parallel_tool_calls","response_format","user","n","reasoning_effort":
 default:return w,errors.New("unsupported field for text workload scheduling")
 }}
 if _,ok:=fields["max_tokens"];ok {if _,both:=fields["max_completion_tokens"];both{return w,errors.New("ambiguous output budget")};if json.Unmarshal(fields["max_tokens"],&w.output)!=nil{return w,errors.New("invalid output budget")}}else if json.Unmarshal(fields["max_completion_tokens"],&w.output)!=nil{return w,errors.New("explicit output budget required")}
 if w.output<1||w.output>131072{return w,errors.New("explicit positive output budget required")}
 if raw,ok:=fields["n"];ok {var n int;if json.Unmarshal(raw,&n)!=nil||n!=1{return w,errors.New("only one completion is supported")}}
 // Render mode validates the full provider payload below, before preflight.
 if render{return w,nil}
 var messages []struct{Content json.RawMessage `json:"content"`}
 if json.Unmarshal(fields["messages"],&messages)!=nil||len(messages)==0{return w,errors.New("text messages required")}
 for _,m:=range messages {if len(m.Content)==0||bytes.Equal(bytes.TrimSpace(m.Content),[]byte("null")){continue};var text string;if json.Unmarshal(m.Content,&text)==nil{continue};var parts []struct{Type string `json:"type"`; Text string `json:"text"`};if json.Unmarshal(m.Content,&parts)!=nil||len(parts)==0{return w,errors.New("text-only messages required")};for _,p:=range parts{if p.Type!="text"{return w,errors.New("multimodal workload is not supported")}}}
 return w,nil
}
func workloadFits(cap WorkloadCapability,w schedulingWork) bool {
 if !basicWorkloadFits(cap,w){return false}
 if w.counted{return w.input+w.output<=min(cap.ContextTokens,w.contextLimit)}
 return w.bytes+w.output<=cap.ContextTokens
}
func (f *Fleet) workloadReason(r *replica,w *schedulingWork,now time.Time)string {
 if w==nil{return ""}
 s:=f.scheduler[r.view.Pool];if s==nil{return ""}
 cap,ok:=s.policy.Replicas[r.view.ID];if !ok||!workloadFits(cap,*w){return "workload_envelope"}
 if w.counted && len(r.view.Models)!=1{return "tokenizer_model_ambiguous"}
 if s.requireQualification() && f.qualificationEvidenceReasonLocked(r.view.Pool,s,r.view.ID,now)!=""{return "qualification_required"}
 return f.schedulerPressureReason(r,s,now)
}
func (f *Fleet) schedulerPressureReason(r *replica,s *schedulingPool,now time.Time)string {
 if limit:=s.policy.MaxMemoryRatio;limit>0 {
  p,ok:=f.nodePressure[r.view.Node];if !ok||!freshAt(p.At,now,nodePressureFreshness)||!validGauge(&p.Ratio,true){return "scheduler_memory_unknown"};if p.Ratio>=limit{return "scheduler_memory_limit"}
 }
 if limit:=s.policy.MaxKVRatio;limit>0 {if !freshAt(r.view.ObservedAt,now,freshness)||!validGauge(r.view.Metrics.KVCache,true){return "scheduler_kv_unknown"};if *r.view.Metrics.KVCache>=limit{return "scheduler_kv_limit"}}
 return ""
}
func (s *schedulingPool) next() *schedulingWaiter {
 var interactive,bulk *schedulingWaiter
 for _,w:=range s.queue {if w.interactive {if interactive==nil{interactive=w}}else if bulk==nil{bulk=w}}
 if interactive!=nil&&(bulk==nil||s.interactiveStreak<3){return interactive}
 return bulk
}
func (f *Fleet) removeWaiter(s *schedulingPool,w *schedulingWaiter) {
 for i,q:=range s.queue {if q==w {copy(s.queue[i:],s.queue[i+1:]);s.queue[len(s.queue)-1]=nil;s.queue=s.queue[:len(s.queue)-1];f.schedulerQueued--;f.schedulerBytes-=w.work.bytes;return}}
}
func (s *schedulingPool) record(w schedulingWork,interactive bool,outcome string,started time.Time,d RoutingDecision) {
 class:="bulk";if interactive{class="interactive"}
 if outcome!="admitted"{d.Selected=""}
 t:=SchedulingTrace{At:time.Now().UTC(),Model:w.model,Bytes:w.bytes,Output:w.output,Class:class,Outcome:outcome,Selected:d.Selected,WaitMS:time.Since(started).Milliseconds(),Reasons:[]string{}}
 if w.counted{input,limit:=w.input,w.contextLimit;t.InputTokens=&input;t.ReferenceContextLimit=&limit}
 if w.method!=""{t.CountMethod=w.method}
 if w.method=="render"{t.ToolDefinitions=w.render.tools;t.HistoryToolCalls=w.render.calls;t.InlineImages=w.render.images}
 for _,c:=range d.Candidates{if c.Reason!=""&&len(t.Reasons)<16{t.Reasons=append(t.Reasons,c.ID+": "+c.Reason)}}
 s.trace=append(s.trace,t);if len(s.trace)>32{s.trace=s.trace[len(s.trace)-32:]}
 switch outcome{case "admitted":s.admitted++;case "timeout":s.timedOut++;s.rejected++;case "cancelled":s.cancelled++;default:s.rejected++}
}
func (f *Fleet) scheduledAdmission(ctx context.Context,pool,model string,stream bool,body []byte)(*replica,*rolloutTicket,int) {
 f.mu.Lock();s:=f.scheduler[pool];f.mu.Unlock()
 if s==nil{r,t:=f.admitModeTracked(pool,model,stream);if r==nil{return nil,nil,503};return r,t,200}
 render:=s.policy.TokenAdmission!=nil&&s.policy.TokenAdmission.RenderChat!=nil
 w,err:=parseSchedulingWork(body,model,stream,render);if err!=nil{return nil,nil,400}
 start:=time.Now()
 f.mu.Lock()
 tuning:=s.policy.Tuning
 interactive:=w.bytes<=tuning.InteractiveBytes&&w.output<=tuning.InteractiveOutput
 finish:=func(outcome string,status int,d RoutingDecision)(*replica,*rolloutTicket,int){s.record(w,interactive,outcome,start,d);if status!=499 {if stats:=f.routingStats[pool];stats!=nil{stats.Rejected++;if d.CapacityBlocked{stats.CapacityRejected++}}};f.mu.Unlock();return nil,nil,status}
 fits,known:=false,false
 for _,cap:=range s.policy.Replicas{if cap.Model==w.model{known=true};if (s.policy.TokenAdmission!=nil&&basicWorkloadFits(cap,w)) || (s.policy.TokenAdmission==nil&&workloadFits(cap,w)){fits=true}}
 if !known{w.model=""}
 if !fits{return finish("envelope_rejected",422,RoutingDecision{})}
 if ctx.Err()!=nil{return finish("cancelled",499,RoutingDecision{})}
 if config:=s.policy.TokenAdmission;config!=nil {
  // Validate the selected contract before a reservation or network call.
  f.mu.Unlock()
  var input engines.TokenizeRequest
  var err error
  w.method="tokenize"
  if render{
   w.method="render"
   w.render,err=validateRenderInput(body,model,*config.RenderChat)
  }else{input,err=tokenAdmissionRequest(body,model)}
  f.mu.Lock()
  if err!=nil{return finish("tokenizer_unsupported_input",400,RoutingDecision{})}
  tuning=s.policy.Tuning;interactive=w.bytes<=tuning.InteractiveBytes&&w.output<=tuning.InteractiveOutput
  if ctx.Err()!=nil{return finish("cancelled",499,RoutingDecision{})}
  if s.requireQualification() && f.qualificationEvidenceReasonLocked(pool,s,config.ReferenceReplica,time.Now())!=""{return finish("qualification_required",503,RoutingDecision{})}
  r,status:=f.reserveTokenProbeLocked(s,pool,w,time.Now())
  if r==nil {outcome:="tokenizer_unavailable";if status==429{outcome="tokenizer_busy"}else if status==422{outcome="envelope_rejected"};return finish(outcome,status,RoutingDecision{})}
  epoch:=r.epoch
  stamp,revision:=qualificationIdentity(r),s.revision
  // Render response does not contain max_model_len. Use the declared
  // fixed reference context, and never accept a clamped output budget.
  referenceLimit:=s.policy.Replicas[r.view.ID].ContextTokens
  f.mu.Unlock()
  probeCtx,cancel:=context.WithTimeout(ctx,time.Duration(config.TimeoutMS)*time.Millisecond)
  var result engines.Tokenization
  if render{
   result.MaxModelLen=referenceLimit
   result.Count,err=r.adapter.(engines.ChatRenderer).RenderChat(probeCtx,engines.RenderRequest{Body:body,Model:model,OutputTokens:w.output,Images:w.render.images})
  }else{result,err=r.adapter.(engines.ChatTokenizer).TokenizeChat(probeCtx,input)}
  expired:=probeCtx.Err()!=nil
  cancel()
  f.mu.Lock()
  valid:=r.epoch==epoch&&r.visible()&&r.view.State=="active"&&!f.cordoned[r.view.Node]&&ready(r.view,time.Now())&&len(r.view.Models)==1&&exactModel(r.view.Models,model)&&!f.rolloutOwned(r)
  s.tokenizing--;f.tokenizing--;f.releaseLocked(r)
  if ctx.Err()!=nil{return finish("cancelled",499,RoutingDecision{})}
  if expired||!valid{return finish("tokenizer_unavailable",503,RoutingDecision{})}
  if s.requireQualification()&&(s.revision!=revision||qualificationIdentity(r)!=stamp||f.qualificationEvidenceReasonLocked(pool,s,config.ReferenceReplica,time.Now())!=""){return finish("qualification_required",503,RoutingDecision{})}
  if render&&errors.Is(err,engines.ErrRenderBudget){
   w.counted,w.input,w.contextLimit=true,result.Count,result.MaxModelLen
   return finish("renderer_output_clamped",422,RoutingDecision{})
  }
  if err!=nil{return finish("tokenizer_unavailable",503,RoutingDecision{})}
  w.counted,w.input,w.contextLimit=true,result.Count,result.MaxModelLen
 }
 fits=false;for _,cap:=range s.policy.Replicas{if workloadFits(cap,w){fits=true;break}}
 if !fits{return finish("envelope_rejected",422,RoutingDecision{})}
 if !f.hasQualifiedWorkloadLocked(pool,s,w,time.Now()){return finish("qualification_required",503,RoutingDecision{})}
 f.refreshRolloutsLocked(time.Now())
 best,d:=f.chooseWorkloadLocked(pool,model,stream,time.Now(),&w)
 if len(s.queue)==0&&best!=nil {ticket:=f.commitAdmissionLocked(best,pool,model);s.record(w,interactive,"admitted",start,d);f.mu.Unlock();return best,ticket,200}
 if len(s.queue)>=tuning.QueueLimit||f.schedulerQueued>=schedulingGlobalRequests||f.schedulerBytes+w.bytes>schedulingGlobalBytes{return finish("queue_full",429,d)}
 waiter:=&schedulingWaiter{work:w,interactive:interactive}
 s.queue=append(s.queue,waiter);f.schedulerQueued++;f.schedulerBytes+=w.bytes
 deadline:=start.Add(time.Duration(tuning.WaitMS)*time.Millisecond)
 if w.counted{deadline=time.Now().Add(time.Duration(tuning.WaitMS)*time.Millisecond)}
 f.mu.Unlock()
 ticker:=time.NewTicker(20*time.Millisecond);defer ticker.Stop()
 timer:=time.NewTimer(max(0,time.Until(deadline)));defer timer.Stop()
 for {
  select{case <-ctx.Done():case <-timer.C:case <-ticker.C:}
  f.mu.Lock()
  now:=time.Now()
  if ctx.Err()!=nil {f.removeWaiter(s,waiter);return finish("cancelled",499,RoutingDecision{})}
  if !f.hasQualifiedWorkloadLocked(pool,s,w,now){f.removeWaiter(s,waiter);return finish("qualification_required",503,RoutingDecision{})}
  if !now.Before(deadline){f.removeWaiter(s,waiter);return finish("timeout",503,d)}
  if s.next()==waiter {
   f.refreshRolloutsLocked(now);best,d=f.chooseWorkloadLocked(pool,model,stream,now,&w)
   if best!=nil {
    f.removeWaiter(s,waiter)
    if interactive{s.interactiveStreak=min(3,s.interactiveStreak+1)}else{s.interactiveStreak=0}
    ticket:=f.commitAdmissionLocked(best,pool,model);s.record(w,interactive,"admitted",start,d);f.mu.Unlock();return best,ticket,200
   }
  }
  f.mu.Unlock()
 }
}
func SchedulingError(status int)string {
 switch status {case 400:return "invalid workload or explicit output budget";case 422:return "request exceeds configured model workload envelope";case 429:return "scheduler queue full";case 499:return "request cancelled";default:return "no ready replica for model"}
}
