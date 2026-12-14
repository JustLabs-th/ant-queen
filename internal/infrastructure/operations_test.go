package infrastructure

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOperationsIncidentLifecycleAndAuthorization(t *testing.T) {
	a,err:=NewAnalytics(Config{Nodes:[]Node{{ID:"gpu"}},Analytics:&AnalyticsConfig{}})
	if err!=nil {t.Fatal(err)}
	now:=time.Now().UTC().Add(-30*time.Second)
	record:=func(status string) {
		now=now.Add(time.Second)
		a.record(now,[]Sample{{ID:"gpu",Status:status,ObservedAt:now}},nil)
	}
	record("offline")
	if a.OperationsView(nil).Active!=0 {t.Fatal("incident fired before second sample")}
	record("offline")
	v:=a.OperationsView(nil)
	if v.Active!=1 || v.Critical!=1 || v.Unacknowledged!=1 || v.SamplingStale || len(v.Incidents)!=1 {t.Fatalf("incorrect incident summary %+v",v)}
	i:=v.Incidents[0]
	if !ValidIncidentID(i.IncidentID) || i.Rule!="node_unavailable" || len(i.Runbook)==0 || i.Latest==nil || i.Observation!="breaching" {t.Fatalf("invalid incident %+v",i)}
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),nil,management,routing,a)
	path:="/incidents/"+i.IncidentID+"/acknowledge"
	check:=func(method,path,token,body string,want int) {
		t.Helper()
		req:=httptest.NewRequest(method,path,strings.NewReader(body));req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s %s status=%d want %d: %s",method,path,w.Code,want,w.Body.String())}
	}
	check("GET","/operations",routing,"",401)
	check("GET","/operations",management,"",200)
	check("POST",path,routing,"",401)
	check("POST",path,management,"{}",400)
	check("POST","/incidents/invalid/acknowledge",management,"",400)
	check("POST",path,management,"",200)
	ack:=a.OperationsView(nil).Incidents[0].AcknowledgedAt
	check("POST",path,management,"",200)
	v=a.OperationsView(nil)
	if v.Active!=1 || v.Unacknowledged!=0 || ack==nil || v.Incidents[0].AcknowledgedAt==nil || !ack.Equal(*v.Incidents[0].AcknowledgedAt) {t.Fatal("acknowledgement cleared or changed incident")}
	record("pending")
	v=a.OperationsView(nil)
	if v.Active!=1 || v.Incidents[0].Observation!="unknown" || v.Incidents[0].IncidentID!=i.IncidentID {t.Fatal("unknown observation cleared incident")}
	record("online")
	v=a.OperationsView(nil)
	if v.Active!=0 || len(v.Incidents)!=1 || v.Incidents[0].State!="resolved" || v.Incidents[0].AcknowledgedAt==nil || v.Incidents[0].Latest!=nil {t.Fatalf("incorrect resolution %+v",v)}
	check("POST",path,management,"",409)
	record("offline")
	record("offline")
	v=a.OperationsView(nil)
	if v.Active!=1 || v.Unacknowledged!=1 || v.Incidents[0].IncidentID==i.IncidentID {t.Fatal("recurrence inherited acknowledgement")}
	check("POST",path,management,"",409)
	a.mu.Lock();a.lastSampleAt=time.Now().Add(-3*historyInterval);a.mu.Unlock()
	v=a.OperationsView(nil)
	if !v.SamplingStale || v.Incidents[0].Observation!="unknown" || v.Incidents[0].Latest!=nil {t.Fatal("stale analytics represented as current")}
}

