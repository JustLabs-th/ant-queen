package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func configurationFixture(t *testing.T) (Config,*Fleet) {
	t.Helper()
	dir:=t.TempDir()
	if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
	c:=Config{
		Nodes:[]Node{{ID:"gpu",EngineURL:"http://192.0.2.10:8000"}},
		Replicas:[]ReplicaConfig{{ID:"gpu",Node:"gpu",Pool:"coding",Weight:2,MaxInFlight:5}},
		RoutingPolicyPath:filepath.Join(dir,"legacy.json"),
		ConfigurationManagementPath:filepath.Join(dir,"configuration.json"),
	}
	legacy:=[]byte(`{"coding":{"strategy":"adaptive","max_in_flight":8,"max_waiting_requests":0,"max_kv_cache_ratio":0}}`)
	if err:=os.WriteFile(c.RoutingPolicyPath,legacy,0600);err!=nil {t.Fatal(err)}
	f,err:=NewFleet(context.Background(),c)
	if err!=nil {t.Fatal(err)}
	return c,f
}
func configurationApply(t *testing.T,f *Fleet,v ConfigurationView,s ConfigurationSnapshot) ConfigurationApply {
	t.Helper()
	d:=ConfigurationDraft{Revision:v.Revision,Configuration:s}
	p,status,err:=f.PreviewConfiguration(d)
	if err!=nil || status!=200 || len(p.Changes)==0 {t.Fatalf("preview: %+v %d %v",p,status,err)}
	return ConfigurationApply{ConfigurationDraft:d,Review:p.Review}
}

func TestConfigurationMigrationPreviewApplyRollbackAndRestart(t *testing.T) {
	c,f:=configurationFixture(t)
	baseline:=f.ConfigurationView()
	if !baseline.Editable || len(baseline.History)!=1 || baseline.Configuration.Pools["coding"].MaxInFlight!=8 {
		t.Fatalf("legacy policy not migrated: %+v",baseline)
	}
	if st,err:=os.Stat(c.ConfigurationManagementPath);err!=nil || st.Mode().Perm()!=0600 {t.Fatal("journal must be private")}
	legacy,_:=os.ReadFile(c.RoutingPolicyPath)
	f.mu.Lock()
	r:=f.replicas[0]
	r.view.Ready,r.view.State,r.view.Models,r.view.ObservedAt=true,"active",[]string{"model"},time.Now()
	f.mu.Unlock()
	first,second:=f.admit("coding","model"),f.admit("coding","model")
	if first==nil || second==nil {t.Fatal("expected two active admissions")}
	s:=copyConfiguration(baseline.Configuration)
	s.Replicas["gpu"]=ReplicaTuning{Weight:7,MaxInFlight:1}
	d:=configurationApply(t,f,baseline,s)
	if f.ConfigurationView().Revision!=baseline.Revision || f.Views()[0].MaxInFlight!=5 {t.Fatal("preview mutated live state")}
	before:=d; before.Review=strings.Repeat("0",64)
	if status,_:=f.ApplyConfiguration(before);status!=409 {t.Fatal("unreviewed draft accepted")}
	if status,err:=f.ApplyConfiguration(d);status!=200 || err!=nil {t.Fatalf("apply %d %v",status,err)}
	v:=f.ConfigurationView()
	if v.Revision==baseline.Revision || len(v.History)!=2 || v.Configuration.Replicas["gpu"].Weight!=7 {t.Fatal("new version absent")}
	if state:=f.Views()[0];state.InFlight!=2 || state.State!="active" || state.MaxInFlight!=1 || state.Weight!=7 {t.Fatalf("active capacity changed incorrectly: %+v",state)}
	if f.admit("coding","model")!=nil {t.Fatal("new admission bypassed lowered replica cap")}
	decision,_:=f.PreviewRouting("coding","model",false)
	if x:=candidateByID(t,decision,"gpu");x.Weight!=7 || x.MaxInFlight!=1 || x.Reason!="replica_capacity" {t.Fatalf("wrong effective routing %+v",x)}
	f.release(first);f.release(second)
	if status,_:=f.ApplyConfiguration(d);status!=409 {t.Fatal("stale revision accepted")}
	// Existing routing editor joins the journal, not the old file.
	p:=f.RoutingOverview().Pools[0]
	if status,err:=f.SetRoutingPolicy("coding",RoutingPolicyUpdate{Revision:p.Revision,Policy:RoutingPolicy{Strategy:WeightedRouting,MaxInFlight:3}});status!=200 || err!=nil {t.Fatalf("legacy API: %d %v",status,err)}
	v=f.ConfigurationView()
	if len(v.History)!=3 || v.History[0].Action!="routing_update" {t.Fatal("legacy API did not join version history")}
	if b,_:=os.ReadFile(c.RoutingPolicyPath);string(b)!=string(legacy) {t.Fatal("legacy file changed after migration")}
	old,ok:=f.ConfigurationVersion(baseline.Revision);if !ok {t.Fatal("baseline absent")}
	review:=configurationApply(t,f,v,old)
	if status,err:=f.RollbackConfiguration(ConfigurationRollback{Revision:v.Revision,TargetRevision:baseline.Revision,Review:review.Review});status!=200 || err!=nil {t.Fatalf("rollback %d %v",status,err)}
	restored:=f.ConfigurationView()
	if restored.Revision==baseline.Revision || restored.History[0].Action!="rollback" || restored.History[0].RestoredFrom!=baseline.Revision ||
		configDigest(restored.Configuration)!=configDigest(baseline.Configuration) {t.Fatalf("rollback wrong %+v",restored)}
	// Journal remains source of truth; old legacy file can be removed.
	if err:=os.Remove(c.RoutingPolicyPath);err!=nil {t.Fatal(err)}
	restarted,err:=NewFleet(context.Background(),c)
	if err!=nil {t.Fatal(err)}
	if got:=restarted.ConfigurationView();got.Revision!=restored.Revision || len(got.History)!=4 {t.Fatal("history not durable")}
	if restarted.Views()[0].State!="drained" {t.Fatal("restart replayed admission state")}
	c.Replicas[0].Weight=3
	if _,err:=NewFleet(context.Background(),c);err==nil {t.Fatal("changed operator definition accepted stale journal")}
}

