package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/infrastructure/engines"
	"ant-queen/internal/store"
)

type engineDraft struct {
	Name string `json:"name"`
	Node string `json:"node"`
	Kind string `json:"engine"`
	Scheme string `json:"scheme"`
	Port int `json:"port"`
	Key string `json:"api_key"`
}

type engineObservation struct {
	Ready bool `json:"ready"`
	Engine string `json:"engine"`
	Models []string `json:"models"`
	Capabilities engines.Capabilities `json:"capabilities"`
	Metrics engines.Metrics `json:"metrics"`
	ObservedAt time.Time `json:"observed_at"`
	Error string `json:"error,omitempty"`
}
type engineRegistration struct {
	store.EngineProvider
	NodeCurrent bool `json:"node_current"`
	Shadowed bool `json:"shadowed"`
}
type engineManagementView struct {
	Engines []engineRegistration `json:"engines"`
	Nodes []infrastructure.NodeRecord `json:"nodes"`
	Kinds []engines.Descriptor `json:"kinds"`
	InventoryAvailable bool `json:"inventory_available"`
}

var engineProbeSlots=make(chan struct{},4)

func readEngineRequest(w http.ResponseWriter,r *http.Request,v any) bool {
	w.Header().Set("Cache-Control","no-store")
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,16<<10),v)!=nil {
		http.Error(w,"invalid engine request",400)
		return false
	}
	return true
}

// The only inventory source is Queen's operator-configured controller origin.
// No browser-supplied IP, URL, environment name, or credential is sent to it.
func engineInventory(ctx context.Context) ([]infrastructure.NodeRecord,error) {
	u,err:=infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	token:=os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	if err!=nil || len(token)<32 {return nil,errors.New("infrastructure inventory unavailable")}
	req,err:=http.NewRequestWithContext(ctx,http.MethodGet,u.String()+"/node-registry",nil)
	if err!=nil {return nil,errors.New("infrastructure inventory unavailable")}
	req.Header.Set("Authorization","Bearer "+token)
	resp,err:=infrastructure.Client(4*time.Second).Do(req)
	if err!=nil {return nil,errors.New("infrastructure inventory unavailable")}
	defer resp.Body.Close()
	if resp.StatusCode!=200 {return nil,errors.New("infrastructure inventory unavailable")}
	b,err:=io.ReadAll(io.LimitReader(resp.Body,1<<20+1))
	var view infrastructure.NodeRegistryView
	if err!=nil || len(b)>1<<20 || json.Unmarshal(b,&view)!=nil || view.Nodes==nil || len(view.Nodes)>64 {
		return nil,errors.New("invalid infrastructure inventory")
	}
	return view.Nodes,nil
}

func eligibleEngineNode(n infrastructure.NodeRecord) bool {
	ip,err:=netip.ParseAddr(n.Host)
	return infrastructureID.MatchString(n.ID) && err==nil && ip.Zone()=="" && !ip.Is4In6() && ip.String()==n.Host &&
		ip.IsGlobalUnicast() && !ip.IsLoopback() && !config.IsMetadataAddress(ip) &&
		(n.Source=="config" || (n.Source=="registry" && n.Fingerprint!=""))
}

func findEngineNode(nodes []infrastructure.NodeRecord,id string) (infrastructure.NodeRecord,bool) {
	for _,n:=range nodes {if n.ID==id && eligibleEngineNode(n) {return n,true}}
	return infrastructure.NodeRecord{},false
}

func draftEngine(d engineDraft,nodes []infrastructure.NodeRecord) (store.EngineProvider,*url.URL,error) {
	if !providerName.MatchString(d.Name) || !infrastructureID.MatchString(d.Node) || d.Kind=="" || !engines.Valid(d.Kind) ||
		(d.Scheme!="http" && d.Scheme!="https") || d.Port<1 || d.Port>65535 ||
		d.Key=="" || len(d.Key)>4096 || strings.ContainsAny(d.Key,"\r\n\x00") || strings.TrimSpace(d.Key)!=d.Key {
		return store.EngineProvider{},nil,errors.New("invalid engine details; enter a key (none for unauthenticated engines)")
	}
	n,ok:=findEngineNode(nodes,d.Node)
	if !ok {return store.EngineProvider{},nil,errors.New("select an eligible registered node with a literal management IP")}
	u:=&url.URL{Scheme:d.Scheme,Host:net.JoinHostPort(n.Host,strconv.Itoa(d.Port))}
	return store.EngineProvider{Name:d.Name,Kind:d.Kind,Node:n.ID,Fingerprint:n.Fingerprint,BaseURL:u.String()+"/v1",Configured:true},u,nil
}

