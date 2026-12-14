package infrastructure

import (
 "math"
 "sort"
 "time"
)

// Profiles are reproducible synthetic workloads, not model-specific token counts.
// Concurrency remains adjustable under the existing operator ceilings.
type PerformanceProfile struct {
 ID string `json:"id"`
 Label string `json:"label"`
 Plan CapacityPlan `json:"plan"`
}
func performanceProfiles() []PerformanceProfile {
 return []PerformanceProfile{
  {"interactive","Interactive",CapacityPlan{MaxConcurrency:1,PromptBytes:1024,OutputTokens:64,FirstOutputTargetMS:5000,LatencyTargetMS:30000}},
  {"generation","Generation",CapacityPlan{MaxConcurrency:1,PromptBytes:4096,OutputTokens:256,FirstOutputTargetMS:10000,LatencyTargetMS:60000}},
  {"long-context","Long-context probe",CapacityPlan{MaxConcurrency:1,PromptBytes:65536,OutputTokens:128,FirstOutputTargetMS:30000,LatencyTargetMS:60000}},
 }
}
func profileID(p CapacityPlan) string {
 p.MaxConcurrency=1
 for _,profile:=range performanceProfiles(){if p==profile.Plan{return profile.ID}}
 return ""
}
type PerformanceMeasurement struct {
 Profile string `json:"profile"`
 RunID string `json:"run_id"`
 Replica string `json:"replica"`
 Node string `json:"node"`
 Engine string `json:"engine"`
 Pool string `json:"pool"`
 Model string `json:"model"`
 FinishedAt time.Time `json:"finished_at"`
 HighestPassing int `json:"highest_passing"`
 SuggestedConcurrency int `json:"suggested_concurrency"`
 Samples int `json:"samples"`
 P50FirstOutputMS float64 `json:"p50_first_output_ms"`
 P95FirstOutputMS float64 `json:"p95_first_output_ms"`
 P95LatencyMS float64 `json:"p95_latency_ms"`
 OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
 PromptTokensMin int64 `json:"prompt_tokens_min"`
 PromptTokensMax int64 `json:"prompt_tokens_max"`
 OutputTokensMin int64 `json:"output_tokens_min"`
 OutputTokensMax int64 `json:"output_tokens_max"`
 SchedulerEnvelope string `json:"scheduler_envelope"`
 SchedulerClass string `json:"scheduler_class,omitempty"`
}
type PerformanceComparison struct {
 Profile string `json:"profile"`
 Pool string `json:"pool"`
 Model string `json:"model"`
 Concurrency int `json:"concurrency"`
 ReplicaA string `json:"replica_a"`
 ReplicaB string `json:"replica_b"`
 RunA string `json:"run_a"`
 RunB string `json:"run_b"`
 OutputTPSA float64 `json:"output_tps_a"`
 OutputTPSB float64 `json:"output_tps_b"`
 P95FirstOutputA float64 `json:"p95_first_output_a"`
 P95FirstOutputB float64 `json:"p95_first_output_b"`
}

