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

func TestMaintenanceAdminProxy(t *testing.T) {
	const engineOrigin="http://192.0.2.20:8000"
	token,id:=strings.Repeat("m",32),strings.Repeat("A",26)
	var creates,drains,restarts,cancels atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("X-Gateway-Admin")!="" || r.Header.Get("Cookie")!="" {
			t.Error("unexpected proxy headers");http.Error(w,"unauthorized",401);return
		}
		switch r.URL.Path {
		case "/maintenance":
			if r.Method=="POST" {
				var p infrastructure.MaintenancePlan
				if infrastructure.DecodeNodeJSON(r.Body,&p)!=nil || infrastructure.ValidateMaintenancePlan(p)!=nil || len(p.Replicas)!=1 || p.Replicas[0]!="gpu" {
					t.Error("invalid typed plan");http.Error(w,"bad request",400);return
				}
				creates.Add(1);_ = json.NewEncoder(w).Encode(infrastructure.MaintenanceRun{ID:id,State:"awaiting_step"})
			} else {_ = json.NewEncoder(w).Encode(infrastructure.MaintenanceView{Enabled:true})}
		case "/replicas":
			_ = json.NewEncoder(w).Encode([]infrastructure.ReplicaView{{ID:"gpu",Origin:engineOrigin}})
		case "/maintenance/"+id+"/steps/gpu/drain":
			drains.Add(1);w.WriteHeader(202);_,_=w.Write([]byte(`{"accepted":true}`))
		case "/maintenance/"+id+"/steps/gpu/restart":
			restarts.Add(1);w.WriteHeader(202);_,_=w.Write([]byte(`{"accepted":true}`))
		case "/maintenance/"+id+"/cancel":
			cancels.Add(1);_,_=w.Write([]byte(`{"accepted":true}`))
		default:http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
	f:=newFixture(t,nil)
	call:=func(method,path,body string,admin bool,want int){
		t.Helper()
		status,b,_:=f.call(method,path,"",body,admin)
		if status!=want {t.Fatalf("%s %s = %d want %d: %s",method,path,status,want,b)}
		if strings.Contains(string(b),token){t.Fatal("management token returned")}
	}
	base:="/admin/api/infrastructure/maintenance"
	body:=`{"replicas":["gpu"],"window_minutes":5,"drain_timeout_seconds":15,"ready_timeout_seconds":30}`
	call("GET",base,"",false,200)
	call("POST",base,body,false,403)
	call("POST",base,strings.Replace(body,`"window_minutes":5`,`"window_minutes":5,"script":"/bin/sh"`,1),true,400)
	call("POST",base,body,true,200)
	step:=base+"/"+id+"/steps/gpu/"
	call("POST",step+"drain","",false,403)
	call("POST",step+"drain","{}",true,400)
	p:=store.EngineProvider{Name:"direct-maintenance",Kind:"vllm",Node:"gpu",BaseURL:engineOrigin+"/v1"}
	ctx:=context.Background()
	if err:=f.rt.Store.CreateEngineProvider(ctx,p,"direct-secret");err!=nil {t.Fatal(err)}
	call("POST",step+"drain","",true,409)
	if err:=f.rt.Store.DeleteUIProvider(ctx,p.Name);err!=nil {t.Fatal(err)}
	call("POST",step+"drain","",true,202)
	// Catalog changes during drain must be detected on the restart confirmation.
	if err:=f.rt.Store.CreateEngineProvider(ctx,p,"direct-secret");err!=nil {t.Fatal(err)}
	call("POST",step+"restart","",true,409)
	if err:=f.rt.Store.DeleteUIProvider(ctx,p.Name);err!=nil {t.Fatal(err)}
	call("POST",step+"restart","",true,202)
	call("POST",base+"/"+id+"/cancel","",true,200)
	if creates.Load()!=1 || drains.Load()!=1 || restarts.Load()!=1 || cancels.Load()!=1 {t.Fatal("unexpected maintenance writes")}
}
