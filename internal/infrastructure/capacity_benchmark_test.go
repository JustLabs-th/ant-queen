package infrastructure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func optedCapacity(t *testing.T,f *Fleet) *Analytics {
	t.Helper()
	r:=f.replicas[0]
	r.spec.BenchmarkModel="qwen"
	r.spec.BenchmarkMaxConcurrency=4
	r.spec.BenchmarkMaxPromptBytes=1024
	r.spec.BenchmarkMaxOutputTokens=64
	a,err:=NewAnalytics(Config{Analytics:&AnalyticsConfig{Benchmark:true,CapacityBenchmark:true}})
	if err!=nil {t.Fatal(err)}
	action(t,f,"r0","resume",200)
	return a
}
func capacityTestPlan() CapacityPlan {return CapacityPlan{MaxConcurrency:2,PromptBytes:512,OutputTokens:32,FirstOutputTargetMS:3000,LatencyTargetMS:5000}}
func finishedCapacity(t *testing.T,a *Analytics,f *Fleet) CapacityView {
	t.Helper()
	for deadline:=time.Now().Add(5*time.Second);time.Now().Before(deadline); {
		v:=a.CapacityView(f)
		if !v.Running && len(v.Runs)>0 {return v}
		time.Sleep(10*time.Millisecond)
	}
	t.Fatal("capacity benchmark timed out")
	return CapacityView{}
}
func TestCapacityBenchmarkConcurrentAndAuthorized(t *testing.T) {
	var calls,active,peak atomic.Int32
	var mu sync.Mutex
	prompts:=map[string]bool{}
	entered,release:=make(chan struct{}),make(chan struct{})
	defer func(){select {case <-release:default:close(release)}}()
	s:=testEngine(t,"qwen",func(w http.ResponseWriter,r *http.Request){
		n:=calls.Add(1)
		current:=active.Add(1);defer active.Add(-1)
		for old:=peak.Load();current>old && !peak.CompareAndSwap(old,current);old=peak.Load(){}
		var req struct {Model string `json:"model"`;MaxTokens int `json:"max_tokens"`;Stream bool `json:"stream"`;Messages []struct {Content string `json:"content"`} `json:"messages"`}
		if json.NewDecoder(r.Body).Decode(&req)!=nil || req.Model!="qwen" || req.MaxTokens!=32 || !req.Stream || len(req.Messages)!=1 || len(req.Messages[0].Content)!=512 {t.Error("invalid synthetic request")} else {
			mu.Lock();if prompts[req.Messages[0].Content] {t.Error("reused prompt")};prompts[req.Messages[0].Content]=true;mu.Unlock()
		}
		if n==1 {close(entered);select{case <-release:case <-r.Context().Done():return}}
		time.Sleep(50*time.Millisecond)
		w.Header().Set("Content-Type","text/event-stream")
		fmt.Fprint(w,"data: {\"choices\":[{\"delta\":{\"content\":\"items\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":32}}\n\ndata: [DONE]\n\n")
	},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"})
	f:=testFleet(t,s.URL)
	a:=optedCapacity(t,f)
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing,a)
	plan:=capacityTestPlan()
	body,_:=json.Marshal(plan)
	check:=func(method,path,token,payload string,want int){
		t.Helper()
		req:=httptest.NewRequest(method,path,strings.NewReader(payload));req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s got %d want %d: %s",path,w.Code,want,w.Body.String())}
	}
	check("GET","/capacity-benchmarks",routing,"",401)
	check("POST","/capacity-benchmarks/r0",routing,string(body),401)
	check("POST","/capacity-benchmarks/r0",management,`{"max_concurrency":2,"prompt":"customer"}`,400)
	over:=plan;over.MaxConcurrency=5
	if a.StartCapacityBenchmark(f,"r0",over)==nil {t.Fatal("operator limit bypassed")}
	check("POST","/capacity-benchmarks/r0",management,string(body),202)
	select{case <-entered:case <-time.After(3*time.Second):t.Fatal("benchmark did not enter")}
	if f.Views()[0].InFlight!=2 || f.admit("pool","qwen")!=nil {t.Fatal("benchmark reservation bypassed")}
	if a.StartBenchmark(f,"r0")==nil {t.Fatal("quick benchmark accepted concurrently")}
	close(release)
	v:=finishedCapacity(t,a,f)
	if v.Runs[0].State!="completed" || calls.Load()!=6 || peak.Load()!=2 || len(v.Runs[0].Stages)!=2 {t.Fatalf("unexpected run: %+v, calls %d peak %d",v.Runs[0],calls.Load(),peak.Load())}
	for _,stage:=range v.Runs[0].Stages {
		if !stage.Passed || stage.PromptTokensMin==nil || *stage.PromptTokensMin!=100 || stage.AggregateTokensPerSecond==nil {t.Fatalf("unexpected stage %+v",stage)}
	}
	if len(v.Recommendations)!=1 || v.Recommendations[0].HighestPassing!=2 || v.Recommendations[0].SuggestedMaxInFlight!=1 || v.Recommendations[0].SuggestedWeight!=nil {t.Fatalf("unexpected recommendations %+v",v.Recommendations)}
	if f.Views()[0].InFlight!=0 || f.Views()[0].Benchmarking || v.CooldownSeconds<1 {t.Fatal("reservation/cooldown incorrect")}
}
func TestCapacityBenchmarkDrain(t *testing.T) {
	entered,release:=make(chan struct{}),make(chan struct{})
	defer func(){select{case <-release:default:close(release)}}()
	var calls atomic.Int32
	s:=testEngine(t,"qwen",func(w http.ResponseWriter,r *http.Request){
		if calls.Add(1)==1 {close(entered)}
		select {case <-release:case <-r.Context().Done():return}
		w.Header().Set("Content-Type","text/event-stream")
		fmt.Fprint(w,"data: {\"choices\":[{\"delta\":{\"content\":\"items\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":32}}\n\ndata: [DONE]\n\n")
	},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"})
	f:=testFleet(t,s.URL);a:=optedCapacity(t,f)
	if err:=a.StartCapacityBenchmark(f,"r0",capacityTestPlan());err!=nil {t.Fatal(err)}
	select{case <-entered:case <-time.After(3*time.Second):t.Fatal("no request")}
	action(t,f,"r0","drain",200)
	action(t,f,"r0","stop",409)
	close(release)
	v:=finishedCapacity(t,a,f)
	if calls.Load()!=1 || v.Runs[0].State!="interrupted" || len(v.Recommendations)!=0 || f.Views()[0].InFlight!=0 || f.Views()[0].State!="drained" {t.Fatalf("unsafe drain %+v",v)}
}
func TestCapacityBoundsAndComparableWeights(t *testing.T) {
	p:=capacityTestPlan()
	if ValidateCapacityPlan(p)!=nil || ValidateCapacityPlan(CapacityPlan{})==nil {t.Fatal("incorrect plan validation")}
	bad:=p; bad.MaxConcurrency=8;bad.PromptBytes=262144
	if ValidateCapacityPlan(bad)==nil {t.Fatal("wave byte ceiling bypassed")}
	if validateCapacityLimits(ReplicaConfig{BenchmarkMaxConcurrency:2})==nil {t.Fatal("partial opt-in accepted")}
	in,out:=int64(100),int64(32);ms:=10.0
	sample:=BenchmarkSample{LatencyMS:ms,FirstOutputMS:&ms,InputTokens:&in,OutputTokens:&out}
	stage:=summarizeCapacity(CapacityStage{Concurrency:1,Waves:2,DurationMS:20,Samples:[]BenchmarkSample{sample,sample}},p)
	if !stage.Passed {t.Fatal(stage.Reason)}
	sample.InputTokens=nil
	if summarizeCapacity(CapacityStage{Concurrency:1,Waves:2,DurationMS:20,Samples:[]BenchmarkSample{sample,sample}},p).Passed {t.Fatal("missing usage passed")}
	now:=time.Now()
	stage2:=stage;fast:=*stage.AggregateTokensPerSecond*2;stage2.AggregateTokensPerSecond=&fast
	runs:=[]CapacityRun{
		{ID:"a",Replica:"slow",Pool:"pool",Model:"qwen",Plan:p,State:"completed",FinishedAt:&now,Stages:[]CapacityStage{stage}},
		{ID:"b",Replica:"fast",Pool:"pool",Model:"qwen",Plan:p,State:"completed",FinishedAt:&now,Stages:[]CapacityStage{stage2}},
	}
	targets:=[]CapacityTarget{{Replica:"slow",Pool:"pool",Model:"qwen"},{Replica:"fast",Pool:"pool",Model:"qwen"}}
	recs:=capacityRecommendations(runs,targets,now)
	if len(recs)!=2 || recs[0].Replica!="fast" || recs[0].SuggestedWeight==nil || *recs[0].SuggestedWeight!=2 || recs[1].SuggestedWeight==nil || *recs[1].SuggestedWeight!=1 {t.Fatalf("unexpected weights %+v",recs)}
	runs[1].Plan.PromptBytes=1024
	for _,rec:=range capacityRecommendations(runs,targets,now) {if rec.SuggestedWeight!=nil {t.Fatal("incomparable weight")}}
	runs[1].State="interrupted"
	if len(capacityRecommendations(runs,targets,now))!=1 {t.Fatal("interrupted run recommended")}
}
