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

func TestOperationsAdminProxy(t *testing.T) {
	token:=strings.Repeat("m",32)
	id:=strings.Repeat("A",26)
	var writes atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("X-Gateway-Admin")!="" || r.Header.Get("Cookie")!="" {
			t.Error("unexpected proxy headers");http.Error(w,"unauthorized",401);return
		}
		switch r.URL.Path {
		case "/operations":
			if r.Method!="GET" {t.Error("unexpected read method")}
			_ = json.NewEncoder(w).Encode(infrastructure.OperationsView{Enabled:true})
		case "/incidents/"+id+"/acknowledge":
			if r.Method!="POST" || r.ContentLength!=0 || len(r.TransferEncoding)!=0 {t.Error("invalid incident proxy request");http.Error(w,"bad request",400);return}
			writes.Add(1);_,_=w.Write([]byte(`{"accepted":true}`))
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
	base:="/admin/api/infrastructure"
	path:=base+"/incidents/"+id+"/acknowledge"
	call("GET",base+"/operations","",false,200)
	call("POST",path,"",false,403)
	call("POST",path,"{}",true,400)
	call("POST",base+"/incidents/invalid/acknowledge","",true,400)
	call("POST",path,"",true,200)
	if writes.Load()!=1 {t.Fatal("unexpected incident writes")}
}
