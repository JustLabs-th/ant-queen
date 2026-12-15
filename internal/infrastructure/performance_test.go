package infrastructure

import (
 "net/http"
 "testing"
 "time"
)

func performanceTestStage(p CapacityPlan,n int,first float64,in,out int64) CapacityStage {
 s:=CapacityStage{Concurrency:n,Waves:capacityWaves,DurationMS:1000,Samples:[]BenchmarkSample{}}
 for i:=0;i<n*capacityWaves;i++ {ms:=first+float64(i);s.Samples=append(s.Samples,BenchmarkSample{FirstOutputMS:&ms,LatencyMS:ms+100,InputTokens:&in,OutputTokens:&out})}
 return summarizeCapacity(s,p)
}
func TestPerformanceProfilesAndComparableEvidence(t *testing.T) {
 profiles:=performanceProfiles()
 if len(profiles)!=3{t.Fatal(profiles)}
 for _,p:=range profiles{if ValidateCapacityPlan(p.Plan)!=nil||profileID(p.Plan)!=p.ID{t.Fatal(p)}}
 p:=profiles[0].Plan;p.MaxConcurrency=2
 now:=time.Now().UTC()
 makeRun:=func(id,node string,first float64,in,out int64)CapacityRun{return CapacityRun{ID:id,Replica:id,Node:node,Pool:"coding",Model:"qwen",Plan:p,State:"completed",FinishedAt:&now,definition:"def",epoch:1,Stages:[]CapacityStage{performanceTestStage(p,1,first,in,out),performanceTestStage(p,2,first,in,out)}}}
 a,b:=makeRun("a","spark",100,200,64),makeRun("b","gpu",200,201,64)
 makeTarget:=func(r CapacityRun)CapacityTarget{return CapacityTarget{Replica:r.Replica,Node:r.Node,Engine:"vllm",Pool:r.Pool,Model:r.Model,definition:r.definition,epoch:r.epoch,MaxConcurrency:4,MaxPromptBytes:65536,MaxOutputTokens:256}}
 ta,tb:=makeTarget(a),makeTarget(b)
 ta.schedulerConfigured=true;ta.schedulerCapability=&WorkloadCapability{Model:"qwen",MaxRequestBytes:4096,ContextTokens:8192,MaxOutputTokens:64};ta.schedulerTuning=SchedulingTuning{InteractiveBytes:4096,InteractiveOutput:64}
 r,c:=performanceReport([]CapacityRun{a,b},[]CapacityTarget{ta,tb},now)
 if len(r)!=2||len(c)!=1||r[0].SuggestedConcurrency!=1||r[0].HighestPassing!=2||r[0].Samples!=2||r[0].P50FirstOutputMS!=100||r[0].P95FirstOutputMS!=101||r[0].P95LatencyMS!=201||r[0].SchedulerClass!="interactive"||c[0].Concurrency!=2 {t.Fatalf("measurements %+v comparisons %+v",r,c)}
 // Output length drift, distinct-node requirement and epoch changes fail closed.
 b=makeRun("b","gpu",200,201,54)
 if _,c=performanceReport([]CapacityRun{a,b},[]CapacityTarget{ta,tb},now);len(c)!=0{t.Fatal("incomparable output counts")}
 b=makeRun("b","gpu",200,201,64)
 tb.Node=ta.Node
 if _,c=performanceReport([]CapacityRun{a,b},[]CapacityTarget{ta,tb},now);len(c)!=0{t.Fatal("same node compared")}
 tb.Node="gpu";tb.epoch++
 if rows,_:=performanceReport([]CapacityRun{a,b},[]CapacityTarget{ta,tb},now);len(rows)!=1{t.Fatal("stale epoch")}
 // Most recent failed attempt blocks that profile only.
 failed:=a;failed.State="interrupted";failed.ID="new"
 generation:=a;generation.ID="another-profile";generation.Plan=profiles[1].Plan;generation.Stages=[]CapacityStage{performanceTestStage(generation.Plan,1,100,400,256)}
 if rows,_:=performanceReport([]CapacityRun{failed,a,generation},[]CapacityTarget{ta},now);len(rows)!=1||rows[0].Profile!="generation"{t.Fatal("latest failed/profile isolation",rows)}
 if rows,_:=performanceReport([]CapacityRun{a},[]CapacityTarget{ta},now.Add(25*time.Hour));len(rows)!=0{t.Fatal("expired measurements")}
}
func TestPerformanceBenchmarkGuard(t *testing.T) {
 s:=testEngine(t,"qwen",func(w http.ResponseWriter,_ *http.Request){t.Error("unexpected generation")},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"})
 f:=testFleet(t,s.URL);a:=optedCapacity(t,f);r:=f.replicas[0];p:=capacityTestPlan()
 f.initScheduling(Config{SchedulingPolicies:map[string]SchedulingPolicy{"pool":{Tuning:SchedulingTuning{QueueLimit:4,WaitMS:100,InteractiveBytes:512,InteractiveOutput:32},Replicas:map[string]WorkloadCapability{"r0":{Model:"qwen",MaxRequestBytes:512,MaxOutputTokens:64,ContextTokens:4096}}}}})
 if a.StartCapacityBenchmark(f,"r0",p)==nil{t.Fatal("scheduler envelope bypassed")}
 cap:=f.scheduler["pool"].policy.Replicas["r0"];cap.MaxRequestBytes=2048;f.scheduler["pool"].policy.Replicas["r0"]=cap
 f.scheduler["pool"].queue=[]*schedulingWaiter{{}}
 if a.StartCapacityBenchmark(f,"r0",p)==nil{t.Fatal("queued work bypassed")}
 f.scheduler["pool"].queue=nil
 f.rollouts=map[string]*RolloutRun{"pool":{State:"running"}}
 if a.StartCapacityBenchmark(f,"r0",p)==nil{t.Fatal("canary guard bypassed")}
 delete(f.rollouts,"pool")
 f.scaling=map[string]*ScalingRun{"pool":{State:"running"}}
 if a.StartCapacityBenchmark(f,"r0",p)==nil{t.Fatal("scaling guard bypassed")}
 delete(f.scaling,"pool")
 if r.view.InFlight!=0||r.view.Benchmarking{t.Fatal("reservation leaked")}
}
