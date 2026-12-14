package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

// Fetch bounded typed controller data with the operator-selected management
// credential. Never send browser headers or routing credentials.
func deploymentRead(ctx context.Context,route string,out any) error {
	u,err:=infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	token:=os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	if err!=nil || len(token)<32 { return errors.New("controller unavailable") }
	req,err:=http.NewRequestWithContext(ctx,http.MethodGet,u.String()+route,nil)
	if err!=nil { return errors.New("controller unavailable") }
	req.Header.Set("Authorization","Bearer "+token)
	res,err:=infrastructure.Client(5*time.Second).Do(req)
	if err!=nil { return errors.New("controller unavailable") }
	defer res.Body.Close()
	b,err:=io.ReadAll(io.LimitReader(res.Body,1<<20+1))
	if err!=nil || len(b)>1<<20 || res.StatusCode!=200 || json.Unmarshal(b,out)!=nil { return errors.New("controller unavailable") }
	return nil
}

func infrastructureDeployments(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.DeploymentView{Profiles:[]infrastructure.DeploymentProfileView{}})
		return
	}
	infrastructureControlProxy(w,r,"/deployment-profiles")
}

// Known direct providers bypass Fleet admissions. Reject matching URL origins
// conservatively, regardless of path or aliases. This cannot detect external
// clients, DNS aliases or independently configured proxies; the operator must
// dedicate profile endpoints to Fleet traffic.
func (a *Admin) exclusiveFleetOrigin(w http.ResponseWriter,r *http.Request,origin string) bool {
	target,err:=infrastructure.Origin(origin)
	if err!=nil { http.Error(w,"invalid replica origin",409);return false }
	providers,_,err:=a.providerMap(r.Context())
	if err!=nil { http.Error(w,"provider catalog unavailable",503);return false }
	for _,p:=range providers {
		u,err:=url.Parse(p.BaseURL)
		if err==nil && sameDeploymentOrigin(target,u) { http.Error(w,"direct Queen provider uses this engine; migrate it to a pool before lifecycle management",409);return false }
	}
	return true
}
func sameDeploymentOrigin(a,b *url.URL) bool {
	port:=func(u *url.URL)string {
		if p:=u.Port();p!="" { return p }
		if u.Scheme=="https" { return "443" }
		return "80"
	}
	// Same host and port is a conflict even when schemes differ.
	return strings.EqualFold(strings.TrimSuffix(a.Hostname(),"."),strings.TrimSuffix(b.Hostname(),".")) && port(a)==port(b)
}

func (a *Admin) checkReplicaLifecycle(w http.ResponseWriter,r *http.Request,id string) bool {
	var replicas []infrastructure.ReplicaView
	if deploymentRead(r.Context(),"/replicas",&replicas)!=nil { http.Error(w,"replica inventory unavailable",503);return false }
	for _,v:=range replicas {
		if v.ID==id {
			if v.Origin=="" && !v.ManagedProfile { return true } // pre-V4.3 controller
			return a.exclusiveFleetOrigin(w,r,v.Origin)
		}
	}
	http.Error(w,"replica not found",404)
	return false
}
func (a *Admin) infrastructureDeploymentWrite(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	if !infrastructureID.MatchString(id) || r.ContentLength!=0 || len(r.TransferEncoding)!=0 { http.Error(w,"invalid deployment request",400);return }
	action:="register"
	if r.Method==http.MethodDelete { action="unregister" }
	if !a.audit(w,r,"infrastructure.deployment."+action,id) { return }
	if r.Method==http.MethodPut {
		var view infrastructure.DeploymentView
		if deploymentRead(r.Context(),"/deployment-profiles",&view)!=nil { http.Error(w,"deployment inventory unavailable",503);return }
		found:=false
		for _,p:=range view.Profiles {
			if p.ID==id { found=true;if !a.exclusiveFleetOrigin(w,r,p.Origin) { return };break }
		}
		if !found { http.Error(w,"deployment profile not found",404);return }
	}
	infrastructureControlProxy(w,r,"/deployment-profiles/"+id)
}

type poolProviderDraft struct { Pool string `json:"pool"` }

// Create a normal OpenAI-compatible provider pointing at the existing pool
// transport. Explicit insert only: never silently retarget an existing alias.
func (a *Admin) infrastructurePoolProvider(w http.ResponseWriter,r *http.Request) {
	name:=chi.URLParam(r,"name")
	var d poolProviderDraft
	if !providerName.MatchString(name) || infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&d)!=nil || !infrastructureID.MatchString(d.Pool) {
		http.Error(w,"invalid pool provider",400);return
	}
	if _,ok:=a.Config.Providers[name];ok { http.Error(w,"provider name belongs to operator config",409);return }
	if !a.audit(w,r,"infrastructure.pool_provider.create",name) { return }
	origin,err:=infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	key:=os.Getenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN")
	if err!=nil || len(key)<32 || key==os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN") { http.Error(w,"configure a distinct gateway routing token",409);return }
	var replicas []infrastructure.ReplicaView
	if deploymentRead(r.Context(),"/replicas",&replicas)!=nil { http.Error(w,"replica inventory unavailable",503);return }
	found:=false
	for _,v:=range replicas { if v.Pool==d.Pool { found=true;break } }
	if !found { http.Error(w,"pool has no registered replicas",409);return }
	base:=origin.String()+"/pools/"+d.Pool+"/v1"
	// Verify routing credential independently using the read-only models API.
	req,err:=http.NewRequestWithContext(r.Context(),http.MethodGet,base+"/models",nil)
	if err!=nil { http.Error(w,"invalid pool route",409);return }
	req.Header.Set("Authorization","Bearer "+key)
	res,err:=infrastructure.Client(5*time.Second).Do(req)
	if err!=nil { http.Error(w,"pool route validation failed",409);return }
	defer res.Body.Close()
	b,err:=io.ReadAll(io.LimitReader(res.Body,1<<20+1))
	var models struct{ Data []struct{ID string `json:"id"`} `json:"data"` }
	if err!=nil || len(b)>1<<20 || res.StatusCode!=200 || json.Unmarshal(b,&models)!=nil || models.Data==nil {
		http.Error(w,"pool routing token or models endpoint unavailable",409);return
	}
	if err:=a.Store.CreatePoolProvider(r.Context(),name,base,key);errors.Is(err,store.ErrInUse) {
		http.Error(w,"provider name already exists",409);return
	} else if err!=nil { http.Error(w,"pool provider registration failed",503);return }
	respond(w,map[string]string{"name":name,"pool":d.Pool,"base_url":base})
}
