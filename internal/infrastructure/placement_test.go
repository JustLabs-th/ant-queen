package infrastructure

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

func placementFloat(v float64)*float64{return &v}

func placementDraft() PlacementDraft {
	return PlacementDraft{Model:"local-coder",DeclaredContextTokens:16384,Engine:"vllm",PromptTokens:8192,OutputTokens:1024,
		Concurrency:2,WeightsMiB:4096,RuntimeMiB:1024,ReservePercent:10,KVMode:"attention",Layers:32,KVHeads:8,HeadDimension:128,KVElementBytes:2}
}

func TestPlacementMemoryAndSafety(t *testing.T) {
	now:=time.Now()
	node:=func(id,kind,state string) PlacementNode {
		return PlacementNode{ID:id,Kind:kind,State:state,Status:"online",ObservedAt:now,ObservedEngines:[]string{"vllm"},
			Total:placementFloat(131072),Used:placementFloat(65536),GPUs:[]PlacementGPU{{Name:"GPU",Total:placementFloat(24576),Used:placementFloat(8192)}}}
	}
	discrete:=node("gpu","nvidia","available")
	discrete.GPUs=append(discrete.GPUs,PlacementGPU{Name:"small",Total:placementFloat(8192),Used:placementFloat(2048)})
	spark:=node("spark","gb10","available")
	spark.GPUs[0].Total=nil // GB10 uses host proxy, not GPU memory gauges.
	cordoned:=node("cordoned","nvidia","cordoned")
	drained:=node("drained","nvidia","drained")
	stale:=node("stale","nvidia","available");stale.ObservedAt=now.Add(-46*time.Second)
	future:=node("future","nvidia","available");future.ObservedAt=now.Add(time.Second)
	invalid:=node("invalid","nvidia","available");invalid.GPUs[0].Used=placementFloat(math.NaN())
	monitor:=node("monitor","nvidia","monitoring_only")
	inventory:=PlacementInventory{Available:true,ObservedAt:now,Nodes:[]PlacementNode{discrete,spark,cordoned,drained,stale,future,invalid,monitor}}
	d:=placementDraft()
	r,err:=PlanPlacement(d,PlacementModel{},inventory,now)
	if err!=nil {t.Fatal(err)}
	if r.Estimate.KVBytesPerToken!=131072 || r.Estimate.KVMiB!=2304 || r.Estimate.RequiredMiB!=7424 || r.Top==nil || r.Top.Node!="spark" {t.Fatalf("unexpected estimate: %+v top %+v",r.Estimate,r.Top)}
	for _,c:=range r.Candidates {
		switch c.Node {
		case "gpu":
			if strings.HasPrefix(c.Device,"GPU observation 1") {
				if c.MemoryStatus!="fit" || c.BudgetMiB==nil || *c.BudgetMiB!=13926 || *c.RemainingMiB!=6502 ||
					*c.MaxConcurrency!=7 || *c.MaxContextTokens!=35224 {t.Fatalf("wrong discrete budget: %+v",c)}
			} else if c.MemoryStatus!="insufficient" {t.Fatalf("small GPU incorrectly combined with others: %+v",c)}
		case "spark":
			if c.BudgetMiB==nil || *c.BudgetMiB!=52428 || c.MemoryKind!="unified_host" {t.Fatalf("wrong unified budget: %+v",c)}
		case "cordoned","drained":if c.PlacementStatus!="blocked" {t.Fatal("unsafe recommendation",c)}
		case "stale","future","invalid":if c.MemoryStatus!="unknown" || c.BudgetMiB!=nil {t.Fatal("unknown memory treated as known",c)}
		case "monitor":if c.PlacementStatus!="review" {t.Fatal("monitor-only node recommended")}
		}
	}
	inventory.MaintenanceActive=true
	r,_=PlanPlacement(d,PlacementModel{},inventory,now)
	if r.Top!=nil {t.Fatal("maintenance recommended a candidate")}
	for _,c:=range r.Candidates {if c.PlacementStatus!="blocked" {t.Fatal("maintenance not blocked")}}
	inventory.MaintenanceActive=false;inventory.Truncated=true
	r,_=PlanPlacement(d,PlacementModel{},inventory,now)
	if r.Top!=nil {t.Fatal("incomplete inventory recommended a candidate")}
	inventory.Truncated=false;d.DeclaredContextTokens=8192
	r,_=PlanPlacement(d,PlacementModel{},inventory,now)
	if r.WorkloadStatus!="exceeds_declared_limits" || r.Top!=nil {t.Fatal("context exceeded")}
	d.DeclaredContextTokens=0
	r,_=PlanPlacement(d,PlacementModel{},inventory,now)
	if r.WorkloadStatus!="unknown_context" || r.Top!=nil {t.Fatal("unknown context recommended")}
	r,_=PlanPlacement(d,PlacementModel{},EmptyPlacementInventory(),now)
	if r.InventoryAvailable || len(r.Candidates)!=0 || r.Estimate.RequiredMiB!=7424 {t.Fatal("offline calculation lost or guessed")}
}

