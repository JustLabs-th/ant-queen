package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

type modelCenterProvider struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Pool string `json:"pool,omitempty"`
	Engine string `json:"engine,omitempty"`
	Node string `json:"node,omitempty"`
	Source string `json:"source"`
	Configured bool `json:"configured"`
	Importable bool `json:"importable"`
}
type modelCenterAlias struct {
	Name string `json:"name"`
	Model config.Model `json:"model"`
	Status string `json:"status"`
	Pool string `json:"pool,omitempty"`
}
type modelCenterView struct {
	Inventory infrastructure.ModelInventory `json:"inventory"`
	Providers []modelCenterProvider `json:"providers"`
	Aliases []modelCenterAlias `json:"aliases"`
}

// Identify only the existing controller's exact pool provider contract.
// Browser input is never used to construct an upstream destination.
func managedPoolRoute(controller *url.URL,p config.Provider) (string,bool) {
	u,err:=url.Parse(p.BaseURL)
	if controller==nil || err!=nil || u.Hostname()=="" || !sameDeploymentOrigin(controller,u) ||
		u.Scheme!=controller.Scheme || u.User!=nil || u.RawPath!="" || u.RawQuery!="" || u.ForceQuery || u.Fragment!="" || p.Type!="openai" {
		return "",false
	}
	parts:=strings.Split(strings.TrimSuffix(u.Path,"/"),"/")
	if len(parts)!=4 || parts[0]!="" || parts[1]!="pools" || parts[3]!="v1" || !infrastructureID.MatchString(parts[2]) {return "",false}
	return parts[2],true
}
func configuredRoutingKey() (string,bool) {
	key:=os.Getenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN")
	return key,len(key)>=32 && key!=os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
}

func readModelInventory(ctx context.Context) infrastructure.ModelInventory {
	var v infrastructure.ModelInventory
	if deploymentRead(ctx,"/model-inventory",&v)==nil && v.SchemaVersion==1 && v.Available &&
		v.Pools!=nil && v.Models!=nil && len(v.Pools)<=64 && len(v.Models)<=infrastructure.ModelInventoryLimit &&
		!v.ObservedAt.IsZero() && time.Since(v.ObservedAt)>= -5*time.Second && time.Since(v.ObservedAt)<=30*time.Second {
		return v
	}
	return infrastructure.ModelInventory{SchemaVersion:1,ObservedAt:time.Now().UTC(),Pools:[]infrastructure.PoolModelInventory{},Models:[]infrastructure.ModelInventoryEntry{}}
}

func modelCenterCatalog(inventory infrastructure.ModelInventory,controller *url.URL,providers map[string]config.Provider,view map[string]map[string]any,models map[string]config.Model,key string,keyOK bool) modelCenterView {
	out:=modelCenterView{Inventory:inventory,Providers:[]modelCenterProvider{},Aliases:[]modelCenterAlias{}}
	pools:=map[string]infrastructure.PoolModelInventory{}
	for _,p:=range inventory.Pools {pools[p.Pool]=p}
	byName:=map[string]modelCenterProvider{}
	for name,p:=range providers {
		meta:=view[name]
		source,_:=meta["source"].(string)
		engine,_:=meta["engine_kind"].(string)
		node,_:=meta["engine_node"].(string)
		x:=modelCenterProvider{Name:name,Kind:"external",Source:source,Configured:meta["configured"]==true,Engine:engine,Node:node}
		if pool,ok:=managedPoolRoute(controller,p);ok {
			x.Kind,x.Pool="pool",pool
			x.Importable=inventory.Available && pools[pool].Registered>0 && x.Configured && keyOK && (source!="config" || p.APIKey==key) && engine==""
		} else if u,err:=url.Parse(p.BaseURL);controller!=nil && err==nil && u.Hostname()!="" && sameDeploymentOrigin(controller,u) {
			x.Kind="invalid_pool"
		} else if engine!="" {
			x.Kind="registered_engine"
			x.Importable=x.Configured
		}
		out.Providers=append(out.Providers,x)
		byName[name]=x
	}
	type lookup struct {pool,model string}
	observed:=map[lookup]int{}
	for _,m:=range inventory.Models {observed[lookup{m.Pool,m.Model}]=m.EligibleReplicas}
	for name,m:=range models {
		p,ok:=byName[m.Provider]
		a:=modelCenterAlias{Name:name,Model:m,Pool:p.Pool,Status:"unverified"}
		switch {
		case !ok || p.Kind=="invalid_pool":a.Status="invalid_provider"
		case !p.Configured:a.Status="credential_missing"
		case p.Kind!="pool":
			// Direct engine discovery is explicit and owner-only; other
			// providers are not probed from this page.
		case !inventory.Available:a.Status="unknown"
		case pools[p.Pool].Registered==0:a.Status="pool_missing"
		case !p.Importable:a.Status="route_unverified"
		default:
			count,found:=observed[lookup{p.Pool,m.Model}]
			switch {
			case found && count>0:a.Status="eligible"
			case found:a.Status="not_eligible"
			case inventory.Truncated || pools[p.Pool].Observed<pools[p.Pool].Registered:a.Status="unknown"
			default:a.Status="not_advertised"
			}
		}
		out.Aliases=append(out.Aliases,a)
	}
	sort.Slice(out.Providers,func(i,j int)bool{return out.Providers[i].Name<out.Providers[j].Name})
	sort.Slice(out.Aliases,func(i,j int)bool{return out.Aliases[i].Name<out.Aliases[j].Name})
	return out
}

