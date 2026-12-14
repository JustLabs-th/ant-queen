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

func TestDeploymentManagementAPI(t *testing.T) {
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	const engineOrigin="http://192.0.2.20:8000"
	var registered atomic.Bool
	var actions atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		token:=management
		if r.URL.Path=="/pools/coding/v1/models" {token=routing}
		if r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("X-Gateway-Admin")!="" {t.Error("incorrect proxy authorization");http.Error(w,"unauthorized",401);return}
		switch r.URL.Path {
		case "/deployment-profiles":
			_ = json.NewEncoder(w).Encode(infrastructure.DeploymentView{Enabled:true,Profiles:[]infrastructure.DeploymentProfileView{{ID:"gpu-coding",Node:"gpu",Pool:"coding",Origin:engineOrigin,Registered:registered.Load()}}})
		case "/deployment-profiles/gpu-coding":
			registered.Store(r.Method=="PUT")
			_,_=w.Write([]byte(`{"accepted":true}`))
		case "/replicas":
			views:=[]infrastructure.ReplicaView{}
			if registered.Load(){views=append(views,infrastructure.ReplicaView{ID:"gpu-coding",Pool:"coding",Origin:engineOrigin,ManagedProfile:true})}
			_ = json.NewEncoder(w).Encode(views)
		case "/replicas/gpu-coding/restart":
			actions.Add(1);w.WriteHeader(202);_,_=w.Write([]byte(`{"accepted":true}`))
		case "/pools/coding/v1/models":
			_,_=w.Write([]byte(`{"object":"list","data":[{"id":"qwen/coder"}]}`))
		default:http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
	t.Setenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN",routing)
	f:=newFixture(t,nil)
	ctx:=context.Background()
	call:=func(method,path,body string,admin bool,want int) {
		t.Helper()
		status,b,_:=f.call(method,path,"",body,admin)
		if status!=want {t.Fatalf("%s %s = %d want %d: %s",method,path,status,want,b)}
		if strings.Contains(string(b),management)||strings.Contains(string(b),routing){t.Fatal("service credential disclosed")}
	}
	profile:="/admin/api/infrastructure/deployment-profiles/gpu-coding"
	pool:="/admin/api/infrastructure/pool-providers/coding-pool"
	restart:="/admin/api/infrastructure/replicas/gpu-coding/restart"
	call("PUT",profile,"",false,403)
	call("PUT",profile,`{"script":"/bin/sh"}`,true,400)
	p:=store.EngineProvider{Name:"direct",Kind:"vllm",Node:"gpu",BaseURL:engineOrigin+"/v1"}
	if err:=f.rt.Store.CreateEngineProvider(ctx,p,"direct-secret");err!=nil {t.Fatal(err)}
	call("PUT",profile,"",true,409)
	if registered.Load(){t.Fatal("unsafe direct registration accepted")}
	if err:=f.rt.Store.DeleteUIProvider(ctx,p.Name);err!=nil {t.Fatal(err)}
	call("PUT",profile,"",true,200)
	call("PUT",pool,`{"pool":"missing"}`,true,409)
	call("PUT",pool,`{"pool":"coding"}`,true,200)
	call("PUT",pool,`{"pool":"coding"}`,true,409)
	provider,ok,err:=f.rt.Store.UIProvider(ctx,"coding-pool")
	if err!=nil||!ok||provider.BaseURL!=controller.URL+"/pools/coding/v1"||provider.APIKey!=routing {t.Fatal("pool provider not saved correctly")}
	if err:=f.rt.Store.CreateEngineProvider(ctx,p,"new-direct-secret");err!=nil {t.Fatal(err)}
	call("POST",restart,"",true,409)
	if actions.Load()!=0 {t.Fatal("restart bypassed direct provider guard")}
	if err:=f.rt.Store.DeleteUIProvider(ctx,p.Name);err!=nil {t.Fatal(err)}
	call("POST",restart,"",true,202)
	if actions.Load()!=1 {t.Fatal("restart not proxied")}
	call("DELETE",profile,"",true,200)
	if registered.Load(){t.Fatal("profile still registered")}
}