func TestPlacementDraftValidation(t *testing.T) {
	d:=placementDraft()
	for _,change:=range []func(*PlacementDraft){
		func(d *PlacementDraft){d.Engine=""},func(d *PlacementDraft){d.Engine="unknown"},func(d *PlacementDraft){d.Concurrency=1025},
		func(d *PlacementDraft){d.PromptTokens=math.MaxInt64},func(d *PlacementDraft){d.RuntimeMiB=0},func(d *PlacementDraft){d.ReservePercent=0},
		func(d *PlacementDraft){d.Layers=1024;d.KVHeads=1024;d.HeadDimension=4096;d.KVElementBytes=4},
		func(d *PlacementDraft){d.KVBytesPerToken=1},func(d *PlacementDraft){d.Alias="another"},func(d *PlacementDraft){d.Model="bad\nname"},
	} {
		x:=d;change(&x);if ValidatePlacementDraft(x)==nil {t.Fatalf("accepted invalid draft %+v",x)}
	}
	d.KVMode="manual";d.KVBytesPerToken=131072;d.Layers=0;d.KVHeads=0;d.HeadDimension=0;d.KVElementBytes=0
	r,err:=PlanPlacement(d,PlacementModel{},EmptyPlacementInventory(),time.Now())
	if err!=nil || r.Estimate.KVMiB!=2304 {t.Fatalf("manual mode %+v %v",r,err)}
	d.PromptTokens=10000000;d.OutputTokens=1000000;d.Concurrency=1024;d.KVBytesPerToken=64*mib
	r,err=PlanPlacement(d,PlacementModel{},EmptyPlacementInventory(),time.Now())
	if err!=nil || r.Estimate.KVMiB!=11000000*1024*64 {t.Fatalf("bounds overflow %+v %v",r.Estimate,err)}
}

func TestPlacementInventoryManagementOnly(t *testing.T) {
	now:=time.Now()
	c:=New(Config{})
	c.samples=[]Sample{{ID:"node",Kind:"nvidia",Status:"online",ObservedAt:now,Error:"raw-error-secret",
		MemoryTotal:placementFloat(65536),GPUs:[]GPU{{Name:"GPU",MemoryTotal:placementFloat(24576),MemoryUsed:placementFloat(math.Inf(1))}}}}
	f:=&Fleet{nodes:[]Node{{ID:"node"}},cordoned:map[string]bool{"node":true},
		replicas:[]*replica{{view:ReplicaView{ID:"rep",Node:"node",Engine:"vllm",Origin:"secret-origin",Ready:true,ObservedAt:now,Capabilities:engines.Capabilities{Discovery:true}},key:"secret-key"}}}
	h:=Handler(c,f,strings.Repeat("m",32),strings.Repeat("r",32))
	for _,test:=range []struct{token string;status int}{{"",401},{strings.Repeat("r",32),401},{strings.Repeat("m",32),200}} {
		req:=httptest.NewRequest(http.MethodGet,"/placement-inventory",nil)
		req.Header.Set("Authorization","Bearer "+test.token);w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=test.status {t.Fatalf("status %d: %s",w.Code,w.Body.String())}
		if w.Code==200 {
			if strings.Contains(w.Body.String(),"secret") {t.Fatal("secret leaked")}
			var inventory PlacementInventory
			if json.Unmarshal(w.Body.Bytes(),&inventory)!=nil || !inventory.Available || inventory.Nodes[0].State!="cordoned" ||
				inventory.Nodes[0].GPUs[0].Used!=nil || len(inventory.Nodes[0].ObservedEngines)!=1 {t.Fatalf("bad snapshot: %s",w.Body.String())}
		}
	}
	if !f.cordoned["node"] || !math.IsInf(*c.samples[0].GPUs[0].MemoryUsed,1) {t.Fatal("inventory mutated source")}
}
