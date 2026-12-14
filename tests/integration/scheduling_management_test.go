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
func TestSchedulingGatewayManagement(t *testing.T){
 token:=strings.Repeat("m",32)
 var writes atomic.Int32
 controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.Header.Get("Authorization")!="Bearer "+token||r.Header.Get("Cookie")!=""||r.Header.Get("X-Gateway-Admin")!=""{t.Error("incorrect controller credential");http.Error(w,"unauthorized",401);return}
  switch r.URL.Path {
  case "/scheduling":_ = json.NewEncoder(w).Encode(infrastructure.SchedulingView{SchemaVersion:1,Pools:[]infrastructure.SchedulingPoolView{}})
  case "/scheduling/coding":
   var u infrastructure.SchedulingUpdate
   if r.Method!="PUT"||infrastructure.DecodeNodeJSON(r.Body,&u)!=nil||u.Revision!=1||!u.Acknowledge{t.Error("invalid trusted update");http.Error(w,"invalid",400);return}
   writes.Add(1);_,_=w.Write([]byte(`{"accepted":true}`))
  default:t.Error("unexpected controller path");http.NotFound(w,r)
  }
 }));defer controller.Close()
 t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL);t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
 f:=newFixture(t,nil)
 path:="/admin/api/infrastructure/scheduling"
 call:=func(method,suffix,body string,origin bool,want int){t.Helper();status,b,_:=f.call(method,path+suffix,"",body,origin);if status!=want||strings.Contains(string(b),token){t.Fatalf("%s %d want %d: %s",suffix,status,want,b)}}
 body:=`{"revision":1,"acknowledge":true,"tuning":{"queue_limit":4,"wait_ms":500,"interactive_bytes":512,"interactive_output_tokens":32}}`
 call("GET","","",false,200)
 call("PUT","/coding",body,false,403)
 call("PUT","/coding",`{"revision":1,"acknowledge":true,"replicas":{}}`,true,400)
 call("PUT","/coding",body,true,200)
 if writes.Load()!=1{t.Fatal("unexpected writes")}
}
func TestSchedulingRoles(t *testing.T){
 m:=newOIDCMock(t);f:=ssoFixture(t,m);f.explicitRoles=true
 m.setGroups("/org-admins");admin,_:=oidcLogin(t,f,m)
 path:="/admin/api/infrastructure/scheduling/coding"
 if code,b:=ownerCall(t,f,admin,"PUT",path,`{}`);code!=403{t.Fatalf("admin %d %s",code,b)}
 m.setSubject("schedule-owner");m.setGroups("/org-owners");owner,_:=oidcLogin(t,f,m)
 if code,b:=ownerCall(t,f,owner,"PUT",path,`{}`);code!=400{t.Fatalf("owner validation %d %s",code,b)}
}
