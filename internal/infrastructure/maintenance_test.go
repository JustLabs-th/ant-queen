package infrastructure

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func maintenanceFixture(t *testing.T) *Fleet {
	t.Helper()
	metrics:=func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"}
	a:=testEngine(t,"model",func(http.ResponseWriter,*http.Request){},metrics)
	b:=testEngine(t,"model",func(http.ResponseWriter,*http.Request){},metrics)
	f:=testFleet(t,a.URL,b.URL)
	f.cluster=&ClusterConfig{RollingMaintenance:true,MinReadyReplicas:1}
	action(t,f,"r0","resume",200)
	action(t,f,"r1","resume",200)
	return f
}
func maintenancePlan(ids ...string) MaintenancePlan {
	return MaintenancePlan{Replicas:ids,WindowMinutes:5,DrainTimeoutSeconds:15,ReadyTimeoutSeconds:30}
}
func createMaintenance(t *testing.T,f *Fleet,ids ...string) MaintenanceRun {
	t.Helper()
	run,status,err:=f.CreateMaintenance(maintenancePlan(ids...))
	if status!=200 || err!=nil || !ValidIncidentID(run.ID) {t.Fatalf("create %d %v %+v",status,err,run)}
	return run
}
func maintenanceAction(t *testing.T,f *Fleet,id,replica,action string,want int) {
	t.Helper()
	status,err:=f.MaintenanceAction(id,replica,action,"owner")
	if status!=want || (want<400 && err!=nil) || (want>=400 && err==nil) {t.Fatalf("%s %s = %d %v want %d",replica,action,status,err,want)}
}
func waitMaintenance(t *testing.T,f *Fleet,state string,poll bool) MaintenanceRun {
	t.Helper()
	for deadline:=time.Now().Add(10*time.Second);time.Now().Before(deadline); {
		v:=f.MaintenanceView()
		if len(v.Runs)>0 && v.Runs[0].State==state {return v.Runs[0]}
		if poll {for _,r:=range f.replicas {f.poll(context.Background(),r)}}
		time.Sleep(100*time.Millisecond)
	}
	t.Fatalf("maintenance did not reach %s: %+v",state,f.MaintenanceView().Runs)
	return MaintenanceRun{}
}

func TestMaintenanceSupervisedRollingRestart(t *testing.T) {
	f:=maintenanceFixture(t)
	var mu sync.Mutex
	scripts:=[]string{}
	f.run=func(_ context.Context,n Node,script string)error{mu.Lock();scripts=append(scripts,n.ID+":"+script);mu.Unlock();return nil}
	r:=f.admit("pool","model")
	if r!=f.replicas[0] {t.Fatal("fixture failed admission")}
	run:=createMaintenance(t,f,"r0","r1")
	if f.MaintenanceView().Locked || run.State!="awaiting_step" {t.Fatal("creating window executed a step")}
	maintenanceAction(t,f,run.ID,"r1","drain",409)
	maintenanceAction(t,f,run.ID,"r0","restart",409)
	maintenanceAction(t,f,run.ID,"r0","drain",202)
	action(t,f,"r1","drain",409)
	if code,_:=f.NodeAction("r1","cordon");code!=409 {t.Fatal("competing node action accepted")}
	if _,err:=f.reserveBenchmark("r1");err==nil {t.Fatal("competing benchmark accepted")}
	if code,_:=f.SetRoutingPolicy("pool",RoutingPolicyUpdate{Policy:DefaultRoutingPolicy(),Revision:strings.Repeat("a",64)});code!=409 {t.Fatal("competing policy update accepted")}
	if got:=f.admit("pool","model");got!=f.replicas[1] {t.Fatal("draining target still selected")} else {f.release(got)}
	time.Sleep(300*time.Millisecond)
	if f.Views()[0].State!="draining" || f.MaintenanceView().Runs[0].State!="draining" {t.Fatal("in-flight admission not respected")}
	f.release(r)
	waitMaintenance(t,f,"awaiting_restart",true)
	mu.Lock();if len(scripts)!=0 {t.Error("script ran without restart confirmation")};mu.Unlock()
	maintenanceAction(t,f,run.ID,"r0","restart",202)
	waitMaintenance(t,f,"verifying",false)
	// One fresh observation cannot release the target, even across repeated UI polls.
	f.poll(context.Background(),f.replicas[0])
	time.Sleep(650*time.Millisecond)
	if f.MaintenanceView().Runs[0].State!="verifying" || f.Views()[0].State!="drained" {t.Fatal("single observation resumed target")}
	f.poll(context.Background(),f.replicas[0])
	waitMaintenance(t,f,"awaiting_step",false)
	if f.Views()[0].State!="active" || f.Views()[1].State!="active" {t.Fatal("verified target not resumed")}
	maintenanceAction(t,f,run.ID,"r0","restart",409)
	maintenanceAction(t,f,run.ID,"r1","drain",202)
	waitMaintenance(t,f,"awaiting_restart",true)
	maintenanceAction(t,f,run.ID,"r1","restart",202)
	finished:=waitMaintenance(t,f,"completed",true)
	if finished.Current!=2 || f.MaintenanceView().Locked || f.Views()[1].State!="active" {t.Fatal("rolling restart did not complete")}
	mu.Lock();defer mu.Unlock()
	want:=[]string{"r0:/opt/stop","r0:/opt/start","r1:/opt/stop","r1:/opt/start"}
	if strings.Join(scripts,",")!=strings.Join(want,",") {t.Fatalf("bad restart order %v",scripts)}
}

