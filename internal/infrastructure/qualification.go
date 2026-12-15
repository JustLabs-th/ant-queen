package infrastructure

import (
 "context"
 "encoding/json"
 "errors"
 "sort"
 "time"

 "ant-queen/internal/infrastructure/engines"
)

const (
 qualificationTTL=15*time.Minute
 qualificationCooldown=time.Minute
 qualificationDeadline=90*time.Second
 qualificationOutput=1
)
type QualificationRequest struct {
 Revision uint64 `json:"revision"`
 Acknowledge bool `json:"acknowledge"`
}
type QualificationCheck struct {
 Case string `json:"case"`
 State string `json:"state"`
 InputTokens int `json:"input_tokens,omitempty"`
 ReferenceTokens int `json:"reference_tokens,omitempty"`
 ContextLimit int `json:"context_limit,omitempty"`
 Reason string `json:"reason,omitempty"`
}
type QualificationResult struct {
 Replica string `json:"replica"`
 State string `json:"state"`
 Reason string `json:"reason,omitempty"`
 Checks []QualificationCheck `json:"checks"`
 stamp qualificationStamp
}
type QualificationRun struct {
 Pool string `json:"pool"`
 Model string `json:"model"`
 Reference string `json:"reference_replica"`
 Method string `json:"method"`
 State string `json:"state"`
 Source string `json:"source,omitempty"`
 Revision uint64 `json:"revision"`
 StartedAt time.Time `json:"started_at"`
 FinishedAt *time.Time `json:"finished_at,omitempty"`
 Cases []string `json:"cases"`
 Results []QualificationResult `json:"results"`
 Reason string `json:"reason,omitempty"`
 lifecycle *qualificationLifecycle
}
type qualificationStamp struct {
 found bool
 epoch, observation uint64
 definition string
}
type qualificationCase struct {
 name string
 body []byte
 images int
}