func currentEngine(p store.EngineProvider,nodes []infrastructure.NodeRecord) (*url.URL,bool) {
	n,ok:=findEngineNode(nodes,p.Node)
	if !ok || p.Fingerprint!=n.Fingerprint {return nil,false}
	u,err:=url.Parse(p.BaseURL)
	if err!=nil || u.Hostname()!=n.Host || u.Path!="/v1" || u.RawPath!="" || u.User!=nil || u.RawQuery!="" || u.Fragment!="" || u.Port()=="" {return nil,false}
	port,err:=strconv.Atoi(u.Port())
	if err!=nil || port<1 || port>65535 || (u.Scheme!="http" && u.Scheme!="https") {return nil,false}
	u.Path=""
	return u,true
}

// Same engine-specific contracts as Fleet polling, with bounded read-only
// requests. Probe the exact Authorization header the gateway will use.
func observeEngine(ctx context.Context, kind string, u *url.URL, key string, client *http.Client) engineObservation {
	v := engineObservation{Engine: engines.Name(kind), Models: []string{}, ObservedAt: time.Now().UTC()}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if key == config.UnauthenticatedEngineKey {
		key = ""
	}
	adapter, err := engines.New(kind, u, key, client)
	if err != nil {
		v.Error = "unsupported engine"
		return v
	}
	models, capabilities, err := engines.Discover(ctx, adapter)
	v.Capabilities = capabilities
	if err != nil {
		if capabilities.Health {
			v.Error = "model discovery failed; check API compatibility and credentials"
		} else {
			v.Error = "health probe failed; check server, port, TLS and credentials"
		}
		return v
	}
	v.Models = models
	v.Ready = true
	if metrics, err := adapter.Metrics(ctx); err == nil {
		v.Metrics = metrics
		v.Capabilities.Observe(metrics)
	}
	v.ObservedAt = time.Now().UTC()
	return v
}

func (a *Admin) engineManagement(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	ps,err:=a.Store.EngineProviders(r.Context())
	if err!=nil {http.Error(w,"engine catalog unavailable",503);return}
	nodes,err:=engineInventory(r.Context())
	v:=engineManagementView{Engines:[]engineRegistration{},Nodes:[]infrastructure.NodeRecord{},Kinds:engines.Registry(),InventoryAvailable:err==nil}
	for _,n:=range nodes {if eligibleEngineNode(n) {v.Nodes=append(v.Nodes,n)}}
	for _,p:=range ps {
		_,current:=currentEngine(p,v.Nodes)
		_,shadowed:=a.Config.Providers[p.Name]
		v.Engines=append(v.Engines,engineRegistration{EngineProvider:p,NodeCurrent:current,Shadowed:shadowed})
	}
	respond(w,v)
}

func engineSlot(w http.ResponseWriter) bool {
	select {case engineProbeSlots<-struct{}{}:return true;default:http.Error(w,"engine probes busy; retry shortly",409);return false}
}

// Reject newly onboarded direct providers on dedicated Fleet origins. Existing
// catalog entries and discovery remain unchanged. Unlike a UI-only check, this
// also protects callers of the onboarding API and unregistered profiles.
func checkDirectEngineOrigin(w http.ResponseWriter, r *http.Request, target *url.URL) bool {
	var profiles infrastructure.DeploymentView
	var replicas []infrastructure.ReplicaView
	if deploymentRead(r.Context(), "/deployment-profiles", &profiles) != nil ||
		deploymentRead(r.Context(), "/replicas", &replicas) != nil ||
		profiles.Profiles == nil || replicas == nil {
		http.Error(w, "Fleet inventory unavailable; cannot verify dedicated engine origin", 503)
		return false
	}
	conflicts := func(origin string) bool {
		u, err := infrastructure.Origin(origin)
		return err != nil || infrastructure.SameEndpoint(target, u)
	}
	for _, p := range profiles.Profiles {
		if conflicts(p.Origin) {
			http.Error(w, "engine origin reserved by a deployment profile; use a managed pool", 409)
			return false
		}
	}
	for _, v := range replicas {
		if conflicts(v.Origin) {
			http.Error(w, "engine origin belongs to Fleet; use a managed pool", 409)
			return false
		}
	}
	return true
}