type performanceStats struct {
 count int
 p50,p95,latency,tps float64
 inMin,inMax,outMin,outMax int64
}
func percentile(sorted []float64,p float64) float64 {
 return sorted[max(0,int(math.Ceil(p*float64(len(sorted))))-1)]
}
// Nearest-rank percentiles of a small measured sample, not estimated production percentiles.
func stagePerformance(s CapacityStage) (performanceStats,bool) {
 var r performanceStats
 if !s.Passed || s.Concurrency<1 || s.Concurrency>capacityMaxConcurrency || s.Waves!=capacityWaves || len(s.Samples)!=capacityWaves*s.Concurrency || s.AggregateTokensPerSecond==nil || !validGauge(s.AggregateTokensPerSecond,false) || *s.AggregateTokensPerSecond<=0{return r,false}
 r.tps=*s.AggregateTokensPerSecond
 first,latency:=[]float64{},[]float64{}
 for _,sample:=range s.Samples {
  if sample.Error!="" || !validGauge(sample.FirstOutputMS,false) || !validGauge(&sample.LatencyMS,false) || sample.LatencyMS<*sample.FirstOutputMS || sample.InputTokens==nil || sample.OutputTokens==nil || *sample.InputTokens<=0 || *sample.OutputTokens<=0{return performanceStats{},false}
  first=append(first,*sample.FirstOutputMS);latency=append(latency,sample.LatencyMS)
  in,out:=*sample.InputTokens,*sample.OutputTokens
  if r.count==0 {r.inMin,r.inMax,r.outMin,r.outMax=in,in,out,out} else {r.inMin=min(r.inMin,in);r.inMax=max(r.inMax,in);r.outMin=min(r.outMin,out);r.outMax=max(r.outMax,out)}
  r.count++
 }
 sort.Float64s(first);sort.Float64s(latency)
 r.p50,r.p95,r.latency=percentile(first,.5),percentile(first,.95),percentile(latency,.95)
 return r,true
}
func similarTokens(a,b,c,d int64)bool {
 lo,hi:=min(a,c),max(b,d)
 return lo>0 && float64(hi)<=1.05*float64(lo)
}
// Latest run per replica + exact preset only. Invalid/rejected latest evidence
// must not fall back to an older successful run. Existing custom runs remain
// visible through the generic capacity history.
func performanceReport(runs []CapacityRun,targets []CapacityTarget,now time.Time)([]PerformanceMeasurement,[]PerformanceComparison) {
 out:=[]PerformanceMeasurement{};comparisons:=[]PerformanceComparison{}
 type key struct{replica,profile string}
 type measured struct {row PerformanceMeasurement;stages map[int]performanceStats}
 latest:=map[key]bool{}
 current:=map[string]CapacityTarget{}
 for _,t:=range targets{current[t.Replica]=t}
 entries:=[]measured{}
 for _,run:=range runs {
  id:=profileID(run.Plan);if id==""{continue}
  k:=key{run.Replica,id};if latest[k]{continue};latest[k]=true
  t,ok:=current[run.Replica]
  if !ok || run.State!="completed" || run.FinishedAt==nil || !freshAt(*run.FinishedAt,now,capacityResultFreshness) || t.definition!=run.definition || t.epoch!=run.epoch || t.Model!=run.Model || t.Pool!=run.Pool || !capacityPlanAllowed(ReplicaConfig{BenchmarkMaxConcurrency:t.MaxConcurrency,BenchmarkMaxPromptBytes:t.MaxPromptBytes,BenchmarkMaxOutputTokens:t.MaxOutputTokens},run.Plan){continue}
  stages:=map[int]performanceStats{};levels:=[]int{}
  for _,s:=range run.Stages {stats,ok:=stagePerformance(s);if !ok{break};if len(levels)>0 && s.Concurrency<=levels[len(levels)-1]{break};stages[s.Concurrency]=stats;levels=append(levels,s.Concurrency)}
  if len(levels)==0{continue}
  level:=levels[max(0,len(levels)-2)];s:=stages[level]
  envelope,class:="not_configured",""
  if t.schedulerCapability!=nil {
   work:=benchmarkWork(run.Model,run.Plan)
   envelope="outside_envelope"
   if workloadFits(*t.schedulerCapability,work){envelope="fits_declared_envelope";class="bulk";if work.bytes<=t.schedulerTuning.InteractiveBytes&&work.output<=t.schedulerTuning.InteractiveOutput{class="interactive"}}
  } else if t.schedulerConfigured {envelope="outside_envelope"}
  row:=PerformanceMeasurement{Profile:id,RunID:run.ID,Replica:run.Replica,Node:t.Node,Engine:t.Engine,Pool:run.Pool,Model:run.Model,FinishedAt:*run.FinishedAt,HighestPassing:levels[len(levels)-1],SuggestedConcurrency:level,Samples:s.count,P50FirstOutputMS:s.p50,P95FirstOutputMS:s.p95,P95LatencyMS:s.latency,OutputTokensPerSecond:s.tps,PromptTokensMin:s.inMin,PromptTokensMax:s.inMax,OutputTokensMin:s.outMin,OutputTokensMax:s.outMax,SchedulerEnvelope:envelope,SchedulerClass:class}
  entries=append(entries,measured{row,stages})
 }
 sort.Slice(entries,func(i,j int)bool{a,b:=entries[i].row,entries[j].row;if a.Profile!=b.Profile{return a.Profile<b.Profile};return a.Replica<b.Replica})
 for i,a:=range entries {
  out=append(out,a.row)
  for _,b:=range entries[i+1:] {
   if a.row.Profile!=b.row.Profile || a.row.Pool!=b.row.Pool || a.row.Model!=b.row.Model || a.row.Node==b.row.Node || a.row.Node=="" || b.row.Node==""{continue}
   level:=0
   for n,s:=range a.stages {if other,ok:=b.stages[n];ok && n>level && similarTokens(s.inMin,s.inMax,other.inMin,other.inMax) && similarTokens(s.outMin,s.outMax,other.outMin,other.outMax){level=n}}
   if level==0{continue}
   x,y:=a.stages[level],b.stages[level]
   comparisons=append(comparisons,PerformanceComparison{a.row.Profile,a.row.Pool,a.row.Model,level,a.row.Replica,b.row.Replica,a.row.RunID,b.row.RunID,x.tps,y.tps,x.p95,y.p95})
  }
 }
 return out,comparisons
}

// Use the exact serialized synthetic request length, including JSON overhead.
func benchmarkWork(model string,p CapacityPlan) schedulingWork {
 return schedulingWork{model:model,stream:true,bytes:len(benchmarkPayload(model,capacityPrompt(p.PromptBytes,"probe",0),p.OutputTokens)),output:p.OutputTokens}
}
func (f *Fleet) performanceGuardLocked(r *replica,p *CapacityPlan,now time.Time) string {
 if run:=f.rollouts[r.view.Pool];run!=nil&&run.State=="running"{return "pool has active canary rollout"}
 if run:=f.scaling[r.view.Pool];run!=nil&&run.State=="running"{return "pool has active auto scaling"}
 if s:=f.scheduler[r.view.Pool];s!=nil {
  if len(s.queue)>0{return "pool has queued workloads"}
  if p!=nil {work:=benchmarkWork(r.spec.BenchmarkModel,*p);if why:=f.workloadReason(r,&work,now);why!=""{return why}}
 }
 return ""
}
