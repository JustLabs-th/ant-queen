package httptransport

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
)
func TestGatewayReadinessCatalog(t *testing.T) {
	controller,_:=url.Parse("http://controller:9000")
	key:=strings.Repeat("r",32)
	makeEnvelope:=func() infrastructure.ReadinessEnvelope {
		r:=infrastructure.NewReadinessReport(time.Now())
		r.Models=[]infrastructure.ReadinessModel{{Pool:"coding",Model:"exact",EligibleReplicas:1}}
		return infrastructure.ReadinessEnvelope{Report:r,Origins:[]infrastructure.ReadinessOrigin{{ID:"a",Pool:"coding",Origin:"http://private-engine:8000",Registered:true}}}
	}
	providers:=map[string]config.Provider{"pool":{Type:"openai",BaseURL:"http://controller:9000/pools/coding/v1",APIKey:key}}
	view:=map[string]map[string]any{"pool":{"configured":true}}
	models:=map[string]config.Model{"alias":{Provider:"pool",Model:"exact"}}
	e:=makeEnvelope()
	gatewayReadinessChecks(&e,controller,providers,view,models,true,key)
	e.Report.Finalize()
	if e.Report.Overall!="checks_passed" {t.Fatalf("valid catalog: %+v",e.Report)}
	providers["direct"]=config.Provider{Type:"openai",BaseURL:"https://PRIVATE-ENGINE:8000/v1",APIKey:"secret"}
	models["alias"]=config.Model{Provider:"pool",Model:"wrong"}
	e=makeEnvelope()
	gatewayReadinessChecks(&e,controller,providers,view,models,false,key)
	e.Report.Finalize()
	if e.Report.Overall!="blocked" || e.Report.Counts["blocker"]!=3 {t.Fatalf("bad catalog not blocked: %+v",e.Report)}
	b,_:=json.Marshal(e.Report)
	for _,s:=range []string{"private-engine","PRIVATE-ENGINE","controller:9000",key,"secret"} {
		if strings.Contains(string(b),s) {t.Fatalf("sensitive data in report")}
	}
}
