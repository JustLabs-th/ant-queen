package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/infrastructure"
)

func TestReadinessAdminProxy(t *testing.T) {
	token:=strings.Repeat("m",32)
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Method!="GET" || r.URL.Path!="/readiness" || r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("Cookie")!="" {
			t.Error("unexpected controller request");http.Error(w,"unauthorized",401);return
		}
		report:=infrastructure.NewReadinessReport(time.Now())
		report.Add("health","Fixture","unknown","Readiness fixture.")
		_ = json.NewEncoder(w).Encode(infrastructure.ReadinessEnvelope{Report:report,Origins:[]infrastructure.ReadinessOrigin{{ID:"fixture",Origin:"http://private-origin:8000"}}})
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
	f:=newFixture(t,nil)
	path:="/admin/api/infrastructure/readiness"
	for _,owner:=range []bool{false,true} {
		status,b,_:=f.call("GET",path,"","",owner)
		var report infrastructure.ReadinessReport
		if status!=200 || json.Unmarshal(b,&report)!=nil || report.Overall!="needs_review" || strings.Contains(string(b),token) || strings.Contains(string(b),"private-origin") {t.Fatalf("unexpected report status %d: %s",status,b)}
	}
	t.Setenv("QUEEN_INFRASTRUCTURE_URL","")
	status,b,_:=f.call("GET",path,"","",false)
	if status!=200 || !strings.Contains(string(b),"\"overall\":\"needs_review\"") {t.Fatalf("disabled controller: %d %s",status,b)}
}
