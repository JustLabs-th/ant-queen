package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ant-queen/internal/infrastructure"
)

func TestRoutingAdminProxy(t *testing.T) {
	token:=strings.Repeat("m",32)
	revision:=strings.Repeat("a",64)
	var updates atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("X-Gateway-Admin")!="" || r.Header.Get("Cookie")!="" {
			t.Error("unexpected proxy headers");http.Error(w,"unauthorized",401);return
		}
		switch r.URL.Path {
		case "/routing":
			_ = json.NewEncoder(w).Encode(infrastructure.RoutingView{Editable:true,Pools:[]infrastructure.PoolRoutingView{{Pool:"coding",Policy:infrastructure.DefaultRoutingPolicy(),Revision:revision}}})
		case "/routing/coding/preview":
			if r.Method!="GET" || r.URL.Query().Get("model")!="qwen/coder+test & model" || r.URL.Query().Get("stream")!="true" {t.Error("preview query changed")}
			_ = json.NewEncoder(w).Encode(infrastructure.RoutingDecision{Pool:"coding",Selected:"gpu"})
		case "/routing/coding":
			var u infrastructure.RoutingPolicyUpdate
			if r.Method!="PUT" || infrastructure.DecodeNodeJSON(r.Body,&u)!=nil || u.Revision!=revision || u.Policy.Strategy!=infrastructure.AdaptiveRouting {t.Error("invalid typed update");http.Error(w,"bad request",400);return}
			updates.Add(1);_,_=w.Write([]byte(`{"accepted":true}`))
		default:http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
	f:=newFixture(t,nil)
	call:=func(method,path,body string,admin bool,want int) {
		t.Helper()
		status,b,_:=f.call(method,path,"",body,admin)
		if status!=want {t.Fatalf("%s %s = %d want %d: %s",method,path,status,want,b)}
		if strings.Contains(string(b),token){t.Fatal("management token returned")}
	}
	base:="/admin/api/infrastructure/routing"
	body:=fmt.Sprintf(`{"revision":%q,"policy":{"strategy":"adaptive","max_in_flight":6,"max_waiting_requests":4,"max_kv_cache_ratio":0.9}}`,revision)
	call("GET",base,"",false,200)
	call("GET",base+"/coding/preview?model=qwen%2Fcoder%2Btest+%26+model&stream=true","",false,200)
	call("GET",base+"/coding/preview?model=model&stream=invalid","",false,400)
	call("PUT",base+"/coding",body,false,403)
	call("PUT",base+"/coding",strings.Replace(body,`"max_in_flight":6`,`"max_in_flight":-1`,1),true,400)
	call("PUT",base+"/coding",strings.Replace(body,`"max_in_flight":6`,`"max_in_flight":6,"command":"bad"`,1),true,400)
	call("PUT",base+"/coding",body,true,200)
	if updates.Load()!=1 {t.Fatal("unexpected routing writes")}
}
