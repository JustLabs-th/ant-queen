package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func activationFleet(t *testing.T,origin string,enabled bool)*Fleet {
	t.Helper()
	t.Setenv("TEST_ENGINE_KEY","engine-secret")
	dir:=t.TempDir();if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
	ctx,cancel:=context.WithCancel(context.Background());t.Cleanup(cancel)
	c:=Config{Nodes:[]Node{{ID:"gpu",Kind:"nvidia",EngineURL:origin}},DeploymentRegistryPath:filepath.Join(dir,"deploy.json"),
		DeploymentProfiles:[]ReplicaConfig{{ID:"coder",Node:"gpu",Pool:"coding",APIKeyEnv:"TEST_ENGINE_KEY",BenchmarkModel:"qwen/coder",Start:"/opt/start",Stop:"/opt/stop",MaxInFlight:2}},
		Analytics:&AnalyticsConfig{Benchmark:enabled}}
	f,err:=NewFleet(ctx,c);if err!=nil {t.Fatal(err)}
	if status,err:=f.SetDeployment("coder",true);status!=200 || err!=nil {t.Fatalf("register %d %v",status,err)}
	return f
}
func waitActivation(t *testing.T,f *Fleet,state string) ActivationTarget {
	t.Helper()
	deadline:=time.Now().Add(8*time.Second)
	for time.Now().Before(deadline) {
		v:=f.ActivationView().Targets[0]
		if v.Run!=nil && v.Run.State==state {return v}
		time.Sleep(10*time.Millisecond)
	}
	t.Fatalf("activation did not reach %s: %+v",state,f.ActivationView())
	return ActivationTarget{}
}
func activationCall(t *testing.T,f *Fleet,origin,action,run string,want int) ActivationTarget {
	t.Helper()
	v,status,err:=f.ActivationAction("coder",action,ActivationRequest{Draft:ActivationDraft{RunID:run,Acknowledge:true},ExpectedOrigin:origin})
	if status!=want || (want==200 && err!=nil) || (want!=200 && err==nil) {t.Fatalf("%s: %d want %d: %v",action,status,want,err)}
	return v
}