func (a *Admin) infrastructureModelInventory(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	providers,view,err:=a.providerMap(r.Context())
	models,mErr:=a.Store.Models(r.Context())
	if err!=nil || mErr!=nil {http.Error(w,"model or provider catalog unavailable",503);return}
	controller,_:=infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	key,keyOK:=configuredRoutingKey()
	respond(w,modelCenterCatalog(readModelInventory(r.Context()),controller,providers,view,models,key,keyOK))
}

// Verify the live *routing* credential against the existing pool models
// endpoint, which lists observations without sending an inference request.
func poolAdvertises(ctx context.Context,controller *url.URL,pool,key,model string) bool {
	req,err:=http.NewRequestWithContext(ctx,http.MethodGet,controller.String()+"/pools/"+pool+"/v1/models",nil)
	if err!=nil {return false}
	req.Header.Set("Authorization","Bearer "+key)
	res,err:=infrastructure.Client(5*time.Second).Do(req)
	if err!=nil {return false}
	defer res.Body.Close()
	b,err:=io.ReadAll(io.LimitReader(res.Body,1<<20+1))
	var v struct{Data []struct{ID string `json:"id"`} `json:"data"`}
	if err!=nil || len(b)>1<<20 || res.StatusCode!=200 || json.Unmarshal(b,&v)!=nil {return false}
	for _,id:=range v.Data {if id.ID==model {return true}}
	return false
}

// Import only a new alias from a currently eligible exact model. Ordinary
// catalog APIs retain their existing semantics and policy permissions.
func (a *Admin) infrastructurePoolModelAlias(w http.ResponseWriter,r *http.Request) {
	var d engineAliasDraft
	if !readEngineRequest(w,r,&d) {return}
	if !providerName.MatchString(d.Model.Provider) || len(d.Alias)<1 || len(d.Alias)>120 || strings.TrimSpace(d.Alias)!=d.Alias ||
		strings.ContainsAny(d.Alias,"/\\\r\n\x00") || len(d.Model.Model)>512 {
		http.Error(w,"invalid alias or model",400);return
	}
	if _,ok:=a.Config.Models[d.Alias];ok {http.Error(w,"alias belongs to operator config",409);return}
	p,static:=a.Config.Providers[d.Model.Provider]
	var version *store.PoolProviderVersion
	if !static {
		v,err:=a.Store.PoolProviderCredential(r.Context(),d.Model.Provider)
		if errors.Is(err,store.ErrNotFound) {http.Error(w,"pool provider not found",404);return}
		if err!=nil {http.Error(w,"pool provider unavailable",503);return}
		p=v.Provider;version=&v
	}
	if config.ValidateModel(d.Alias,d.Model,map[string]config.Provider{d.Model.Provider:p})!=nil {http.Error(w,"invalid model limits, metadata or pricing",400);return}
	controller,err:=infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	key,keyOK:=configuredRoutingKey()
	if err!=nil || !keyOK || p.APIKey!=key {http.Error(w,"pool routing credential unavailable or changed",409);return}
	pool,ok:=managedPoolRoute(controller,p)
	if !ok {http.Error(w,"provider is not a managed pool route",409);return}
	if !a.audit(w,r,"infrastructure.pool_model.import_alias",d.Alias) {return}
	if !engineSlot(w) {return}
	defer func(){<-engineProbeSlots}()
	if !poolAdvertises(r.Context(),controller,pool,key,d.Model.Model) {http.Error(w,"pool authentication or exact model discovery failed",409);return}
	inventory:=readModelInventory(r.Context())
	if !inventory.Available {http.Error(w,"current model inventory unavailable",503);return}
	eligible:=false
	for _,m:=range inventory.Models {if m.Pool==pool && m.Model==d.Model.Model && m.EligibleReplicas>0 {eligible=true;break}}
	if !eligible {http.Error(w,"no currently eligible replica for this exact pool model",409);return}
	if err:=a.Store.AddPoolDiscoveredModel(r.Context(),d.Alias,d.Model,version);errors.Is(err,store.ErrInUse) {
		http.Error(w,"alias already exists or provider changed; refresh",409);return
	} else if err!=nil {http.Error(w,"model import failed",503);return}
	respond(w,d.Model)
}
