package infrastructure

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

func TestModelInventoryObservedExactAndEligible(t *testing.T) {
	c:=Config{Nodes:[]Node{{ID:"gpu-a",EngineURL:"http://192.0.2.1:8000"},{ID:"gpu-b",EngineURL:"http://192.0.2.2:8000"}},
		Replicas:[]ReplicaConfig{{ID:"a",Node:"gpu-a",Pool:"coding",MaxInFlight:1},{ID:"b",Node:"gpu-b",Pool:"coding",EngineType:"sglang"}}}
	f,err:=NewFleet(context.Background(),c)
	if err!=nil {t.Fatal(err)}
	for _,r:=range f.replicas {
		r.view.State,r.view.Ready,r.view.ObservedAt,r.view.Models="active",true,time.Now(),[]string{"model","model"}
		r.view.Capabilities=engines.Capabilities{Discovery:true,Health:true}
	}
	f.replicas[1].view.Models=[]string{"model","model-other"}
	before:=f.ModelInventory()
	if !before.Available || before.Truncated || len(before.Models)!=2 || before.Pools[0].Observed!=2 {t.Fatalf("bad inventory: %+v",before)}
	m:=before.Models[0]
	if m.Model!="model" || m.EligibleReplicas!=2 || m.EligibleNodes!=2 || len(m.Replicas)!=2 || strings.Join(m.Engines,",")!="sglang,vllm" {t.Fatalf("bad model evidence: %+v",m)}
	f.replicas[0].view.InFlight=1
	f.cordoned["gpu-b"]=true
	m=f.ModelInventory().Models[0]
	if m.EligibleReplicas!=0 || len(m.Replicas)!=2 {t.Fatalf("admission gate ignored: %+v",m)}
	f.replicas[1].view.ObservedAt=time.Now().Add(time.Minute)
	stale:=f.ModelInventory()
	if len(stale.Models)!=1 || stale.Pools[0].Observed!=1 || stale.Models[0].EligibleReplicas!=0 {t.Fatalf("future evidence used: %+v",stale)}
	f.replicas[0].view.Models=nil
	for i:=0;i<ModelInventoryLimit+1;i++ {f.replicas[0].view.Models=append(f.replicas[0].view.Models,fmt.Sprintf("model-%04d",i))}
	bounded:=f.ModelInventory()
	if !bounded.Truncated || len(bounded.Models)!=ModelInventoryLimit {t.Fatalf("inventory not bounded: %d",len(bounded.Models))}
	if f.replicas[0].view.InFlight!=1 || f.replicas[0].view.State!="active" {t.Fatal("inventory changed runtime state")}
}

func TestModelInventoryManagementAuth(t *testing.T) {
	f,err:=NewFleet(context.Background(),Config{})
	if err!=nil {t.Fatal(err)}
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing)
	for _,tc:=range []struct{token string;status int}{{management,200},{routing,401},{"",401}} {
		req:=httptest.NewRequest("GET","/model-inventory",nil)
		req.Header.Set("Authorization","Bearer "+tc.token)
		rec:=httptest.NewRecorder()
		h.ServeHTTP(rec,req)
		if rec.Code!=tc.status {t.Fatalf("bad management auth %d wanted %d",rec.Code,tc.status)}
		if rec.Code==200 && (rec.Header().Get("Cache-Control")!="no-store" || !strings.Contains(rec.Body.String(),"\"models\":[]")) {t.Fatal("bad empty inventory")}
	}
}
