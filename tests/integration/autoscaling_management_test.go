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
func TestAutoscalingGatewayManagement(t *testing.T) {
 management:=strings.Repeat("m",32)
 origin:="http://192.0.2.50:8000"
 var mutations atomic.Int32
 controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.Header.Get("Authorization")!="Bearer "+management || r.Header.Get("Cookie")!="" || r.Header.Get("X-Gateway-Admin")!="" {t.Error("wrong controller credential");http.Error(w,"unauthorized",401);return}
  switch r.URL.Path {
  case "/replicas":
   _=json.NewEncoder(w).Encode([]infrastructure.ReplicaView{{ID:"coder",Pool:"coding",Node:"gpu",Origin:origin,State:"active"}})
  case "/autoscaling":
   _=json.NewEncoder(w).Encode(infrastructure.ScalingView{SchemaVersion:1,Pools:[]infrastructure.ScalingPool{{Pool:"coding",Active:1,Replicas:1}}})
  case "/autoscaling/coding/start","/autoscaling/coding/stop":
   var req infrastructure.ScalingRequest
   if r.Method!="POST" || infrastructure.DecodeNodeJSON(r.Body,&req)!=nil || !req.Draft.Acknowledge {t.Error("invalid trusted request");http.Error(w,"invalid",400);return}
   if strings.HasSuffix(r.URL.Path,"/start") && req.Origins["coder"]!=origin {t.Error("missing trusted origin")}
   if strings.HasSuffix(r.URL.Path,"/stop") && len(req.Origins)!=0 {t.Error("stop must remain available without origin lookup")}
   mutations.Add(1)
   _=json.NewEncoder(w).Encode(infrastructure.ScalingView{SchemaVersion:1,Pools:[]infrastructure.ScalingPool{{Pool:"coding",Active:1,Replicas:1}}})
  default:t.Error("unexpected controller route");http.NotFound(w,r)
  }
 }))
 defer controller.Close()
 t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
 t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",management)
 f:=newFixture(t,nil)
 call:=func(method,path,body string,sameOrigin bool,want int){
  t.Helper();status,b,_:=f.call(method,"/admin/api/infrastructure/autoscaling"+path,"",body,sameOrigin)
  if status!=want || strings.Contains(string(b),management) || strings.Contains(string(b),origin){t.Fatalf("%s %d want %d: %s",path,status,want,b)}
 }
 start:=`{"acknowledge":true,"plan":{"min_replicas":1,"max_replicas":1,"low_percent":30,"high_percent":80,"cooldown_seconds":30,"window_minutes":5}}`
 stop:=`{"acknowledge":true,"run_id":"`+strings.Repeat("A",26)+`"}`
 call("GET","","",false,200)
 call("POST","/coding/start",start,false,403)
 call("POST","/coding/start",`{"acknowledge":true,"origins":{}}`,true,400)
 call("POST","/coding/start",start,true,200)
 if err:=f.rt.Store.CreateEngineProvider(context.Background(),store.EngineProvider{Name:"direct",Kind:"vllm",Node:"gpu",BaseURL:origin+"/v1"},"secret");err!=nil {t.Fatal(err)}
 call("POST","/coding/start",start,true,409)
 call("POST","/coding/stop",stop,true,200)
 if mutations.Load()!=2 {t.Fatal("unexpected controller mutations")}
}
func TestAutoscalingRoles(t *testing.T) {
 m:=newOIDCMock(t)
 f:=ssoFixture(t,m);f.explicitRoles=true
 m.setGroups("/org-admins")
 admin,_:=oidcLogin(t,f,m)
 path:="/admin/api/infrastructure/autoscaling/coding/start"
 if code,b:=ownerCall(t,f,admin,"POST",path,`{}`);code!=403 {t.Fatalf("admin scaling %d %s",code,b)}
 m.setSubject("scaling-owner");m.setGroups("/org-owners")
 owner,_:=oidcLogin(t,f,m)
 if code,b:=ownerCall(t,f,owner,"POST",path,`{}`);code!=400 {t.Fatalf("owner validation %d %s",code,b)}
}
