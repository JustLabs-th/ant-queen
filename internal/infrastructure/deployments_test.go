package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDeploymentRegistryAndPoolRouting(t *testing.T) {
	t.Setenv("TEST_ENGINE_KEY","engine-secret")
	engine:=testEngine(t,"qwen/coder",func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(200)},nil)
	dir:=t.TempDir()
	if err:=os.Chmod(dir,0700);err!=nil { t.Fatal(err) }
	c:=Config{Nodes:[]Node{{ID:"gpu",EngineURL:engine.URL}},DeploymentRegistryPath:filepath.Join(dir,"deployments.json"),
		DeploymentProfiles:[]ReplicaConfig{{ID:"coding",Node:"gpu",Pool:"pool",APIKeyEnv:"TEST_ENGINE_KEY",Start:"/opt/start",Stop:"/opt/stop"}}}
	f,err:=NewFleet(context.Background(),c)
	if err!=nil { t.Fatal(err) }
	if len(f.Views())!=0 || f.Deployments().Profiles[0].Registered {t.Fatal("profile automatically registered")}
	f.poll(context.Background(),f.replicas[0])
	if f.replicas[0].view.Ready || f.admit("pool","qwen/coder")!=nil { t.Fatal("unregistered profile polled or admitted") }
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing)
	call:=func(method,path,token,body string,want int) string {
		t.Helper()
		req:=httptest.NewRequest(method,path,strings.NewReader(body))
		req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s %s: %d want %d (%s)",method,path,w.Code,want,w.Body.String())}
		if strings.Contains(w.Body.String(),"engine-secret") || strings.Contains(w.Body.String(),"TEST_ENGINE_KEY") || strings.Contains(w.Body.String(),"/opt/start") {t.Fatal("operator credential or script disclosed")}
		return w.Body.String()
	}
	call("GET","/deployment-profiles",routing,"",401)
	call("PUT","/deployment-profiles/coding",routing,"",401)
	call("PUT","/deployment-profiles/coding",management,`{"start_script":"/bin/sh"}`,400)
	call("GET","/pools/pool/v1/models",routing,"",404)
	call("PUT","/deployment-profiles/coding",management,"",200)
	call("GET","/pools/pool/v1/models",management,"",401)
	action(t,f,"coding","resume",409)
	f.poll(context.Background(),f.replicas[0])
	if !strings.Contains(call("GET","/pools/pool/v1/models",routing,"",200),"qwen/coder") {t.Fatal("discovery missing exact model")}
	action(t,f,"coding","resume",200)
	r:=f.admit("pool","qwen/coder")
	if r==nil {t.Fatal("registered ready replica not admitted")}
	call("DELETE","/deployment-profiles/coding",management,"",409)
	action(t,f,"coding","drain",200)
	call("DELETE","/deployment-profiles/coding",management,"",409)
	f.release(r)
	// Controller restart restores membership, never active admission or old health.
	restored,err:=NewFleet(context.Background(),c)
	if err!=nil || len(restored.Views())!=1 || restored.Views()[0].State!="drained" || restored.Views()[0].Ready {t.Fatalf("restore failed: %v",err)}
	changed:=c
	changed.DeploymentProfiles=append([]ReplicaConfig(nil),c.DeploymentProfiles...)
	changed.DeploymentProfiles[0].Start="/opt/different"
	if _,err:=NewFleet(context.Background(),changed);err==nil {t.Fatal("changed profile identity accepted")}
	call("DELETE","/deployment-profiles/coding",management,"",200)
	if len(f.Views())!=0 || f.admit("pool","qwen/coder")!=nil {t.Fatal("removed profile remained routable")}
	restored,err=NewFleet(context.Background(),c)
	if err!=nil || len(restored.Views())!=0 {t.Fatalf("unregister not persisted: %v",err)}
	if _,err:=NewFleet(context.Background(),changed);err==nil {t.Fatal("inactive definition silently reused")}
	info,err:=os.Stat(c.DeploymentRegistryPath)
	if err!=nil || info.Mode().Perm()!=0600 {t.Fatal("registry not private")}
	c.Replicas=append([]ReplicaConfig(nil),c.DeploymentProfiles...)
	if validateReplicas(c)==nil {t.Fatal("static/profile duplicate accepted")}
}

func TestRestartRequiresIdleAndExplicitResume(t *testing.T) {
	var busy atomic.Bool
	busy.Store(true)
	engine:=testEngine(t,"model",func(http.ResponseWriter,*http.Request){},func()string{
		n:=0;if busy.Load(){n=1}
		return fmt.Sprintf("vllm:num_requests_running %d\nvllm:num_requests_waiting 0\n",n)
	})
	f:=testFleet(t,engine.URL)
	var stopRuns,startRuns atomic.Int32
	var failStop atomic.Bool
	f.run=func(_ context.Context,_ Node,script string)error{
		switch script {
		case "/opt/stop":stopRuns.Add(1);if failStop.Load(){return errors.New("fixture failure")}
		case "/opt/start":startRuns.Add(1)
		default:t.Error("unexpected launch script")
		}
		return nil
	}
	action(t,f,"r0","resume",200)
	action(t,f,"r0","restart",409)
	action(t,f,"r0","drain",200)
	action(t,f,"r0","restart",202)
	waitState(t,f,"drained")
	if stopRuns.Load()!=0 || startRuns.Load()!=0 || f.Views()[0].Error=="" {t.Fatal("busy restart executed")}
	busy.Store(false);failStop.Store(true)
	action(t,f,"r0","restart",202)
	action(t,f,"r0","resume",409)
	waitState(t,f,"drained")
	if stopRuns.Load()!=1 || startRuns.Load()!=0 {t.Fatal("failed stop triggered start")}
	failStop.Store(false)
	action(t,f,"r0","restart",202)
	waitState(t,f,"drained")
	if stopRuns.Load()!=2 || startRuns.Load()!=1 || f.Views()[0].Ready || f.Views()[0].Error!="" {t.Fatal("restart result invalid")}
	action(t,f,"r0","resume",409)
	f.poll(context.Background(),f.replicas[0])
	action(t,f,"r0","resume",200)
	if r:=f.admit("pool","model");r==nil {t.Fatal("ready explicitly resumed replica not admitted")} else {f.release(r)}
}