func TestActivationVerifiedRoutingAndSafeDrain(t *testing.T) {
	entered,finish:=make(chan struct{}),make(chan struct{})
	defer func(){select{case <-finish:default:close(finish)}}()
	var requests atomic.Int32
	engine:=testEngine(t,"qwen/coder",func(w http.ResponseWriter,r *http.Request){
		var d struct {Model string `json:"model"`;MaxTokens int `json:"max_tokens"`;Stream bool `json:"stream"`;Messages []map[string]string `json:"messages"`}
		if json.NewDecoder(r.Body).Decode(&d)!=nil || d.Model!="qwen/coder" || d.MaxTokens!=16 || !d.Stream ||
			len(d.Messages)!=1 || d.Messages[0]["content"]!="Reply with a short greeting." || r.Header.Get("Cookie")!="" {t.Error("unbounded or incorrect smoke request")}
		n:=requests.Add(1)
		if n==1 {close(entered);select{case <-finish:case <-r.Context().Done():return}}
		w.Header().Set("Content-Type","text/event-stream")
		_,_=fmt.Fprint(w,"data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: [DONE]\n\n")
	},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"})
	f:=activationFleet(t,engine.URL,true)
	var starts,stops atomic.Int32
	f.run=func(_ context.Context,_ Node,script string)error{
		switch script{case "/opt/start":starts.Add(1);case "/opt/stop":stops.Add(1);default:t.Error("unexpected script")};return nil
	}
	profile:=f.ActivationView().Targets[0]
	if !profile.CanStart || profile.CanActivate {t.Fatal("incorrect initial preflight")}
	v:=activationCall(t,f,engine.URL,"start","",200)
	id:=v.Run.ID
	if !ValidIncidentID(id) {t.Fatal("bad run id")}
	waitActivation(t,f,"awaiting_verification")
	if starts.Load()!=1 || f.admit("coding","qwen/coder")!=nil {t.Fatal("start enabled routing")}
	action(t,f,"coder","resume",409)
	if status,_:=f.SetDeployment("coder",false);status!=409 {t.Fatal("unregistered wizard-owned profile")}
	activationCall(t,f,engine.URL,"activate",id,409)
	activationCall(t,f,engine.URL,"verify",id,200)
	select{case <-entered:case <-time.After(5*time.Second):t.Fatal("smoke test never entered")}
	v=f.ActivationView().Targets[0]
	if v.InFlight!=1 || v.CanActivate || f.admit("coding","qwen/coder")!=nil {t.Fatal("smoke not isolated")}
	activationCall(t,f,engine.URL,"cancel",id,409)
	activationCall(t,f,engine.URL,"verify",id,409)
	close(finish)
	v=waitActivation(t,f,"verified")
	if !v.CanActivate || !v.Run.SmokePassed || v.InFlight!=0 || requests.Load()!=1 {t.Fatalf("verification failed %+v",v)}
	f.mu.Lock()
	old:=time.Now().Add(-2*time.Minute)
	f.replicas[0].activation.VerifiedAt=&old
	f.mu.Unlock()
	activationCall(t,f,engine.URL,"activate",id,409)
	activationCall(t,f,engine.URL,"verify",id,200)
	waitActivation(t,f,"verified")
	f.mu.Lock();f.replicas[0].view.Models=[]string{"qwen/coder","other"};f.mu.Unlock()
	activationCall(t,f,engine.URL,"activate",id,409)
	f.mu.Lock();f.replicas[0].view.Models=[]string{"qwen/coder"};f.mu.Unlock()
	f.mu.Lock();policy:=f.policies["coding"];blockedPolicy:=policy;blockedPolicy.MaxKVRatio=.9;f.policies["coding"]=blockedPolicy;f.mu.Unlock()
	activationCall(t,f,engine.URL,"activate",id,409)
	f.mu.Lock();f.policies["coding"]=policy;f.mu.Unlock()
	f.mu.Lock();f.cordoned["gpu"]=true;f.mu.Unlock()
	activationCall(t,f,engine.URL,"activate",id,409)
	f.mu.Lock();f.cordoned["gpu"]=false;f.mu.Unlock()
	activationCall(t,f,engine.URL,"activate",strings.Repeat("Z",26),409)
	activationCall(t,f,engine.URL,"activate",id,200)
	admitted:=f.admit("coding","qwen/coder")
	if admitted==nil {t.Fatal("verified model not admitted")}
	// It is the only replica of its pool, so a rollback is downtime and needs a yes of its own.
	if v=activationCall(t,f,engine.URL,"rollback",id,409);!v.LastInPool || f.Views()[0].State!="active" {t.Fatalf("%+v",v)}
	v,_,err:=f.ActivationAction("coder","rollback",ActivationRequest{Draft:ActivationDraft{RunID:id,Acknowledge:true,AcceptDowntime:true},ExpectedOrigin:engine.URL})
	if err!=nil {t.Fatal(err)}
	if v.ReplicaState!="draining" || v.InFlight!=1 || f.admit("coding","qwen/coder")!=nil || stops.Load()!=0 {t.Fatal("rollback interrupted request or left routing open")}
	f.release(admitted)
	v=waitActivation(t,f,"routing_drained")
	if v.InFlight!=0 || v.ReplicaState!="drained" || stops.Load()!=0 {t.Fatal("routing rollback stopped process")}
}

func TestActivationFailuresAndSafeStop(t *testing.T) {
	var mode atomic.Int32 // 0=multiple models, 1=busy, 2=bad SSE, 3=idle
	var calls,stops atomic.Int32
	engine:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer engine-secret" {t.Error("wrong credential");http.Error(w,"bad",401);return}
		switch r.URL.Path {
		case "/health":w.WriteHeader(200)
		case "/v1/models":
			if mode.Load()==0 {_,_=fmt.Fprint(w,`{"data":[{"id":"qwen/coder"},{"id":"other"}]}`)} else {_,_=fmt.Fprint(w,`{"data":[{"id":"qwen/coder"}]}`)}
		case "/metrics":
			running:=0;if mode.Load()==1 {running=1}
			_,_=fmt.Fprintf(w,"vllm:num_requests_running %d\nvllm:num_requests_waiting 0\n",running)
		case "/v1/chat/completions":
			calls.Add(1);w.Header().Set("Content-Type","text/event-stream");_,_=fmt.Fprint(w,"data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
		default:http.NotFound(w,r)
		}
	}))
	defer engine.Close()
	f:=activationFleet(t,engine.URL,true)
	f.run=func(_ context.Context,_ Node,script string)error{if script=="/opt/stop"{stops.Add(1)};return nil}
	id:=activationCall(t,f,engine.URL,"start","",200).Run.ID
	waitActivation(t,f,"awaiting_verification")
	for m:=int32(0);m<3;m++ {
		mode.Store(m)
		activationCall(t,f,engine.URL,"verify",id,200)
		v:=waitActivation(t,f,"verification_failed")
		if v.ReplicaState!="drained" || v.CanActivate || v.Run.SmokePassed || v.InFlight!=0 {t.Fatalf("failure exposed traffic %+v",v)}
		activationCall(t,f,engine.URL,"activate",id,409)
	}
	if calls.Load()!=1 {t.Fatalf("wrong model/busy engine got smoke requests: %d",calls.Load())}
	mode.Store(1)
	activationCall(t,f,engine.URL,"rollback",id,200)
	waitActivation(t,f,"rollback_failed")
	if stops.Load()!=0 {t.Fatal("busy engine stopped")}
	mode.Store(3)
	activationCall(t,f,engine.URL,"rollback",id,200)
	waitActivation(t,f,"rolled_back")
	if stops.Load()!=1 || f.Views()[0].State!="stopped" {t.Fatal("safe stop did not complete")}
}