func TestMaintenanceSafetyRechecksAndExpiry(t *testing.T) {
	f:=maintenanceFixture(t)
	var calls atomic.Int32
	f.run=func(context.Context,Node,string)error{calls.Add(1);return nil}
	action(t,f,"r1","drain",200)
	if _,status,_:=f.CreateMaintenance(maintenancePlan("r0"));status!=409 {t.Fatal("single available replica accepted")}
	action(t,f,"r1","resume",200)
	run:=createMaintenance(t,f,"r0")
	maintenanceAction(t,f,run.ID,"r0","drain",202)
	waitMaintenance(t,f,"awaiting_restart",true)
	f.mu.Lock();f.replicas[1].view.Ready=false;f.mu.Unlock()
	maintenanceAction(t,f,run.ID,"r0","restart",409)
	f.poll(context.Background(),f.replicas[1])
	maintenanceAction(t,f,run.ID,"r0","restart",202)
	// Alternate disappears after confirmation but before the two idle checks finish.
	f.mu.Lock();f.replicas[1].view.Ready=false;f.mu.Unlock()
	waitMaintenance(t,f,"failed",false)
	if calls.Load()!=0 || f.Views()[0].State!="drained" || f.MaintenanceView().Locked {t.Fatal("unsafe stop ran or target resumed")}

	// Explicit manual recovery permits a new window; expiration never launches scripts.
	for _,r:=range f.replicas {f.poll(context.Background(),r)}
	action(t,f,"r0","resume",200)
	run=createMaintenance(t,f,"r0")
	maintenanceAction(t,f,run.ID,"r0","drain",202)
	waitMaintenance(t,f,"awaiting_restart",true)
	f.mu.Lock();f.currentMaintenance().ExpiresAt=time.Now().Add(-time.Second);f.mu.Unlock()
	maintenanceAction(t,f,run.ID,"r0","restart",409)
	waitMaintenance(t,f,"expired",false)
	if calls.Load()!=0 || f.Views()[0].State!="drained" || f.MaintenanceView().Locked {t.Fatal("expired window issued lifecycle or held lock")}
}

func TestMaintenanceCancellationAndFailure(t *testing.T) {
	f:=maintenanceFixture(t)
	entered,release:=make(chan struct{}),make(chan struct{})
	defer func(){select{case <-release:default:close(release)}}()
	var starts atomic.Int32
	f.run=func(ctx context.Context,_ Node,script string)error{
		if script=="/opt/stop" {close(entered);select{case <-release:return nil;case <-ctx.Done():return ctx.Err()}}
		starts.Add(1);return nil
	}
	run:=createMaintenance(t,f,"r0","r1")
	maintenanceAction(t,f,run.ID,"r0","drain",202)
	waitMaintenance(t,f,"awaiting_restart",true)
	maintenanceAction(t,f,run.ID,"r0","restart",202)
	select{case <-entered:case <-time.After(5*time.Second):t.Fatal("lifecycle not entered")}
	if status,err:=f.CancelMaintenance(run.ID);status!=202 || err!=nil {t.Fatalf("cancel %d %v",status,err)}
	if !f.MaintenanceView().Locked {t.Fatal("released lock during committed command")}
	action(t,f,"r1","drain",409)
	close(release)
	finished:=waitMaintenance(t,f,"cancelled",true)
	if starts.Load()!=1 || f.Views()[0].State!="drained" || finished.Steps[1].State!="pending" {t.Fatal("cancel interrupted recovery or advanced")}
	f.poll(context.Background(),f.replicas[0])
	action(t,f,"r0","resume",200)
	f.run=func(context.Context,Node,string)error{return errors.New("fixture script failure")}
	run=createMaintenance(t,f,"r0","r1")
	maintenanceAction(t,f,run.ID,"r0","drain",202)
	waitMaintenance(t,f,"awaiting_restart",true)
	maintenanceAction(t,f,run.ID,"r0","restart",202)
	failed:=waitMaintenance(t,f,"failed",true)
	if f.Views()[0].State!="drained" || failed.Steps[1].State!="pending" {t.Fatal("failed step auto-resumed or advanced")}
}

