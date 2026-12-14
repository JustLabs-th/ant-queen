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

func TestActivationGatewayManagement(t *testing.T) {
	management:=strings.Repeat("m",32)
	origin:="http://192.0.2.50:8000"
	var actions atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+management || r.Header.Get("Cookie")!="" || r.Header.Get("X-Gateway-Admin")!="" {t.Error("wrong controller credential");http.Error(w,"unauthorized",401);return}
		switch r.URL.Path {
		case "/replicas":
			_ = json.NewEncoder(w).Encode([]infrastructure.ReplicaView{{ID:"coder",Node:"gpu",ManagedProfile:true,Origin:origin,State:"drained"}})
		case "/activation":
			_ = json.NewEncoder(w).Encode(infrastructure.ActivationView{SchemaVersion:1,Targets:[]infrastructure.ActivationTarget{{ID:"coder",Model:"qwen/coder",CanPrepare:true}}})
		case "/activation/coder/prepare","/activation/coder/verify","/activation/coder/activate","/activation/coder/cancel":
			var req infrastructure.ActivationRequest
			if r.Method!="POST" || infrastructure.DecodeNodeJSON(r.Body,&req)!=nil || !req.Draft.Acknowledge || req.ExpectedOrigin!=origin {t.Error("invalid trusted request");http.Error(w,"invalid",400);return}
			actions.Add(1)
			_,_=w.Write([]byte(`{"id":"coder","run":{"id":"`+strings.Repeat("A",26)+`","state":"awaiting_verification"}}`))
		default:t.Error("unexpected controller route");http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
	f:=newFixture(t,nil)
	call:=func(method,path,body string,sameOrigin bool,want int){
		t.Helper();status,b,_:=f.call(method,"/admin/api/infrastructure/activation"+path,"",body,sameOrigin)
		if status!=want || strings.Contains(string(b),management) || strings.Contains(string(b),origin) {t.Fatalf("%s %d want %d: %s",path,status,want,b)}
	}
	start:=`{"acknowledge":true}`
	step:=`{"acknowledge":true,"run_id":"`+strings.Repeat("A",26)+`"}`
	call("GET","","",false,200)
	call("POST","/coder/prepare",start,false,403)
	call("POST","/coder/prepare",`{"acknowledge":true,"origin":"htt://bad"}`,true,400)
	call("POST","/coder/activate",start,true,400)
	call("POST","/coder/prepare",start,true,200)
	ctx:=context.Background()
	if err:=f.rt.Store.CreateEngineProvider(ctx,store.EngineProvider{Name:"direct",Kind:"vllm",Node:"gpu",BaseURL:origin+"/v1"},"secret");err!=nil {t.Fatal(err)}
	call("POST","/coder/verify",step,true,409)
	call("POST","/coder/activate",step,true,409)
	call("POST","/coder/cancel",step,true,200)
	if actions.Load()!=2 {t.Fatal("direct guard or cancel failed")}
}
func TestActivationRoles(t *testing.T) {
	m:=newOIDCMock(t)
	f:=ssoFixture(t,m);f.explicitRoles=true
	m.setGroups("/org-admins")
	admin,_:=oidcLogin(t,f,m)
	path:="/admin/api/infrastructure/activation/coder/activate"
	if code,b:=ownerCall(t,f,admin,"POST",path,`{}`);code!=403 {t.Fatalf("admin activate %d %s",code,b)}
	m.setSubject("activation-owner");m.setGroups("/org-owners")
	owner,_:=oidcLogin(t,f,m)
	if code,b:=ownerCall(t,f,owner,"POST",path,`{}`);code!=400 {t.Fatalf("owner validation %d %s",code,b)}
}
