package infrastructure

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

func metric(n float64) *float64 {return &n}
func routingFleet(t *testing.T) *Fleet {
	t.Helper()
	a:=testEngine(t,"model",func(w http.ResponseWriter,_ *http.Request){_,_=io.WriteString(w,"ok")},func()string{return "vllm:num_requests_running 4\nvllm:num_requests_waiting 3\nvllm:kv_cache_usage_perc 0.9\n"})
	b:=testEngine(t,"model",func(w http.ResponseWriter,_ *http.Request){_,_=io.WriteString(w,"ok")},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\nvllm:kv_cache_usage_perc 0.2\n"})
	f:=testFleet(t,a.URL,b.URL)
	action(t,f,"r0","resume",200);action(t,f,"r1","resume",200)
	return f
}
func candidateByID(t *testing.T,d RoutingDecision,id string) RoutingCandidate {
	t.Helper();for _,c:=range d.Candidates {if c.ID==id {return c}};t.Fatal("candidate missing");return RoutingCandidate{}
}
func TestAdaptiveRoutingUsesComparableObservations(t *testing.T) {
	f:=routingFleet(t)
	// Backward compatibility: no policy still uses weighted least in-flight.
	d,ok:=f.PreviewRouting("pool","model",false)
	if !ok || d.Selected!="r0" || len(d.Signals)!=1 {t.Fatalf("default changed: %+v",d)}
	now:=time.Now()
	f.updateRoutingTelemetry(Snapshot{Nodes:[]Sample{
		{ID:"r0",Kind:"gb10",Status:"online",ObservedAt:now,MemoryTotal:metric(128),MemoryUsed:metric(110)},
		{ID:"r1",Kind:"nvidia",Status:"online",ObservedAt:now,GPUs:[]GPU{{MemoryTotal:metric(32),MemoryUsed:metric(12)}}},
	}},now)
	f.mu.Lock();f.policies["pool"]=RoutingPolicy{Strategy:AdaptiveRouting};f.mu.Unlock()
	for i:=0;i<2;i++ {
		f.recordHeaderLatency(f.replicas[0],0,"model",true,2*time.Second,now)
		f.recordHeaderLatency(f.replicas[1],0,"model",true,100*time.Millisecond,now)
	}
	before:=f.RoutingOverview().Pools[0]
	d,_=f.PreviewRouting("pool","model",true)
	if d.Selected!="r1" || len(d.Signals)!=6 {t.Fatalf("adaptive preview %+v",d)}
	a,b:=candidateByID(t,d,"r0"),candidateByID(t,d,"r1")
	if a.Score==nil || b.Score==nil || *a.Score<=*b.Score || a.MemoryKind!="unified_host" || b.MemoryKind!="peak_gpu" {t.Fatal("incorrect pressure score")}
	after:=f.RoutingOverview().Pools[0]
	if after.Admitted!=before.Admitted || after.InFlight!=before.InFlight {t.Fatal("preview consumed admission")}
	r:=f.admitMode("pool","model",true)
	if r!=f.replicas[1] {t.Fatal("actual selection differs from preview")}
	f.release(r)
	nonstream,_:=f.PreviewRouting("pool","model",false)
	if strings.Contains(strings.Join(nonstream.Signals,","),"header_latency") {t.Fatal("latency leaked across stream modes")}
	// Missing gauges are excluded across all candidates, never rewarded as zero.
	f.mu.Lock()
	f.replicas[0].view.Metrics=engines.Metrics{}
	f.replicas[0].latencies=nil
	f.nodePressure["r0"]=nodeRoutingPressure{Ratio:0,Kind:"unified_host",At:now.Add(-time.Minute)}
	f.mu.Unlock()
	d,_=f.PreviewRouting("pool","model",true)
	if len(d.Signals)!=1 || candidateByID(t,d,"r0").MemoryPressure!=nil {t.Fatalf("missing/stale data scored: %+v",d)}
	a,b=candidateByID(t,d,"r0"),candidateByID(t,d,"r1")
	if a.Score==nil || b.Score==nil || *a.Score!=*b.Score {t.Fatal("missing metrics got unfair advantage")}
}

func TestRoutingCapacityAndPressureGates(t *testing.T) {
	f:=routingFleet(t)
	f.mu.Lock();f.policies["pool"]=RoutingPolicy{Strategy:AdaptiveRouting,MaxInFlight:3,MaxWaiting:2,MaxKVRatio:.8};f.mu.Unlock()
	d,_:=f.PreviewRouting("pool","model",false)
	if d.Selected!="r1" || candidateByID(t,d,"r0").Reason!="queue_limit" {t.Fatalf("queue gate ignored: %+v",d)}
	// Hold admissions concurrently. The pool cap is atomic across all replicas.
	var wg sync.WaitGroup
	admitted:=make(chan *replica,20)
	for i:=0;i<20;i++ {wg.Add(1);go func(){defer wg.Done();if r:=f.admit("pool","model");r!=nil {admitted<-r}}()}
	wg.Wait();close(admitted)
	if len(admitted)!=3 {t.Fatalf("pool exceeded or underfilled cap: %d",len(admitted))}
	if d,_:=f.PreviewRouting("pool","model",false);!d.CapacityBlocked || d.Selected!="" {t.Fatal("capacity preview incorrect")}
	action(t,f,"r1","drain",200)
	if f.admit("pool","model")!=nil {t.Fatal("draining or overloaded replica admitted")}
	for r:=range admitted {f.release(r)}
	if f.Views()[1].State!="drained" {t.Fatal("drain did not wait for admissions")}
	action(t,f,"r1","resume",200)
	f.mu.Lock();f.replicas[1].view.Metrics.Waiting=nil;f.mu.Unlock()
	d,_=f.PreviewRouting("pool","model",false)
	if d.Selected!="" || candidateByID(t,d,"r1").Reason!="queue_unknown" {t.Fatal("unknown pressure gate treated as zero")}
	f.mu.Lock();f.policies["pool"]=RoutingPolicy{Strategy:AdaptiveRouting,MaxKVRatio:.8};f.replicas[1].view.Metrics.KVCache=nil;f.mu.Unlock()
	d,_=f.PreviewRouting("pool","model",false)
	if d.Selected!="" || candidateByID(t,d,"r0").Reason!="kv_limit" || candidateByID(t,d,"r1").Reason!="kv_unknown" {t.Fatal("KV threshold bypassed")}
	if got:=f.RoutingOverview().Pools[0];got.Admitted!=3 || got.CapacityRejected!=18 || got.InFlight!=0 {t.Fatalf("wrong routing counters: %+v",got)}
}

func TestRoutingLatencyActualHeadersAndBoundedHistory(t *testing.T) {
	f:=routingFleet(t)
	for i:=0;i<2;i++ {
		w:=httptest.NewRecorder()
		f.Route(w,httptest.NewRequest("POST","/",strings.NewReader(`{"model":"model","stream":true}`)),"pool")
		if w.Code!=200 {t.Fatal(w.Code)}
	}
	// One successful request per replica due to round robin.
	d,_:=f.PreviewRouting("pool","model",true)
	for _,c:=range d.Candidates {if c.HeaderLatencyMS==nil || c.LatencySamples!=1 {t.Fatal("header observation missing")}}
	d,_=f.PreviewRouting("pool","model",false)
	for _,c:=range d.Candidates {if c.HeaderLatencyMS!=nil {t.Fatal("cross-stream latency")}}
	now:=time.Now()
	for i:=0;i<maxLatencyKeys+10;i++ {f.recordHeaderLatency(f.replicas[0],0,fmt.Sprintf("other-%d",i),false,time.Millisecond,now.Add(time.Duration(i)*time.Millisecond))}
	if len(f.replicas[0].latencies)>maxLatencyKeys {t.Fatal("unbounded history")}
	f.mu.Lock();f.replicas[0].latencies[latencyKey{"model",true}]=latencySample{MS:100,Count:4,At:now.Add(-latencyFreshness-time.Second)};f.mu.Unlock()
	d,_=f.PreviewRouting("pool","model",true)
	if candidateByID(t,d,"r0").HeaderLatencyMS!=nil {t.Fatal("stale latency exposed")}
}

func TestRoutingPolicyPersistenceAndAuthorization(t *testing.T) {
	t.Setenv("TEST_ENGINE_KEY","engine-secret")
	engine:=testEngine(t,"model",func(http.ResponseWriter,*http.Request){},nil)
	dir:=t.TempDir();if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
	path:=filepath.Join(dir,"routing.json")
	c:=Config{Nodes:[]Node{{ID:"gpu",EngineURL:engine.URL}},Replicas:[]ReplicaConfig{{ID:"gpu",Node:"gpu",Pool:"pool",APIKeyEnv:"TEST_ENGINE_KEY"}},RoutingPolicyPath:path}
	f,err:=NewFleet(context.Background(),c);if err!=nil {t.Fatal(err)}
	old:=f.RoutingOverview().Pools[0]
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing)
	call:=func(method,path,token,body string,want int) string {
		t.Helper();req:=httptest.NewRequest(method,path,strings.NewReader(body));req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s %s %d want %d: %s",method,path,w.Code,want,w.Body.String())}
		return w.Body.String()
	}
	body:=fmt.Sprintf(`{"revision":%q,"policy":{"strategy":"adaptive","max_in_flight":2,"max_waiting_requests":0,"max_kv_cache_ratio":0}}`,old.Revision)
	call("GET","/routing",routing,"",401)
	call("GET","/routing/pool/preview?model=model&stream=true",routing,"",401)
	call("PUT","/routing/pool",routing,body,401)
	call("PUT","/routing/pool",management,strings.Replace(body,`"strategy":"adaptive"`,`"strategy":"unknown"`,1),400)
	call("PUT","/routing/pool",management,strings.Replace(body,`"max_in_flight":2`,`"max_in_flight":2,"shell":"evil"`,1),400)
	call("PUT","/routing/pool",management,body,200)
	call("PUT","/routing/pool",management,body,409)
	call("GET","/routing/pool/preview?model=model&stream=true",management,"",200)
	restored,err:=NewFleet(context.Background(),c);if err!=nil {t.Fatal(err)}
	if restored.RoutingOverview().Pools[0].Policy.MaxInFlight!=2 {t.Fatal("policy not persisted")}
	info,err:=os.Stat(path);if err!=nil||info.Mode().Perm()!=0600 {t.Fatal("policy file not private")}
	// Simulate persistence failure without modifying the live policy.
	f.mu.Lock();f.routingPath=filepath.Join(dir,"missing","routing.json");f.mu.Unlock()
	v:=f.RoutingOverview().Pools[0]
	if status,_:=f.SetRoutingPolicy("pool",RoutingPolicyUpdate{Policy:DefaultRoutingPolicy(),Revision:v.Revision});status!=409 {t.Fatal("expected storage conflict")}
	if f.RoutingOverview().Pools[0].Policy!=v.Policy {t.Fatal("failed write mutated policy")}
}
