package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
)

func TestPlacementPlannerReadOnly(t *testing.T) {
	management:=strings.Repeat("m",32)
	var offline atomic.Bool
	var reads atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Method!="GET" || r.URL.Path!="/placement-inventory" || r.Header.Get("Authorization")!="Bearer "+management || r.Header.Get("Cookie")!="" {
			t.Error("unexpected controller request");http.Error(w,"unauthorized",401);return
		}
		reads.Add(1)
		if offline.Load() {http.Error(w,"offline",503);return}
		total,used:=24576.0,4096.0
		_ = json.NewEncoder(w).Encode(infrastructure.PlacementInventory{SchemaVersion:1,Available:true,ObservedAt:time.Now(),Nodes:[]infrastructure.PlacementNode{
			{ID:"gpu",Kind:"nvidia",State:"available",Status:"online",ObservedAt:time.Now(),ObservedEngines:[]string{"vllm"},
				GPUs:[]infrastructure.PlacementGPU{{Name:"GPU",Total:&total,Used:&used}}}}})
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
	f:=newFixture(t,nil)
	ctx:=context.Background()
	m:=config.Model{Provider:"mock",Model:"local-coder",ContextWindowTokens:16384,MaxInputTokens:8192,MaxOutputTokens:1024,Quantization:"FP8"}
	if err:=f.rt.Store.SetModel(ctx,"planning-model",m);err!=nil {t.Fatal(err)}
	call:=func(method,path,body string,sameOrigin bool,want int) []byte{
		t.Helper();status,b,_:=f.call(method,"/admin/api/infrastructure/"+path,"",body,sameOrigin)
		if status!=want || strings.Contains(string(b),management) || strings.Contains(string(b),controller.URL) {t.Fatalf("%s %s got %d want %d: %s",method,path,status,want,b)}
		return b
	}
	b:=call("GET","placement-options","",false,200)
	if !strings.Contains(string(b),"planning-model") || !strings.Contains(string(b),"tensorfold") {t.Fatal("missing catalog options")}
	draft:=`{"alias":"planning-model","engine":"vllm","prompt_tokens":8192,"output_tokens":1024,"concurrency":2,"weights_mib":4096,"runtime_mib":1024,"reserve_percent":10,"kv_mode":"manual","kv_bytes_per_token":131072}`
	call("POST","placement-plan",strings.Replace(draft,"planning-model","missing",1),true,404)
	call("POST","placement-plan",strings.Replace(draft,"{","{\"url\":\"http://bad\",",1),true,400)
	call("POST","placement-plan",draft,false,403)
	if reads.Load()!=0 {t.Fatal("invalid draft made a controller call")}
	b=call("POST","placement-plan",draft,true,200)
	var report infrastructure.PlacementReport
	if json.Unmarshal(b,&report)!=nil || report.Top==nil || report.Top.Node!="gpu" || report.Estimate.RequiredMiB!=7424 || report.Model.Quantization!="FP8" {t.Fatalf("wrong report %s",b)}
	offline.Store(true)
	b=call("POST","placement-plan",draft,true,200)
	report=infrastructure.PlacementReport{}
	if json.Unmarshal(b,&report)!=nil || report.InventoryAvailable || report.Top!=nil || report.Estimate.RequiredMiB!=7424 {t.Fatalf("wrong offline report %s",b)}
	saved,err:=f.rt.Store.Model(ctx,"planning-model")
	if err!=nil || saved.Model!=m.Model || saved.MaxInputTokens!=m.MaxInputTokens {t.Fatal("planner modified catalog",err)}
}