func TestConfigurationBoundsAndStorageConflict(t *testing.T) {
	c,f:=configurationFixture(t)
	v:=f.ConfigurationView()
	missing:=copyConfiguration(v.Configuration);delete(missing.Replicas,"gpu")
	if _,status,_:=f.PreviewConfiguration(ConfigurationDraft{Revision:v.Revision,Configuration:missing});status!=400 {t.Fatal("missing replica accepted")}
	invalid:=copyConfiguration(v.Configuration);invalid.Pools["coding"]=RoutingPolicy{Strategy:"shell"}
	if _,status,_:=f.PreviewConfiguration(ConfigurationDraft{Revision:v.Revision,Configuration:invalid});status!=400 {t.Fatal("invalid policy accepted")}
	s:=copyConfiguration(v.Configuration);s.Replicas["gpu"]=ReplicaTuning{Weight:8,MaxInFlight:1}
	d:=configurationApply(t,f,v,s)
	f.mu.Lock();f.replicas[0].view.Benchmarking=true;f.mu.Unlock()
	if status,_:=f.ApplyConfiguration(d);status!=409 {t.Fatal("benchmark lock ignored")}
	f.mu.Lock();f.replicas[0].view.Benchmarking=false;f.maintenanceRuns=[]*MaintenanceRun{{State:"restarting"}};f.mu.Unlock()
	if status,_:=f.ApplyConfiguration(d);status!=409 {t.Fatal("maintenance lock ignored")}
	f.mu.Lock();f.maintenanceRuns=nil;f.mu.Unlock()
	for i:=0;i<configurationHistoryLimit+3;i++ {
		v=f.ConfigurationView()
		next:=copyConfiguration(v.Configuration)
		next.Replicas["gpu"]=ReplicaTuning{Weight:10+i,MaxInFlight:4}
		apply:=configurationApply(t,f,v,next)
		if status,err:=f.ApplyConfiguration(apply);status!=200 || err!=nil {t.Fatalf("version %d: %d %v",i,status,err)}
	}
	v=f.ConfigurationView()
	if len(v.History)!=configurationHistoryLimit {t.Fatal("history not bounded")}
	next:=copyConfiguration(v.Configuration);next.Replicas["gpu"]=ReplicaTuning{Weight:1,MaxInFlight:1}
	d=configurationApply(t,f,v,next)
	if err:=os.WriteFile(c.ConfigurationManagementPath,[]byte("{}"),0600);err!=nil {t.Fatal(err)}
	if status,_:=f.ApplyConfiguration(d);status!=409 {t.Fatal("external file change overwritten")}
	if f.ConfigurationView().Revision!=v.Revision || f.Views()[0].MaxInFlight!=4 {t.Fatal("failed apply mutated live state")}
	if _,err:=NewFleet(context.Background(),c);err==nil {t.Fatal("malformed persisted journal accepted")}
	c.ConfigurationManagementPath=c.RoutingPolicyPath
	if _,err:=NewFleet(context.Background(),c);err==nil {t.Fatal("colliding path accepted")}
}