func (a *Admin) engineOnboard(w http.ResponseWriter,r *http.Request) {
	var d engineDraft
	if !readEngineRequest(w,r,&d) {return}
	if !providerName.MatchString(d.Name) {http.Error(w,"invalid provider name",400);return}
	save:=r.Method==http.MethodPut
	if save && chi.URLParam(r,"name")!=d.Name {http.Error(w,"provider name mismatch",400);return}
	if _,ok:=a.Config.Providers[d.Name];ok {http.Error(w,"provider name is operator-owned",409);return}
	action:="test"
	if save {action="register"}
	if !a.audit(w,r,"infrastructure.engine."+action,d.Name) {return}
	if !engineSlot(w) {return}
	defer func(){<-engineProbeSlots}()
	nodes,err:=engineInventory(r.Context())
	if err!=nil {http.Error(w,"infrastructure inventory unavailable",503);return}
	p,u,err:=draftEngine(d,nodes)
	if err!=nil {http.Error(w,err.Error(),400);return}
	if !checkDirectEngineOrigin(w, r, u) { return }
	observation:=observeEngine(r.Context(),p.Kind,u,d.Key,infrastructure.Client(4*time.Second))
	if !save {respond(w,observation);return}
	if !observation.Ready {http.Error(w,observation.Error,409);return}
	// Revalidate node identity after network I/O, not just when the form opened.
	nodes,err=engineInventory(r.Context())
	if _,ok:=currentEngine(p,nodes);err!=nil || !ok {http.Error(w,"node changed during engine verification; retry",409);return}
	if !checkDirectEngineOrigin(w, r, u) { return }
	if err:=a.Store.CreateEngineProvider(r.Context(),p,d.Key);errors.Is(err,store.ErrInUse) {
		http.Error(w,"provider name or registered engine endpoint already exists",409);return
	} else if err!=nil {http.Error(w,"engine registration failed",503);return}
	respond(w,observation)
}

func (a *Admin) loadEngine(w http.ResponseWriter,r *http.Request,name string) (store.EngineProvider,*url.URL,string,bool) {
	if !providerName.MatchString(name) {http.Error(w,"invalid engine name",400);return store.EngineProvider{},nil,"",false}
	if _,ok:=a.Config.Providers[name];ok {http.Error(w,"operator provider shadows this registration",409);return store.EngineProvider{},nil,"",false}
	p,key,err:=a.Store.EngineProviderCredential(r.Context(),name)
	if errors.Is(err,store.ErrNotFound) {http.Error(w,"registered engine not found",404);return p,nil,"",false}
	if err!=nil {http.Error(w,"engine catalog unavailable",503);return p,nil,"",false}
	if key=="" {http.Error(w,"engine credential not configured",409);return p,nil,"",false}
	nodes,err:=engineInventory(r.Context())
	if err!=nil {http.Error(w,"infrastructure inventory unavailable",503);return p,nil,"",false}
	u,ok:=currentEngine(p,nodes)
	if !ok {http.Error(w,"registered node identity or address changed; verify and register a new provider",409);return p,nil,"",false}
	return p,u,key,true
}

func (a *Admin) engineDiscover(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	name:=chi.URLParam(r,"name")
	if !providerName.MatchString(name) {http.Error(w,"invalid engine name",400);return}
	if !a.audit(w,r,"infrastructure.engine.discover",name) {return}
	if !engineSlot(w) {return}
	defer func(){<-engineProbeSlots}()
	p,u,key,ok:=a.loadEngine(w,r,name)
	if !ok {return}
	respond(w,observeEngine(r.Context(),p.Kind,u,key,infrastructure.Client(4*time.Second)))
}

type engineAliasDraft struct {
	Alias string `json:"alias"`
	Model config.Model `json:"model"`
}

func (a *Admin) engineImportAlias(w http.ResponseWriter,r *http.Request) {
	var d engineAliasDraft
	if !readEngineRequest(w,r,&d) {return}
	name:=chi.URLParam(r,"name")
	if !providerName.MatchString(name) || len(d.Alias)<1 || len(d.Alias)>120 || strings.TrimSpace(d.Alias)!=d.Alias ||
		strings.ContainsAny(d.Alias,"/\\\r\n\x00") || d.Model.Provider!=name || len(d.Model.Model)>512 {
		http.Error(w,"invalid alias or engine",400);return
	}
	if _,ok:=a.Config.Models[d.Alias];ok {http.Error(w,"alias belongs to operator config",409);return}
	if !a.audit(w,r,"infrastructure.engine.import_alias",d.Alias) {return}
	if !engineSlot(w) {return}
	defer func(){<-engineProbeSlots}()
	p,u,key,ok:=a.loadEngine(w,r,name)
	if !ok {return}
	if config.ValidateModel(d.Alias,d.Model,map[string]config.Provider{name:{Type:"openai",BaseURL:p.BaseURL}})!=nil {
		http.Error(w,"invalid model limits or pricing",400);return
	}
	obs:=observeEngine(r.Context(),p.Kind,u,key,infrastructure.Client(4*time.Second))
	found:=false
	for _,id:=range obs.Models {if id==d.Model.Model {found=true;break}}
	if !obs.Ready || !found {http.Error(w,"model is not currently advertised by this engine",409);return}
	nodes,err:=engineInventory(r.Context())
	if _,ok:=currentEngine(p,nodes);err!=nil || !ok {http.Error(w,"node changed during discovery; retry",409);return}
	if !checkDirectEngineOrigin(w, r, u) { return }
	if err:=a.Store.AddDiscoveredModel(r.Context(),d.Alias,d.Model,p);errors.Is(err,store.ErrInUse) {
		http.Error(w,"alias already exists or provider changed; refresh",409);return
	} else if err!=nil {http.Error(w,"model import failed",503);return}
	respond(w,d.Model)
}
