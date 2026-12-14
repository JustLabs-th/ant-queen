package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ant-queen/internal/infrastructure"
)

func TestCapacityAdminProxy(t *testing.T) {
	token:=strings.Repeat("m",32)
	var writes atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("X-Gateway-Admin")!="" || r.Header.Get("Cookie")!="" {
			t.Error("unexpected proxy headers");http.Error(w,"unauthorized",401);return
		}
		switch r.URL.Path {
		case "/capacity-benchmarks":
			_ = json.NewEncoder(w).Encode(infrastructure.CapacityView{Enabled:true})
		case "/capacity-benchmarks/gpu":
			var p infrastructure.CapacityPlan
			if r.Method!="POST" || infrastructure.DecodeNodeJSON(r.Body,&p)!=nil || p.MaxConcurrency!=2 || p.PromptBytes!=1024 || p.OutputTokens!=64 || p.FirstOutputTargetMS!=1000 || p.LatencyTargetMS!=5000 {
				t.Error("invalid typed benchmark plan");http.Error(w,"bad request",400);return
			}
			writes.Add(1);w.WriteHeader(202);_,_=w.Write([]byte(`{"accepted":true}`))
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
	base:="/admin/api/infrastructure/capacity-benchmarks"
	body:=`{"max_concurrency":2,"prompt_bytes":1024,"output_tokens":64,"first_output_target_ms":1000,"latency_target_ms":5000}`
	call("GET",base,"",false,200)
	call("POST",base+"/gpu",body,false,403)
	call("POST",base+"/gpu",strings.Replace(body,`"max_concurrency":2`,`"max_concurrency":9`,1),true,400)
	call("POST",base+"/gpu",strings.Replace(body,`"max_concurrency":2`,`"max_concurrency":2,"prompt":"customer"`,1),true,400)
	call("POST",base+"/gpu",body,true,202)
	if writes.Load()!=1 {t.Fatal("unexpected benchmark writes")}
}
