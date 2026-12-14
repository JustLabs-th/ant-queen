package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

func TestModelCenterPoolImport(t *testing.T) {
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	var unavailable,blocked atomic.Bool
	var routeReads atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		token:=management
		if r.URL.Path=="/pools/coding/v1/models" {token=routing}
		if r.Method!="GET" || r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("Cookie")!="" {
			t.Error("unexpected model inventory request");http.Error(w,"unauthorized",401);return
		}
		switch r.URL.Path {
		case "/model-inventory":
			if unavailable.Load() {http.Error(w,"offline",503);return}
			eligible:=2;if blocked.Load() {eligible=0}
			_ = json.NewEncoder(w).Encode(infrastructure.ModelInventory{SchemaVersion:1,Available:true,ObservedAt:time.Now(),
				Pools:[]infrastructure.PoolModelInventory{{Pool:"coding",Registered:2,Observed:2}},
				Models:[]infrastructure.ModelInventoryEntry{{Pool:"coding",Model:"qwen/coder",Replicas:[]string{"a","b"},Engines:[]string{"vllm"},EligibleReplicas:eligible,EligibleNodes:eligible}}})
		case "/pools/coding/v1/models":
			routeReads.Add(1);_,_=w.Write([]byte(`{"data":[{"id":"qwen/coder"}]}`))
		default:t.Error("unexpected controller path");http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
	t.Setenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN",routing)
	f:=newFixture(t,nil)
	ctx:=context.Background()
	if err:=f.rt.Store.CreatePoolProvider(ctx,"coding-pool",controller.URL+"/pools/coding/v1",routing);err!=nil {t.Fatal(err)}
	get:="/admin/api/infrastructure/model-inventory"
	post:="/admin/api/infrastructure/pool-model-aliases"
	call:=func(method,path,body string,owner bool,want int) []byte {
		t.Helper()
		status,b,_:=f.call(method,path,"",body,owner)
		if status!=want || strings.Contains(string(b),management) || strings.Contains(string(b),routing) || strings.Contains(string(b),controller.URL) {t.Fatalf("%s %s: got %d wanted %d: %s",method,path,status,want,b)}
		return b
	}
	b:=call("GET",get,"",false,200)
	if !strings.Contains(string(b),"\"eligible_replicas\":2") {t.Fatal("missing model inventory")}
	draft:=`{"alias":"my-local","model":{"provider":"coding-pool","model":"qwen/coder","max_input_tokens":4096,"max_output_tokens":512,"context_window_tokens":8192,"quantization":"FP8","images":false}}`
	call("POST",post,draft,false,403)
	call("POST",post,strings.Replace(draft,"8192","1",1),true,400)
	call("POST",post,strings.Replace(draft,"qwen/coder","qwen/other",1),true,409)
	blocked.Store(true)
	call("POST",post,draft,true,409)
	blocked.Store(false)
	call("POST",post,draft,true,200)
	saved,err:=f.rt.Store.Model(ctx,"my-local")
	if err!=nil || saved.Model!="qwen/coder" || saved.ContextWindowTokens!=8192 || saved.Quantization!="FP8" || saved.Images==nil || *saved.Images {t.Fatalf("bad metadata: %+v %v",saved,err)}
	call("POST",post,draft,true,409)
	b=call("GET",get,"",false,200)
	if !strings.Contains(string(b),"\"status\":\"eligible\"") {t.Fatal("missing alias mapping")}
	unavailable.Store(true)
	b=call("GET",get,"",false,200)
	if !strings.Contains(string(b),"\"available\":false") || !strings.Contains(string(b),"\"status\":\"unknown\"") {t.Fatal("offline controller treated as ready")}
	call("POST",post,strings.Replace(draft,"my-local","second",1),true,503)
	v,err:=f.rt.Store.PoolProviderCredential(ctx,"coding-pool")
	if err!=nil {t.Fatal(err)}
	key:="rotated-secret"
	if err:=f.rt.Store.PutUIProvider(ctx,"coding-pool","openai",controller.URL+"/pools/coding/v1",&key);err!=nil {t.Fatal(err)}
	m:=config.Model{Provider:"coding-pool",Model:"qwen/coder",MaxInputTokens:1024,MaxOutputTokens:256}
	if err:=f.rt.Store.AddPoolDiscoveredModel(ctx,"stale",m,&v);!errors.Is(err,store.ErrInUse) {t.Fatal("stale provider accepted",err)}
	before:=routeReads.Load()
	call("POST",post,strings.Replace(draft,"my-local","third",1),true,409)
	if routeReads.Load()!=before {t.Fatal("rotated credential sent to controller")}
}
