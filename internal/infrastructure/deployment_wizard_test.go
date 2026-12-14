package infrastructure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeploymentWizardReviewAndRegisterDrained(t *testing.T) {
	ctx:=context.Background()
	engine:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		t.Error("wizard must not probe or call an engine");http.Error(w,"unexpected",500)
	}))
	defer engine.Close()
	dir:=t.TempDir()
	if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
	config:=Config{Nodes:[]Node{{ID:"gpu",Kind:"nvidia",EngineURL:engine.URL}},
		DeploymentRegistryPath:filepath.Join(dir,"deploy.json"),
		DeploymentProfiles:[]ReplicaConfig{{ID:"coder",Node:"gpu",Pool:"coding",Start:"/opt/start",Stop:"/opt/stop"}}}
	f,err:=NewFleet(ctx,config)
	if err!=nil {t.Fatal(err)}
	f.run=func(context.Context,Node,string)error{t.Fatal("wizard executed lifecycle script");return nil}
	c:=New(config)
	online:=func(){c.samples=[]Sample{{ID:"gpu",Kind:"nvidia",Status:"online",ObservedAt:time.Now(),
		GPUs:[]GPU{{Name:"GPU",MemoryTotal:placementFloat(24576),MemoryUsed:placementFloat(1024)}}}}}
	online()
	req:=DeploymentWizardRequest{Draft:DeploymentWizardDraft{Placement:placementDraft(),ProfileID:"coder",Node:"gpu",Device:placementDeviceName(0,"GPU")},ExpectedOrigin:engine.URL}
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(c,f,management,routing)
	call:=func(path,token,body string,want int) string {
		t.Helper();q:=httptest.NewRequest(http.MethodPost,"/deployment-wizard/"+path,strings.NewReader(body))
		q.Header.Set("Authorization","Bearer "+token);w:=httptest.NewRecorder();h.ServeHTTP(w,q)
		if w.Code!=want {t.Fatalf("%s = %d want %d: %s",path,w.Code,want,w.Body.String())}
		if strings.Contains(w.Body.String(),engine.URL) || strings.Contains(w.Body.String(),"/opt/start") {t.Fatal("operator details disclosed")}
		return w.Body.String()
	}
	body:=func(d DeploymentWizardRequest)string{b,_:=json.Marshal(d);return string(b)}
	call("preview",routing,body(req),401)
	call("register",routing,body(req),401)
	call("preview",management,strings.Replace(body(req),"{","{\"command\":\"bad\",",1),400)
	call("register",management,body(req),400)
	b:=call("preview",management,body(req),200)
	var review DeploymentWizardReview
	if json.Unmarshal([]byte(b),&review)!=nil || !review.Eligible || review.Revision=="" || review.Registered ||
		review.Candidate==nil || review.Candidate.MemoryStatus!="fit" || review.Profile.ID!="coder" || review.Estimate.RequiredMiB!=7424 {t.Fatalf("bad review %s",b)}
	if len(f.Views())!=0 {t.Fatal("preview changed membership")}
	if _,err:=os.Stat(config.DeploymentRegistryPath);!os.IsNotExist(err) {t.Fatal("preview wrote registry")}
	approved:=req;approved.Draft.Revision=review.Revision;approved.Draft.ReviewedAt=review.ReviewedAt;approved.Draft.Acknowledge=true
	changed:=approved;changed.Draft.Placement.WeightsMiB++
	call("register",management,body(changed),409)
	changed=approved;changed.Draft.ReviewedAt-=600
	call("register",management,body(changed),409)
	changed=approved;changed.ExpectedOrigin="http://192.0.2.1:9000"
	call("register",management,body(changed),409)
	c.samples[0].ObservedAt=time.Now().Add(-time.Minute)
	call("register",management,body(approved),409)
	online()
	c.samples[0].GPUs[0].MemoryUsed=placementFloat(22000)
	call("register",management,body(approved),409)
	online()
	f.cordoned["gpu"]=true
	call("register",management,body(approved),409)
	f.cordoned["gpu"]=false
	f.maintenanceRuns=[]*MaintenanceRun{{State:"awaiting_step"}}
	call("register",management,body(approved),409)
	f.maintenanceRuns=nil
	if len(f.Views())!=0 {t.Fatal("blocked review changed membership")}
	b=call("register",management,body(approved),200)
	if json.Unmarshal([]byte(b),&review)!=nil || !review.Registered || review.State!="drained" {t.Fatalf("bad registration: %s",b)}
	views:=f.Views()
	if len(views)!=1 || views[0].State!="drained" || views[0].Ready || len(views[0].Models)!=0 || f.admit("coding","local-coder")!=nil {t.Fatal("registration activated routing")}
	call("register",management,body(approved),409)
	r,err:=NewFleet(ctx,config)
	if err!=nil || len(r.Views())!=1 || r.Views()[0].State!="drained" {t.Fatalf("registration not persisted drained: %v",err)}
}

func TestWizardBindsResolvedAliasAndProfile(t *testing.T) {
	engine:=httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter,*http.Request){t.Error("unexpected probe")}))
	defer engine.Close()
	dir:=t.TempDir();if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
	config:=Config{Nodes:[]Node{{ID:"gpu",Kind:"gb10",EngineURL:engine.URL}},DeploymentRegistryPath:filepath.Join(dir,"deploy.json"),
		DeploymentProfiles:[]ReplicaConfig{{ID:"coder",Node:"gpu",Pool:"coding"}}}
	f,err:=NewFleet(context.Background(),config);if err!=nil {t.Fatal(err)}
	c:=New(config);c.samples=[]Sample{{ID:"gpu",Kind:"gb10",Status:"online",ObservedAt:time.Now(),
		MemoryTotal:placementFloat(131072),MemoryUsed:placementFloat(65536),GPUs:[]GPU{{Name:"GB10"}}}}
	d:=placementDraft();d.Alias="coder";d.Model="";d.DeclaredContextTokens=0
	req:=DeploymentWizardRequest{Draft:DeploymentWizardDraft{Placement:d,ProfileID:"coder",Node:"gpu",Device:"Unified memory"},
		Model:PlacementModel{Alias:"coder",Model:"exact-model",ContextWindowTokens:16384,MaxInputTokens:8192,MaxOutputTokens:1024},ExpectedOrigin:engine.URL}
	v,status,err:=ReviewDeployment(c,f,req,false)
	if err!=nil || status!=200 || !v.Eligible {t.Fatalf("bad alias review %+v %d %v",v,status,err)}
	approved:=req;approved.Draft.Acknowledge=true;approved.Draft.ReviewedAt=v.ReviewedAt;approved.Draft.Revision=v.Revision
	approved.Model.Model="different-model"
	if _,s,_:=ReviewDeployment(c,f,approved,true);s!=409 {t.Fatal("changed model accepted")}
	req.Draft.Placement.Engine="sglang"
	v,status,err=ReviewDeployment(c,f,req,false)
	if err!=nil || status!=200 || v.Eligible || v.Revision!="" {t.Fatal("engine mismatch eligible")}
	req.Draft.Placement.Engine="vllm";req.Model.ContextWindowTokens=0
	v,status,err=ReviewDeployment(c,f,req,false)
	if err!=nil || status!=200 || v.Eligible {t.Fatal("unknown context eligible")}
}
