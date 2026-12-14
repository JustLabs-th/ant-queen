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
	"ant-queen/internal/store"
)

func TestDeploymentWizardGateway(t *testing.T) {
	management:=strings.Repeat("m",32)
	engineOrigin:="http://192.0.2.40:8000"
	var previews,registrations atomic.Int32
	var registered atomic.Bool
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+management || r.Header.Get("Cookie")!="" || r.Header.Get("X-Gateway-Admin")!="" {t.Error("invalid management proxy");http.Error(w,"unauthorized",401);return}
		switch r.URL.Path {
		case "/deployment-profiles":
			if r.Method!="GET" {t.Error("unexpected mutation");http.Error(w,"invalid",400);return}
			_ = json.NewEncoder(w).Encode(infrastructure.DeploymentView{Enabled:true,Profiles:[]infrastructure.DeploymentProfileView{
				{ID:"coder",Node:"gpu",Engine:"vllm",Pool:"coding",Origin:engineOrigin,Registered:registered.Load()}}})
		case "/deployment-wizard/preview","/deployment-wizard/register":
			var req infrastructure.DeploymentWizardRequest
			if r.Method!="POST" || infrastructure.DecodeNodeJSON(r.Body,&req)!=nil ||
				req.Model.Model!="qwen/coder" || req.Model.Alias!="planning-model" || req.Model.ContextWindowTokens!=16384 ||
				req.ExpectedOrigin!=engineOrigin || req.Draft.ProfileID!="coder" || req.Draft.Node!="gpu" {
				t.Error("gateway did not resolve trusted request");http.Error(w,"invalid",400);return
			}
			if strings.HasSuffix(r.URL.Path,"register") {
				if !req.Draft.Acknowledge || req.Draft.Revision!=strings.Repeat("a",64) {t.Error("approval not forwarded");http.Error(w,"invalid",400);return}
				registrations.Add(1);registered.Store(true)
				_,_=w.Write([]byte(`{"schema_version":1,"registered":true,"state":"drained"}`))
			} else {
				previews.Add(1)
				_ = json.NewEncoder(w).Encode(infrastructure.DeploymentWizardReview{SchemaVersion:1,Eligible:true,Revision:strings.Repeat("a",64),ReviewedAt:time.Now().Unix()})
			}
		default:t.Error("unexpected controller path: "+r.URL.Path);http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
	f:=newFixture(t,nil)
	ctx:=context.Background()
	if err:=f.rt.Store.SetModel(ctx,"planning-model",config.Model{Provider:"mock",Model:"qwen/coder",ContextWindowTokens:16384,MaxInputTokens:8192,MaxOutputTokens:1024});err!=nil {t.Fatal(err)}
	call:=func(path,body string,sameOrigin bool,want int) []byte{
		t.Helper();status,b,_:=f.call("POST","/admin/api/infrastructure/deployment-wizard/"+path,"",body,sameOrigin)
		if status!=want || strings.Contains(string(b),management) || strings.Contains(string(b),engineOrigin) {t.Fatalf("%s got %d want %d: %s",path,status,want,b)}
		return b
	}
	d:=infrastructure.DeploymentWizardDraft{ProfileID:"coder",Node:"gpu",Device:"GPU observation 1 · GPU",
		Placement:infrastructure.PlacementDraft{Alias:"planning-model",Engine:"vllm",PromptTokens:8192,OutputTokens:1024,Concurrency:2,
			WeightsMiB:4096,RuntimeMiB:1024,ReservePercent:10,KVMode:"manual",KVBytesPerToken:131072}}
	body:=func(d infrastructure.DeploymentWizardDraft)string{b,_:=json.Marshal(d);return string(b)}
	call("preview",body(d),false,403)
	call("preview",strings.Replace(body(d),"{","{\"expected_origin\":\"http://bad\",",1),true,400)
	call("register",body(d),true,400)
	if previews.Load()!=0 || registrations.Load()!=0 {t.Fatal("invalid request reached controller")}
	b:=call("preview",body(d),true,200)
	var review infrastructure.DeploymentWizardReview
	if json.Unmarshal(b,&review)!=nil || !review.Eligible || registered.Load() {t.Fatal("preview failed or changed state")}
	d.Acknowledge=true;d.ReviewedAt=review.ReviewedAt;d.Revision=review.Revision
	if err:=f.rt.Store.CreateEngineProvider(ctx,store.EngineProvider{Name:"direct",Kind:"vllm",Node:"gpu",BaseURL:engineOrigin+"/v1"},"secret");err!=nil {t.Fatal(err)}
	call("register",body(d),true,409)
	if registrations.Load()!=0 {t.Fatal("direct-provider exclusion bypassed")}
	if err:=f.rt.Store.DeleteUIProvider(ctx,"direct");err!=nil {t.Fatal(err)}
	call("register",body(d),false,403)
	call("register",body(d),true,200)
	call("register",body(d),true,409)
	if registrations.Load()!=1 || !registered.Load() {t.Fatal("incorrect registration count")}
}

func TestDeploymentWizardRoles(t *testing.T) {
	m:=newOIDCMock(t)
	f:=ssoFixture(t,m)
	f.explicitRoles=true
	m.setGroups("/org-admins")
	admin,_:=oidcLogin(t,f,m)
	path:="/admin/api/infrastructure/deployment-wizard/"
	// Empty draft must reach validation for an admin preview but not the
	// owner-only registration handler. Authentication/CSRF middleware is real.
	if code,b:=ownerCall(t,f,admin,"POST",path+"preview",`{}`);code!=400 {t.Fatalf("admin preview %d %s",code,b)}
	if code,b:=ownerCall(t,f,admin,"POST",path+"register",`{}`);code!=403 {t.Fatalf("admin register %d %s",code,b)}
	m.setSubject("wizard-owner")
	m.setGroups("/org-owners")
	owner,_:=oidcLogin(t,f,m)
	if code,b:=ownerCall(t,f,owner,"POST",path+"register",`{}`);code!=400 {t.Fatalf("owner validation %d %s",code,b)}
}