func TestActivationCredentialsAndOptIn(t *testing.T) {
	engine:=testEngine(t,"qwen/coder",func(http.ResponseWriter,*http.Request){t.Error("unexpected inference")},nil)
	f:=activationFleet(t,engine.URL,false)
	if f.ActivationView().Targets[0].CanPrepare {t.Fatal("benchmark opt-in bypassed")}
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing)
	call:=func(method,path,token,body string,want int){
		t.Helper();req:=httptest.NewRequest(method,path,strings.NewReader(body));req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want || strings.Contains(w.Body.String(),engine.URL) || strings.Contains(w.Body.String(),"engine-secret") {t.Fatalf("%s %d want %d: %s",path,w.Code,want,w.Body.String())}
	}
	call("GET","/activation",routing,"",401)
	call("GET","/activation",management,"",200)
	body,_:=json.Marshal(ActivationRequest{Draft:ActivationDraft{Acknowledge:true},ExpectedOrigin:engine.URL})
	call("POST","/activation/coder/prepare",routing,string(body),401)
	call("POST","/activation/coder/prepare",management,`{"draft":{"acknowledge":true,"command":"bad"}}`,400)
	call("POST","/activation/coder/prepare",management,string(body),409)
}

func TestActivationPrepareDoesNotStopExternalEngine(t *testing.T) {
	engine:=testEngine(t,"qwen/coder",func(http.ResponseWriter,*http.Request){t.Error("unexpected inference")},nil)
	f:=activationFleet(t,engine.URL,true)
	f.run=func(context.Context,Node,string)error{t.Error("external engine lifecycle was executed");return nil}
	id:=activationCall(t,f,engine.URL,"prepare","",200).Run.ID
	activationCall(t,f,engine.URL,"rollback",id,409)
	activationCall(t,f,engine.URL,"cancel",id,200)
	if f.Views()[0].State!="drained" {t.Fatal("cancel changed routing")}
}

func TestActivationNeedsAReadableMachine(t *testing.T) {
	f:=activationFleet(t,"http://127.0.0.1:1",true)
	f.run=func(context.Context,Node,string) error {return nil}
	status:="stale"
	f.readMachine=func(string) Sample {return Sample{Status:status}}
	target:=f.ActivationView().Targets[0]
	if target.CanStart || target.Reason=="" || !target.CanPrepare {t.Fatalf("start on an old reading: %+v",target)}
	activationCall(t,f,"http://127.0.0.1:1","start","",409)
	status="online"
	run:=activationCall(t,f,"http://127.0.0.1:1","start","",200).Run.ID
	if v:=waitActivation(t,f,"awaiting_verification");!v.CanRollback {t.Fatalf("%+v",v)}
	status="offline"
	// Rolling back would stop the engine over SSH; giving the run up needs no command.
	v:=f.ActivationView().Targets[0]
	if v.CanRollback || !v.CanCancel {t.Fatalf("%+v",v)}
	activationCall(t,f,"http://127.0.0.1:1","rollback",run,409)
	if v=f.ActivationView().Targets[0];v.Run.State!="awaiting_verification" {t.Fatalf("refused rollback changed the run: %+v",v)}
}