func qualificationCases(config TokenAdmissionConfig,model string)[]qualificationCase {
 out:=[]qualificationCase{}
 add:=func(name string, messages []map[string]any, extras map[string]any,images int){
  data:=map[string]any{"model":model,"messages":messages,"max_tokens":qualificationOutput}
  for k,v:=range extras{data[k]=v}
  body,_:=json.Marshal(data)
  out=append(out,qualificationCase{name:name,body:body,images:images})
 }
 add("text",[]map[string]any{{"role":"user","content":"Compatibility check: hello, world! 123.\n\t  Spaces."}},nil,0)
 add("multiturn_unicode",[]map[string]any{
  {"role":"system","content":"Synthetic compatibility test."},
  {"role":"user","content":"ภาษาไทย 日本語 café 😀"},
  {"role":"assistant","content":"Test reply."},
  {"role":"user","content":"Continue."},
 },nil,0)
 if config.RenderChat!=nil&&config.RenderChat.AllowTools{
  add("tool_history",[]map[string]any{
   {"role":"user","content":"Find the test record."},
   {"role":"assistant","content":nil,"tool_calls":[]any{map[string]any{"id":"call_qualification","type":"function","function":map[string]any{"name":"lookup","arguments":`{"key":"test"}`}}}},
   {"role":"tool","tool_call_id":"call_qualification","content":"synthetic result"},
  },map[string]any{"tools":[]any{map[string]any{"type":"function","function":map[string]any{"name":"lookup","parameters":map[string]any{"type":"object","properties":map[string]any{"key":map[string]any{"type":"string"}}}}}}, "tool_choice":"auto"},0)
 }
 if config.RenderChat!=nil&&config.RenderChat.AllowInlineImages{
  add("inline_image",[]map[string]any{{"role":"user","content":[]any{
   map[string]any{"type":"text","text":"Synthetic image test."},
   map[string]any{"type":"image_url","image_url":map[string]any{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAIAAACQkWg2AAAAFklEQVR4nGMQ7DAmCTGMahjVMHw1AABTWMwBDIVnWQAAAABJRU5ErkJggg=="}},
  }}},nil,1)
 }
 return out
}

func (f *Fleet) qualificationReplicaLocked(pool,id string)*replica{
 for _,r:=range f.replicas{if r.view.ID==id&&r.view.Pool==pool{return r}}
 return nil
}
func qualificationIdentity(r *replica)qualificationStamp{
 if r==nil||!r.visible(){return qualificationStamp{}}
 return qualificationStamp{true,r.epoch,r.qualificationEpoch,r.definition}
}
func (f *Fleet) qualificationCurrentLocked(pool,id,model string,stamp qualificationStamp,now time.Time)bool{
 r:=f.qualificationReplicaLocked(pool,id)
 return stamp.found&&qualificationIdentity(r)==stamp&&r.view.State=="active"&&!f.cordoned[r.view.Node]&&ready(r.view,now)&&freshAt(r.view.ObservedAt,now,freshness)&&len(r.view.Models)==1&&exactModel(r.view.Models,model)
}

// Called under f.mu; qualification must not take capacity from active inference,
// queued work, lifecycle orchestration, or a simultaneous tokenizer probe.
func (f *Fleet) qualificationReasonLocked(s *schedulingPool,r *replica,model string,now time.Time,l *qualificationLifecycle)string{
 if r==nil||!r.visible(){return "not_registered"}
 candidate:=*r
 drained:=l!=nil&&l.preflight&&l.candidate==r.view.ID&&r.view.State=="drained"
 if drained{candidate.view.State="active"}
 if why:=f.replicaRoutingReason(&candidate,now);why!=""{return why}
 if !freshAt(r.view.ObservedAt,now,freshness){return "unready_or_stale"}
 if f.maintenanceLocked()||(activationOwned(r)&&!(drained&&l.kind=="rollout")){return "operation_active"}
 if l==nil{if f.performanceGuardLocked(r,nil,now)!=""{return "operation_active"}}else if !f.lifecycleScopeValidLocked(r.view.Pool,l,now){return "operation_changed"}
 if s.tokenizing!=0||len(s.queue)!=0||f.tokenizing>=globalTokenProbes||f.poolAtCapacity(r.view.Pool)||f.poolInFlight(r.view.Pool)!=0||!r.view.Metrics.Idle(){return "busy_or_idle_unknown"}
 if r.adapter.Name()!="vllm"||len(r.view.Models)!=1||!exactModel(r.view.Models,model){return "unsupported_or_model_mismatch"}
 if _,ok:=r.adapter.(engines.ChatFingerprintProbe);!ok{return "unsupported_adapter"}
 return f.schedulerPressureReason(r,s,now)
}

func (f *Fleet) StartQualification(pool string,req QualificationRequest)(int,error){
 if !nodeID.MatchString(pool)||!req.Acknowledge||req.Revision==0{return 400,errors.New("invalid compatibility qualification approval")}
 if f==nil{return 409,errors.New("scheduler unavailable")}
 f.mu.Lock();defer f.mu.Unlock()
 return f.startQualificationLocked(pool,req.Revision,"manual")
}

func (f *Fleet) startQualificationLocked(pool string,revision uint64,source string)(int,error){
 return f.startScopedQualificationLocked(pool,revision,source,nil,nil)
}
func (f *Fleet) startScopedQualificationLocked(pool string,revision uint64,source string,l *qualificationLifecycle,selected []string)(int,error){
 s:=f.scheduler[pool]
 if s==nil||s.policy.TokenAdmission==nil{return 404,errors.New("token admission not configured for pool")}
 now:=time.Now().UTC()
 if s.revision!=revision||f.qualificationRunning||now.Sub(f.lastQualification)<qualificationCooldown||f.ctx==nil||f.ctx.Err()!=nil{return 409,errors.New("qualification busy, cooling down, or policy changed")}
 config:=*s.policy.TokenAdmission
 ref:=f.qualificationReplicaLocked(pool,config.ReferenceReplica)
 model:=s.policy.Replicas[config.ReferenceReplica].Model
 if f.qualificationReasonLocked(s,ref,model,now,l)!=""{return 409,errors.New("reference must be ready, idle and eligible")}
 cases:=qualificationCases(config,model)
 method:="tokenize";if config.RenderChat!=nil{method="render"}
 run:=&QualificationRun{Pool:pool,Model:model,Reference:config.ReferenceReplica,Method:method,State:"running",Source:source,Revision:s.revision,StartedAt:now,Cases:[]string{},Results:[]QualificationResult{},lifecycle:l}
 for _,c:=range cases{run.Cases=append(run.Cases,c.name)}
 ids:=make([]string,0,len(s.policy.Replicas))
 if l==nil{for id:=range s.policy.Replicas{if id!=run.Reference{ids=append(ids,id)}}}else{for _,id:=range selected{if id!=run.Reference{ids=append(ids,id)}}}
 sort.Strings(ids);ids=append([]string{run.Reference},ids...)
 for _,id:=range ids{run.Results=append(run.Results,QualificationResult{Replica:id,State:"pending",Checks:[]QualificationCheck{},stamp:qualificationIdentity(f.qualificationReplicaLocked(pool,id))})}
 s.qualification=run;f.qualificationRunning=true;f.lastQualification=now;f.lastQualificationPool=pool
 if l!=nil{f.markLifecycleCheckingLocked(pool,l)}
 go f.runQualification(s,run,config,cases)
 return 202,nil
}

// Probe at most one fixed payload at a time, with the same slot accounting as
// customer token admission. Retain only synthetic fingerprints in local memory.
func (f *Fleet) qualificationProbe(ctx context.Context,s *schedulingPool,run *QualificationRun,res QualificationResult,c qualificationCase,config TokenAdmissionConfig,reference qualificationStamp)(engines.PromptFingerprint,QualificationCheck){
 result:=QualificationCheck{Case:c.name,State:"skipped"}
 f.mu.Lock()
 now:=time.Now()
 r:=f.qualificationReplicaLocked(run.Pool,res.Replica)
 if ctx.Err()!=nil{result.Reason="qualification_deadline";f.mu.Unlock();return engines.PromptFingerprint{},result}
 if s.revision!=run.Revision||!f.qualificationRunCurrentLocked(run,run.Reference,reference,now){result.Reason="reference_or_policy_changed";f.mu.Unlock();return engines.PromptFingerprint{},result}
 if !f.qualificationRunCurrentLocked(run,res.Replica,res.stamp,now){result.Reason="replica_not_ready_or_changed";f.mu.Unlock();return engines.PromptFingerprint{},result}
 cap:=s.policy.Replicas[res.Replica]
 if why:=f.qualificationReasonLocked(s,r,run.Model,now,run.lifecycle);why!=""{result.Reason=why;f.mu.Unlock();return engines.PromptFingerprint{},result}
 if !basicWorkloadFits(cap,schedulingWork{model:run.Model,bytes:len(c.body),output:qualificationOutput}){result.Reason="fixture_exceeds_declared_envelope";f.mu.Unlock();return engines.PromptFingerprint{},result}
 adapter:=r.adapter.(engines.ChatFingerprintProbe)
 r.view.InFlight++;s.tokenizing++;f.tokenizing++
 f.mu.Unlock()
 probeCtx,cancel:=context.WithTimeout(ctx,time.Duration(config.TimeoutMS)*time.Millisecond)
 var fp engines.PromptFingerprint
 var err error
 if config.RenderChat!=nil{
  // Validate the synthetic request with exactly the normal provider contract.
  if _,err=validateRenderInput(c.body,run.Model,*config.RenderChat);err==nil{fp,err=adapter.FingerprintRender(probeCtx,engines.RenderRequest{Body:c.body,Model:run.Model,OutputTokens:qualificationOutput,Images:c.images})}
 }else{
  var in engines.TokenizeRequest
  if in,err=tokenAdmissionRequest(c.body,run.Model);err==nil{fp,err=adapter.FingerprintTokenize(probeCtx,in)}
 }
 expired:=probeCtx.Err()!=nil;cancel()
 f.mu.Lock()
 s.tokenizing--;f.tokenizing--;f.releaseLocked(r)
 valid:=s.revision==run.Revision&&f.qualificationRunCurrentLocked(run,res.Replica,res.stamp,time.Now())&&f.qualificationRunCurrentLocked(run,run.Reference,reference,time.Now())
 f.mu.Unlock()
 if !valid{result.Reason="replica_or_reference_changed";return engines.PromptFingerprint{},result}
 if err!=nil||expired{
  result.State="error";result.Reason="engine_probe_failed_or_invalid_response"
  if errors.Is(err,engines.ErrRenderBudget){result.Reason="renderer_output_clamped"}
  return engines.PromptFingerprint{},result
 }
 result.InputTokens=fp.Count
 result.ContextLimit=cap.ContextTokens
 if config.RenderChat==nil{result.ContextLimit=fp.MaxModelLen}
 if fp.Count<1||fp.Digest==([32]byte{})||result.ContextLimit<cap.ContextTokens||fp.Count+qualificationOutput>cap.ContextTokens{
  result.State="error";result.Reason="declared_context_not_supported";return engines.PromptFingerprint{},result
 }
 result.State="passed"
 return fp,result
}

func (f *Fleet) runQualification(s *schedulingPool,run *QualificationRun,config TokenAdmissionConfig,cases []qualificationCase){
 ctx,cancel:=context.WithTimeout(f.ctx,qualificationDeadline);defer cancel()
 f.mu.Lock()
 targets:=append([]QualificationResult{},run.Results...)
 f.mu.Unlock()
 baseline:=make([]engines.PromptFingerprint,len(cases))
 reference:=targets[0].stamp
 referencePassed:=false
 for i,res:=range targets{
  res.Checks=[]QualificationCheck{}
  if i!=0&&!referencePassed{res.State="skipped";res.Reason="reference_not_qualified"}else{
   res.State="passed"
   var observedContext int
   for j,c:=range cases{
    fp,check:=f.qualificationProbe(ctx,s,run,res,c,config,reference)
    if check.State=="passed"{
     if observedContext==0{observedContext=check.ContextLimit}else if observedContext!=check.ContextLimit{check.State="error";check.Reason="context_limit_changed"}
     if check.State=="passed"&&i==0{
      // Repeat each reference fixture to catch unstable prompt rendering.
      repeat,again:=f.qualificationProbe(ctx,s,run,res,c,config,reference)
      if again.State!="passed"{check=again}else if repeat!=fp{check.State="mismatch";check.Reason="unstable_reference"}else{baseline[j]=fp;check.ReferenceTokens=fp.Count}
     }else if i!=0{
      check.ReferenceTokens=baseline[j].Count
      if check.State=="passed"&&(fp.Count!=baseline[j].Count||fp.Digest!=baseline[j].Digest){check.State="mismatch";check.Reason="token_sequence_or_image_span_mismatch"}
     }
    }
    res.Checks=append(res.Checks,check)
    if check.State!="passed"{res.State=check.State;res.Reason=check.Reason;break}
   }
   if i==0{referencePassed=res.State=="passed"}
  }
  f.mu.Lock();run.Results[i]=res
  if config.QualificationRouting!=nil{f.recordQualificationEvidenceLocked(s,run,res,reference,baseline,time.Now())}
  f.mu.Unlock()
 }
 f.mu.Lock();defer f.mu.Unlock()
 now:=time.Now().UTC();run.FinishedAt=&now;f.qualificationRunning=false
 run.State="passed"
 if len(targets)<2{run.State="incomplete";run.Reason="no_comparable_replica"}
 for _,res:=range run.Results{
  if res.State=="error"||res.State=="mismatch"{run.State="failed";run.Reason="qualification_failed";break}
  if res.State!="passed"{run.State="incomplete";run.Reason="not_all_replicas_checked"}
 }
 f.finishLifecycleQualificationLocked(s,run,now)
}

// Clone the latest report while locked; no retained token IDs, digests, images,
// tool contents or mutable slices escape Fleet. The latest report is separate
// from optional per-replica routing evidence.
func (f *Fleet) qualificationViewLocked(s *schedulingPool,now time.Time)*QualificationRun{
 if s.qualification==nil{return nil}
 run:=*s.qualification
 run.Cases=append([]string{},run.Cases...)
 run.Results=append([]QualificationResult{},run.Results...)
 for i:=range run.Results{run.Results[i].Checks=append([]QualificationCheck{},run.Results[i].Checks...)}
 if run.State=="running"{return &run}
 if run.FinishedAt==nil||now.Sub(*run.FinishedAt)>qualificationTTL||s.revision!=run.Revision{
  run.State="stale";run.Reason="qualification_expired_or_policy_changed"
  for i:=range run.Results{res:=&run.Results[i];if res.State=="passed"||res.State=="mismatch"||res.State=="error"{res.State="stale";res.Reason=run.Reason}}
  return &run
 }
 referenceCurrent:=f.qualificationCurrentLocked(run.Pool,run.Reference,run.Model,run.Results[0].stamp,now)
 for i:=range run.Results{
  res:=&run.Results[i]
  if res.State!="passed"&&res.State!="mismatch"&&res.State!="error"{continue}
  if !referenceCurrent||!f.qualificationCurrentLocked(run.Pool,res.Replica,run.Model,res.stamp,now){
   res.State="stale";res.Reason="replica_or_reference_changed";run.State="stale";run.Reason="replica_or_reference_changed"
  }
 }
 return &run
}
