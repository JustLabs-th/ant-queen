package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

func TestRolloutGatewayManagement(t *testing.T) {
	management:=strings.Repeat("m",32)
	origin:="http://192.0.2.50:8000"
	var actions atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+management || r.Header.Get("Cookie")!="" || r.Header.Get("X-Gateway-Admin")!="" {t.Error("wrong controller credential");http.Error(w,"unauthorized",401);return}
		switch r.URL.Path {
		case "/replicas":
			_ = json.NewEncoder(w).Encode([]infrastructure.ReplicaView{{ID:"coder",Node:"gpu",ManagedProfile:true,Origin:origin,State:"drained"}})
		case "/rollouts":
			_ = json.NewEncoder(w).Encode(infrastructure.RolloutView{SchemaVersion:1,Targets:[]infrastructure.RolloutTarget{{ID:"coder",Model:"qwen/coder",CanStart:true}}})
		case "/rollouts/coder/start","/rollouts/coder/advance","/rollouts/coder/promote","/rollouts/coder/rollback":
			var req infrastructure.RolloutRequest
			if r.Method!="POST" || infrastructure.DecodeNodeJSON(r.Body,&req)!=nil || !req.Draft.Acknowledge || req.ExpectedOrigin!=origin {t.Error("invalid trusted request");http.Error(w,"invalid",400);return}
			actions.Add(1)
			_,_=w.Write([]byte(`{"id":"coder","run":{"id":"`+strings.Repeat("A",26)+`","state":"running"}}`))
		default:t.Error("unexpected controller route");http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
	f:=newFixture(t,nil)
	call:=func(method,path,body string,sameOrigin bool,want int){
		t.Helper();status,b,_:=f.call(method,"/admin/api/infrastructure/rollouts"+path,"",body,sameOrigin)
		if status!=want || strings.Contains(string(b),management) || strings.Contains(string(b),origin) {t.Fatalf("%s %d want %d: %s",path,status,want,b)}
	}
	start:=`{"acknowledge":true,"plan":{"min_samples":3,"min_stage_seconds":10,"max_error_percent":5,"max_latency_ratio":2,"window_minutes":5}}`
	step:=`{"acknowledge":true,"run_id":"`+strings.Repeat("A",26)+`"}`
	call("GET","","",false,200)
	call("POST","/coder/start",start,false,403)
	call("POST","/coder/start",`{"acknowledge":true,"origin":"htt://bad"}`,true,400)
	call("POST","/coder/promote",start,true,400)
	call("POST","/coder/start",start,true,200)
	ctx:=context.Background()
	if err:=f.rt.Store.CreateEngineProvider(ctx,store.EngineProvider{Name:"direct",Kind:"vllm",Node:"gpu",BaseURL:origin+"/v1"},"secret");err!=nil {t.Fatal(err)}
	call("POST","/coder/advance",step,true,409)
	call("POST","/coder/promote",step,true,409)
	call("POST","/coder/rollback",step,true,200)
	if actions.Load()!=2 {t.Fatal("direct guard or cancel failed")}
}
func TestRolloutRoles(t *testing.T) {
	m:=newOIDCMock(t)
	f:=ssoFixture(t,m);f.explicitRoles=true
	m.setGroups("/org-admins")
	admin,_:=oidcLogin(t,f,m)
	path:="/admin/api/infrastructure/rollouts/coder/promote"
	if code,b:=ownerCall(t,f,admin,"POST",path,`{}`);code!=403 {t.Fatalf("admin activate %d %s",code,b)}
	m.setSubject("rollout-owner");m.setGroups("/org-owners")
	owner,_:=oidcLogin(t,f,m)
	if code,b:=ownerCall(t,f,owner,"POST",path,`{}`);code!=400 {t.Fatalf("owner validation %d %s",code,b)}
}