func TestOperationsNewSignalsAndRevisionIsolation(t *testing.T) {
	a,err:=NewAnalytics(Config{
		Nodes:[]Node{{ID:"spark"},{ID:"rtx"},{ID:"degraded"},{ID:"replica-node"},{ID:"monitor"}},
		Replicas:[]ReplicaConfig{{ID:"engine",Node:"replica-node"}},
		Analytics:&AnalyticsConfig{},
	})
	if err!=nil {t.Fatal(err)}
	now:=time.Now().UTC().Add(-20*time.Second)
	nodes:=[]Sample{
		{ID:"spark",Kind:"gb10",Status:"online",MemoryTotal:ptr(100),MemoryUsed:ptr(96)},
		{ID:"rtx",Kind:"nvidia",Status:"online",MemoryTotal:ptr(100),MemoryUsed:ptr(10),GPUs:[]GPU{{MemoryTotal:ptr(100),MemoryUsed:ptr(99)}}},
		{ID:"degraded",Kind:"nvidia",Status:"degraded"},
		{ID:"replica-node",Kind:"nvidia",Status:"online",Engine:&Engine{Status:"unavailable"}},
		{ID:"monitor",Kind:"nvidia",Status:"online",Engine:&Engine{Status:"unavailable"}},
		{ID:"managed",Kind:"gb10",Status:"offline",registryRevision:strings.Repeat("a",32)},
	}
	record:=func(){
		now=now.Add(time.Second)
		for n:=range nodes {nodes[n].ObservedAt=now}
		a.record(now,nodes,[]ReplicaView{{ID:"engine",State:"drained"}})
	}
	record();record()
	v:=a.OperationsView(nil)
	if v.Active!=5 {t.Fatalf("expected memory x2, degraded, monitoring engine and managed offline, got %+v",v.Incidents)}
	found:=map[string]Incident{}
	for _,i:=range v.Incidents {found[i.Series.ID]=i}
	if found["spark"].Rule!="memory_pressure" || found["spark"].Latest==nil || found["spark"].Latest.MemoryPressureKind!="unified_host" ||
		found["rtx"].Latest==nil || found["rtx"].Latest.MemoryPressureKind!="peak_gpu" ||
		found["monitor"].Rule!="node_engine_unavailable" || found["degraded"].Rule!="telemetry_degraded" {t.Fatalf("incorrect rules/evidence %+v",found)}
	if _,ok:=found["replica-node"];ok {t.Fatal("planned replica stop reported as monitored node failure")}
	old:=found["managed"].IncidentID
	if code,err:=a.AcknowledgeIncident(old);code!=200 || err!=nil {t.Fatal(err)}
	nodes[len(nodes)-1].registryRevision=strings.Repeat("b",32)
	record()
	if code,_:=a.AcknowledgeIncident(old);code!=404 {t.Fatalf("old registry incident accepted: %d",code)}
	record()
	v=a.OperationsView(nil)
	for _,i:=range v.Incidents {
		if i.Series.ID=="managed" && (i.IncidentID==old || i.AcknowledgedAt!=nil) {t.Fatal("new node inherited incident")}
	}
	if v.Active!=5 {t.Fatal("new node incident missing")}
}

type operationsTransport func(*http.Request)(*http.Response,error)
func (f operationsTransport) RoundTrip(r *http.Request)(*http.Response,error) {return f(r)}

func TestOperationsPoolOutcomeHeaders(t *testing.T) {
	var calls atomic.Int32
	statuses:=[]int{200,429,400,500,302,503}
	s:=testEngine(t,"qwen",func(w http.ResponseWriter,r *http.Request){
		status:=statuses[int(calls.Add(1))-1]
		w.WriteHeader(status)
		// A 2xx header does not establish successful generation.
		_,_=io.WriteString(w,"incomplete result")
	},nil)
	f:=testFleet(t,s.URL)
	action(t,f,"r0","resume",200)
	route:=func(ctx context.Context) int {
		r:=httptest.NewRequest("POST","/pools/pool/v1/chat/completions",strings.NewReader(`{"model":"qwen","stream":true}`)).WithContext(ctx)
		w:=httptest.NewRecorder();f.Route(w,r,"pool");return w.Code
	}
	for _,status:=range statuses {if got:=route(context.Background());got!=status {t.Fatalf("status %d want %d",got,status)}}
	if got:=route(context.Background());got!=503 {t.Fatalf("unready replica admitted: %d",got)}
	f.poll(context.Background(),f.replicas[0])
	f.transport=operationsTransport(func(*http.Request)(*http.Response,error){return nil,errors.New("private transport failure")})
	if code:=route(context.Background());code!=500 {t.Fatal(code)}
	f.poll(context.Background(),f.replicas[0])
	ctx,cancel:=context.WithCancel(context.Background());cancel()
	if code:=route(ctx);code!=500 {t.Fatal(code)}
	v:=f.poolOperations(time.Now())[0]
	if v.Admitted!=8 || v.Rejected!=1 || v.SuccessfulHeaders!=1 || v.RateLimited!=1 || v.ClientErrors!=1 || v.ServerErrors!=2 ||
		v.OtherHeaders!=1 || v.TransportErrors!=1 || v.CallerEnded!=1 || v.LatencySamples!=1 || v.P50HeaderMS==nil || v.P95HeaderMS!=nil || v.InFlight!=0 {
		t.Fatalf("incorrect pool outcomes %+v",v)
	}
	now:=time.Now().UTC()
	for j:=1;j<=headerSampleLimit+20;j++ {f.recordRouteOutcome("pool",200,false,time.Duration(j)*time.Millisecond,now)}
	v=f.poolOperations(now)[0]
	if v.LatencySamples!=headerSampleLimit || v.P95HeaderMS==nil || *v.P95HeaderMS!=264 {t.Fatalf("bounded sample p95 incorrect %+v",v)}
	v=f.poolOperations(now.Add(headerSampleWindow+time.Second))[0]
	if v.LatencySamples!=0 || v.P50HeaderMS!=nil || v.P95HeaderMS!=nil || v.SuccessfulHeaders!=uint64(headerSampleLimit+21) {t.Fatal("expired latency observations not removed")}
	// No dynamic pool label creation.
	f.recordRouteOutcome("arbitrary",200,false,time.Millisecond,now)
	if len(f.poolOperations(now))!=1 {t.Fatal("arbitrary pool created telemetry")}
}
