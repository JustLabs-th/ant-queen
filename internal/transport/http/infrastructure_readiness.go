package httptransport

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
)

func (a *Admin) infrastructureReadiness(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	var envelope infrastructure.ReadinessEnvelope
	if deploymentRead(r.Context(),"/readiness",&envelope)!=nil ||
		envelope.Report.SchemaVersion!=1 || envelope.Report.ObservedAt.IsZero() || len(envelope.Report.Checks)==0 {
		report:=infrastructure.NewReadinessReport(time.Now())
		report.Add("health","Controller","unknown","Controller is not configured, unavailable, or does not support readiness reports.")
		report.Finalize()
		respond(w,report)
		return
	}
	report:=&envelope.Report
	if age:=time.Since(report.ObservedAt);age< -5*time.Second || age>30*time.Second {
		report.Add("health","Controller report","unknown","Controller assessment timestamp is outside the freshness window; check clocks and refresh.")
	}
	providers,view,pErr:=a.providerMap(r.Context())
	models,mErr:=a.Store.Models(r.Context())
	controller,err:=infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	if pErr!=nil || mErr!=nil || err!=nil {
		report.Add("catalog","Gateway catalog","unknown","Gateway provider or model catalog is unavailable.")
	} else {
		key:=os.Getenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN")
		gatewayReadinessChecks(&envelope,controller,providers,view,models,len(key)>=32 && key!=os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN"),key)
	}
	report.Finalize()
	respond(w,report)
}

// Compare catalog metadata only: no inference or upstream requests, no raw
// credentials or origins in the public report, and no automatic retargeting.
func gatewayReadinessChecks(e *infrastructure.ReadinessEnvelope,controller *url.URL,providers map[string]config.Provider,view map[string]map[string]any,models map[string]config.Model,tokenConfigured bool,routingKey string) {
	r:=&e.Report
	pools:=map[string]bool{}
	origins:=[]*url.URL{}
	invalidOrigins:=0
	for _,replica:=range e.Origins {
		if replica.Registered {pools[replica.Pool]=true}
		if u,err:=infrastructure.Origin(replica.Origin);err==nil {origins=append(origins,u)} else {invalidOrigins++}
	}
	providerPools:=map[string]string{}
	covered:=map[string]bool{}
	conflicts,invalid,other:=0,0,0
	for name,p:=range providers {
		u,err:=url.Parse(p.BaseURL)
		if err!=nil || u.Host=="" {other++;continue}
		direct:=false
		for _,o:=range origins {if sameDeploymentOrigin(o,u) {direct=true;break}}
		if direct {conflicts++}
		if !sameDeploymentOrigin(controller,u) {other++;continue}
		parts:=strings.Split(strings.TrimSuffix(u.Path,"/"),"/")
		if len(parts)!=4 || parts[0]!="" || parts[1]!="pools" || parts[3]!="v1" ||
			u.Scheme!=controller.Scheme || u.User!=nil || u.RawQuery!="" || u.ForceQuery || u.Fragment!="" || u.RawPath!="" ||
			!pools[parts[2]] || p.Type!="openai" || view[name]["configured"]!=true ||
			(p.APIKey!="" && p.APIKey!=routingKey) {
			invalid++
			continue
		}
		providerPools[name]=parts[2]
	}
	switch {
	case conflicts>0:r.Add("catalog","Direct provider conflicts","blocker",fmt.Sprintf("%d Queen providers point directly to managed engine origins, bypassing fleet admissions and drain.",conflicts))
	case len(origins)==0 || invalidOrigins>0:r.Add("catalog","Direct provider conflicts","unknown","Managed origin inventory is absent or incomplete.")
	default:r.Add("catalog","Direct provider conflicts","pass","No known direct Queen provider shares an engine origin. DNS aliases, external clients and independent proxies are not assessed.")
	}
	switch {
	case len(pools)==0:r.Add("catalog","Pool routing credentials","unknown","No registered pools to assess.")
	case !tokenConfigured:r.Add("catalog","Pool routing credentials","blocker","Gateway lacks a distinct configured routing credential.")
	default:r.Add("catalog","Pool routing credentials","pass","Distinct routing credential is configured; authentication against the live controller and UI-stored provider secrets are not verified.")
	}
	if invalid>0 {
		r.Add("catalog","Pool provider configuration","blocker",fmt.Sprintf("%d providers at the controller origin have invalid pool, route, type or key configuration.",invalid))
	}
	var advertised=map[[2]string]int{}
	for _,m:=range r.Models {advertised[[2]string{m.Pool,m.Model}]=m.EligibleReplicas}
	matched,missing:=0,0
	for _,m:=range models {
		pool,ok:=providerPools[m.Provider]
		if !ok {continue}
		if advertised[[2]string{pool,m.Model}]<=0 {missing++;continue}
		matched++
		covered[pool]=true
	}
	switch {
	case missing>0:r.Add("catalog","Exact model aliases","blocker",fmt.Sprintf("%d pool aliases have no currently eligible exact-model evidence; %d matched.",missing,matched))
	case matched==0:r.Add("catalog","Exact model aliases","unknown","No eligible model aliases mapped to managed pools.")
	default:r.Add("catalog","Exact model aliases","pass",fmt.Sprintf("%d pool aliases match currently eligible exact-model advertisements.",matched))
	}
	if len(pools)>len(covered) {
		r.Add("catalog","Pool coverage","warning",fmt.Sprintf("%d of %d registered pools lack an eligible mapped model alias.",len(pools)-len(covered),len(pools)))
	}
	if other>0 {r.Add("catalog","Outside managed pool scope","unknown",fmt.Sprintf("%d provider(s) are outside the managed pool route; connectivity and model behavior are not assessed here.",other))}
}