func TestMaintenanceModelMismatchAndAuthorization(t *testing.T) {
	f:=maintenanceFixture(t)
	f.run=func(context.Context,Node,string)error{return nil}
	m,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,m,routing)
	call:=func(method,path,token,body string,want int) {
		t.Helper()
		req:=httptest.NewRequest(method,path,strings.NewReader(body));req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s %s: %d want %d %s",method,path,w.Code,want,w.Body.String())}
		if strings.Contains(w.Body.String(),"engine-secret") || strings.Contains(w.Body.String(),"/opt/start") {t.Fatal("credential/script exposed")}
	}
	call("GET","/maintenance",routing,"",401)
	call("GET","/maintenance",m,"",200)
	body:=`{"replicas":["r0"],"window_minutes":5,"drain_timeout_seconds":15,"ready_timeout_seconds":30}`
	call("POST","/maintenance",routing,body,401)
	call("POST","/maintenance",m,strings.Replace(body,`"replicas":["r0"]`,`"replicas":["r0","r0"]`,1),400)
	call("POST","/maintenance",m,strings.Replace(body,`"window_minutes":5`,`"window_minutes":5,"script":"/bin/sh"`,1),400)
	call("POST","/maintenance",m,body,200)
	run:=f.MaintenanceView().Runs[0]
	path:="/maintenance/"+run.ID+"/steps/r0/"
	call("POST",path+"drain",routing,"",401)
	call("POST",path+"drain",m,"{}",400)
	call("POST",path+"drain",m,"",202)
	waitMaintenance(t,f,"awaiting_restart",true)
	call("POST",path+"restart",m,"",202)
	waitMaintenance(t,f,"verifying",false)
	for i:=0;i<2;i++ {
		f.mu.Lock()
		v:=&f.replicas[0].view
		v.Ready=true;v.ObservedAt=time.Now();v.Models=[]string{"wrong-model"};v.Metrics=f.replicas[1].view.Metrics
		f.mu.Unlock()
		time.Sleep(350*time.Millisecond)
	}
	if f.Views()[0].State!="drained" || f.MaintenanceView().Runs[0].State!="verifying" {t.Fatal("wrong model resumed")}
	call("POST","/maintenance/"+run.ID+"/cancel",m,"",200)
	waitMaintenance(t,f,"cancelled",false)
	if f.Views()[0].State!="drained" {t.Fatal("cancelled verification resumed")}
}

// An alternate the scheduler would not use (unknown KV gauge under a KV limit) cannot justify draining the target.
func TestMaintenanceAlternatesMustBeSchedulable(t *testing.T) {
	f:=maintenanceFixture(t)
	capability:=WorkloadCapability{Model:"model",MaxRequestBytes:512,MaxOutputTokens:64,ContextTokens:4096}
	f.initScheduling(Config{SchedulingPolicies:map[string]SchedulingPolicy{"pool":{
		Tuning:SchedulingTuning{QueueLimit:4,WaitMS:100,InteractiveBytes:512,InteractiveOutput:32},
		Replicas:map[string]WorkloadCapability{"r0":capability,"r1":capability},MaxKVRatio:.9}}})
	if _,status,err:=f.CreateMaintenance(maintenancePlan("r0"));status!=409 || err==nil {t.Fatalf("unschedulable alternate accepted: %d %v",status,err)}
}