func TestConfigurationHTTPStrictAndManagementToken(t *testing.T) {
	_,f:=configurationFixture(t)
	m,r:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,m,r)
	call:=func(method,path,token,body string,want int) string {
		t.Helper()
		w:=httptest.NewRecorder()
		req:=httptest.NewRequest(method,path,strings.NewReader(body))
		req.Header.Set("Authorization","Bearer "+token)
		h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s %s = %d want %d: %s",method,path,w.Code,want,w.Body.String())}
		return w.Body.String()
	}
	v:=f.ConfigurationView()
	s:=copyConfiguration(v.Configuration);s.Replicas["gpu"]=ReplicaTuning{Weight:3,MaxInFlight:4}
	b,_:=json.Marshal(ConfigurationDraft{Revision:v.Revision,Configuration:s})
	body:=string(b)
	call("GET","/configuration",r,"",401)
	call("POST","/configuration/preview",r,body,401)
	call("PUT","/configuration",r,body,401)
	call("POST","/configuration/rollback",r,"{}",401)
	call("GET","/configuration/versions/"+v.Revision,m,"",200)
	call("GET","/configuration/versions/invalid",m,"",400)
	call("POST","/configuration/preview",m,strings.Replace(body,`"weight":3`,`"weight":3,"start_script":"/bin/sh"`,1),400)
	call("POST","/configuration/preview",m,strings.Replace(body,`"max_in_flight":4`,`"max_in_flight":null`,1),400)
	call("POST","/configuration/preview",m,strings.Replace(body, `,"max_in_flight":4`, "",1),400)
	call("POST","/configuration/preview",m,strings.Repeat(" ",ConfigurationMaxBody+1)+body,400)
	result:=call("POST","/configuration/preview",m,body,200)
	var p ConfigurationPreview
	if err:=json.Unmarshal([]byte(result),&p);err!=nil || len(p.Changes)!=2 {t.Fatalf("bad diff %s",result)}
	apply,_:=json.Marshal(ConfigurationApply{ConfigurationDraft:ConfigurationDraft{Revision:v.Revision,Configuration:s},Review:p.Review})
	call("PUT","/configuration",m,string(apply),200)
	call("PUT","/configuration",m,string(apply),409)
	// Unknown revisions never fall through to lifecycle or other dynamic paths.
	call("POST","/configuration/rollback",m,fmt.Sprintf(`{"revision":%q,"target_revision":%q,"review":%q}`,f.ConfigurationView().Revision,strings.Repeat("1",64),strings.Repeat("2",64)),404)
}
