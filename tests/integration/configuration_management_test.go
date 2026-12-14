package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ant-queen/internal/infrastructure"
)

func TestConfigurationAdminProxy(t *testing.T) {
	token,rev,review:=strings.Repeat("m",32),strings.Repeat("a",64),strings.Repeat("b",64)
	var writes,previews atomic.Int32
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("Cookie")!="" || r.Header.Get("X-Gateway-Admin")!="" {
			t.Error("unexpected management proxy headers"); http.Error(w,"unauthorized",401);return
		}
		switch r.Method+" "+r.URL.Path {
		case "GET /configuration","GET /configuration/versions/"+rev:
			_,_=w.Write([]byte(`{}`))
		case "POST /configuration/preview":
			var d infrastructure.ConfigurationDraft
			if infrastructure.DecodeNodeJSON(r.Body,&d)!=nil || d.Revision!=rev || d.Configuration.Replicas["gpu"].Weight!=2 {t.Error("invalid preview");http.Error(w,"bad preview",400);return}
			previews.Add(1);_,_=w.Write([]byte(`{}`))
		case "PUT /configuration":
			var d infrastructure.ConfigurationApply
			if infrastructure.DecodeNodeJSON(r.Body,&d)!=nil || d.Review!=review || d.Revision!=rev {t.Error("invalid apply");http.Error(w,"bad apply",400);return}
			writes.Add(1);_,_=w.Write([]byte(`{"accepted":true}`))
		case "POST /configuration/rollback":
			var d infrastructure.ConfigurationRollback
			if infrastructure.DecodeNodeJSON(r.Body,&d)!=nil || d.TargetRevision!=rev {t.Error("invalid rollback");http.Error(w,"bad rollback",400);return}
			writes.Add(1);_,_=w.Write([]byte(`{"accepted":true}`))
		default:http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
	f:=newFixture(t,nil)
	base:="/admin/api/infrastructure/configuration"
	snapshot:=`{"schema_version":1,"pools":{"coding":{"strategy":"adaptive","max_in_flight":4,"max_waiting_requests":0,"max_kv_cache_ratio":0}},"replicas":{"gpu":{"weight":2,"max_in_flight":4}}}`
	draft:=fmt.Sprintf(`{"revision":%q,"configuration":%s}`,rev,snapshot)
	apply:=fmt.Sprintf(`{"revision":%q,"configuration":%s,"review":%q}`,rev,snapshot,review)
	rollback:=fmt.Sprintf(`{"revision":%q,"target_revision":%q,"review":%q}`,rev,rev,review)
	call:=func(method,path,body string,admin bool,want int) {
		t.Helper()
		status,b,_:=f.call(method,path,"",body,admin)
		if status!=want || strings.Contains(string(b),token) {t.Fatalf("%s %s = %d want %d: %s",method,path,status,want,b)}
	}
	call("GET",base,"",false,200)
	call("GET",base+"/versions/"+rev,"",false,200)
	call("POST",base+"/preview",draft,false,403)
	call("PUT",base,apply,false,403)
	call("POST",base+"/rollback",rollback,false,403)
	call("POST",base+"/preview",strings.Replace(draft,`"weight":2`,`"weight":2,"api_key":"secret"`,1),true,400)
	call("POST",base+"/preview",draft,true,200)
	call("PUT",base,apply,true,200)
	call("POST",base+"/rollback",rollback,true,200)
	if writes.Load()!=2 || previews.Load()!=1 {t.Fatal("unexpected management requests")}
}
