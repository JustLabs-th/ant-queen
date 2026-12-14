package infrastructure

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

func readinessStatus(t *testing.T,r ReadinessReport,group,subject,want string) {
	t.Helper()
	for _,c:=range r.Checks {
		if c.Group==group && c.Subject==subject && c.Status==want {return}
	}
	t.Fatalf("missing %s/%s=%s: %+v",group,subject,want,r.Checks)
}

func TestReadinessEvidenceAndNoMutations(t *testing.T) {
	c,f:=configurationFixture(t)
	c.Analytics=&AnalyticsConfig{Benchmark:true,CapacityBenchmark:true}
	a,err:=NewAnalytics(c)
	if err!=nil {t.Fatal(err)}
	now:=time.Now()
	a.lastSampleAt=now
	r:=f.replicas[0]
	r.spec.BenchmarkModel="model"
	r.spec.BenchmarkMaxConcurrency=8
	r.view.State,r.view.Ready,r.view.ObservedAt,r.view.Models="active",true,now,[]string{"model"}
	r.view.Capabilities=engines.Capabilities{Health:true,Discovery:true,Idle:true}
	zero,tps,tokens:=0.0,50.0,int64(100)
	r.view.Metrics=engines.Metrics{Running:&zero,Waiting:&zero}
	a.capacityRuns=[]CapacityRun{{ID:"test-run",Replica:r.view.ID,Pool:r.view.Pool,Model:"model",State:"completed",FinishedAt:&now,epoch:r.epoch,definition:r.definition,
		Stages:[]CapacityStage{{Concurrency:4,Passed:true,AggregateTokensPerSecond:&tps,PromptTokensMin:&tokens,PromptTokensMax:&tokens},{Concurrency:8,Passed:true,AggregateTokensPerSecond:&tps,PromptTokensMin:&tokens,PromptTokensMax:&tokens}}}}
	collector:=New(c)
	collector.samples[0].ObservedAt,collector.samples[0].Status=now,"online"
	before:=f.ConfigurationView().Revision
	body,_:=os.ReadFile(c.ConfigurationManagementPath)
	report:=a.ProductionReadiness(collector,f).Report
	readinessStatus(t,report,"health","gpu","pass")
	readinessStatus(t,report,"configuration","Effective configuration","pass")
	readinessStatus(t,report,"configuration","Version journal","pass")
	readinessStatus(t,report,"capacity","gpu","warning")
	readinessStatus(t,report,"failover","coding / model","warning")
	if report.Overall!="needs_review" || len(report.Models)!=1 || report.Models[0].SurvivingReplicas!=0 {t.Fatalf("incorrect readiness: %+v",report)}
	if f.ConfigurationView().Revision!=before || r.view.State!="active" || r.view.InFlight!=0 || len(a.capacityRuns)!=1 {t.Fatal("readiness changed runtime state")}
	after,_:=os.ReadFile(c.ConfigurationManagementPath)
	if string(body)!=string(after) {t.Fatal("readiness changed journal")}
	r.epoch++
	report=a.ProductionReadiness(collector,f).Report
	readinessStatus(t,report,"capacity","gpu","unknown")
	r.view.ObservedAt=time.Now().Add(time.Minute)
	report=a.ProductionReadiness(collector,f).Report
	readinessStatus(t,report,"health","gpu","unknown")
	if len(report.Models)!=0 {t.Fatal("future model evidence used")}
	if err:=os.WriteFile(c.ConfigurationManagementPath,[]byte("{}"),0600);err!=nil {t.Fatal(err)}
	report=a.ProductionReadiness(collector,f).Report
	readinessStatus(t,report,"configuration","Version journal","blocker")
}

func TestReadinessExactModelAndNodeLoss(t *testing.T) {
	c:=Config{Nodes:[]Node{{ID:"node-a",EngineURL:"http://192.0.2.1:8000"},{ID:"node-b",EngineURL:"http://192.0.2.2:8000"}},
		Replicas:[]ReplicaConfig{{ID:"a",Node:"node-a",Pool:"coding",MaxInFlight:2},{ID:"b",Node:"node-b",Pool:"coding",MaxInFlight:2}}}
	f,err:=NewFleet(context.Background(),c)
	if err!=nil {t.Fatal(err)}
	a,_:=NewAnalytics(c)
	for _,r:=range f.replicas {
		r.view.ObservedAt,r.view.State,r.view.Ready,r.view.Models=time.Now(),"active",true,[]string{"m"}
		r.view.Capabilities=engines.Capabilities{Health:true,Discovery:true}
	}
	get:=func() ReadinessReport {return a.ProductionReadiness(New(c),f).Report}
	report:=get()
	readinessStatus(t,report,"failover","coding / m","pass")
	if len(report.Models)!=1 || report.Models[0].EligibleNodes!=2 || report.Models[0].SurvivingReplicas!=1 {t.Fatalf("bad model evidence: %+v",report.Models)}
	f.replicas[1].view.Node="node-a"
	readinessStatus(t,get(),"failover","coding / m","warning")
	f.replicas[1].view.Node="node-b"
	f.replicas[1].view.Models=[]string{"m-other"}
	readinessStatus(t,get(),"failover","coding / m","warning")
	f.replicas[0].view.Cordoned=true
	f.cordoned["node-a"]=true
	readinessStatus(t,get(),"failover","coding / m","blocker")
	f.cordoned["node-a"]=false
	f.replicas[0].view.InFlight=2
	readinessStatus(t,get(),"failover","coding / m","blocker")
	f.policies["coding"]=RoutingPolicy{Strategy:WeightedRouting,MaxInFlight:2}
	readinessStatus(t,get(),"failover","coding / m-other","blocker")
}

func TestReadinessHTTPManagementOnlyAndEmptyUnknown(t *testing.T) {
	a,_:=NewAnalytics(Config{})
	f,err:=NewFleet(context.Background(),Config{})
	if err!=nil {t.Fatal(err)}
	report:=a.ProductionReadiness(New(Config{}),f).Report
	if report.Overall!="needs_review" || report.Counts["unknown"]==0 {t.Fatalf("empty fleet reported as ready: %+v",report)}
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing,a)
	for _,test:=range []struct{token string;status int}{{management,200},{routing,401},{"",401}} {
		req:=httptest.NewRequest("GET","/readiness",nil)
		req.Header.Set("Authorization","Bearer "+test.token)
		rec:=httptest.NewRecorder()
		h.ServeHTTP(rec,req)
		if rec.Code!=test.status {t.Fatalf("readiness status %d wanted %d",rec.Code,test.status)}
		if rec.Code==200 && (rec.Header().Get("Cache-Control")!="no-store" || !strings.Contains(rec.Body.String(),"\"overall\":\"needs_review\"")) {t.Fatal("unexpected report")}
	}
}
