package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

func TestEngineManagementStore(t *testing.T) {
	f:=newFixture(t,nil)
	ctx:=context.Background()
	s:=f.rt.Store
	p:=store.EngineProvider{Name:"registered",Kind:"vllm",Node:"gpu",Fingerprint:"SHA256:fixture",BaseURL:"http://192.0.2.20:8000/v1"}
	if err:=s.CreateEngineProvider(ctx,p,"fixture-secret");err!=nil {t.Fatal(err)}
	if err:=s.CreateEngineProvider(ctx,p,"wrong-key");!errors.Is(err,store.ErrInUse) {t.Fatal("duplicate overwrote provider")}
	other:=p;other.Name="duplicate-origin"
	if err:=s.CreateEngineProvider(ctx,other,"key");!errors.Is(err,store.ErrInUse) {t.Fatal("duplicate origin accepted")}
	saved,key,err:=s.EngineProviderCredential(ctx,p.Name)
	if err!=nil || key!="fixture-secret" || saved.Fingerprint!=p.Fingerprint {t.Fatalf("cannot resolve engine: %v",err)}
	var sealed []byte
	if err:=s.DB.QueryRow(ctx,`SELECT api_key_sealed FROM providers WHERE name=$1`,p.Name).Scan(&sealed);err!=nil || strings.Contains(string(sealed),"fixture-secret") {t.Fatal("credential not encrypted")}
	if err:=s.PutUIProvider(ctx,p.Name,"openai","http://192.0.2.21:8000/v1",nil);!errors.Is(err,store.ErrInUse) {t.Fatal("engine retarget accepted")}
	m:=config.Model{Provider:p.Name,Model:"qwen",MaxInputTokens:4096,MaxOutputTokens:512}
	if err:=s.AddDiscoveredModel(ctx,"fast",m,saved);!errors.Is(err,store.ErrInUse) {t.Fatal("preexisting alias overwritten")}
	if err:=s.AddDiscoveredModel(ctx,"engine-alias",m,saved);err!=nil {t.Fatal(err)}
	if err:=s.DeleteUIProvider(ctx,p.Name);!errors.Is(err,store.ErrInUse) {t.Fatal("provider in use deleted")}
	newKey:="rotated-key"
	if err:=s.PutUIProvider(ctx,p.Name,"openai",p.BaseURL,&newKey);err!=nil {t.Fatal(err)}
	if err:=s.AddDiscoveredModel(ctx,"stale-alias",m,saved);!errors.Is(err,store.ErrInUse) {t.Fatal("stale provider version accepted")}
	if err:=s.DeleteModel(ctx,"engine-alias");err!=nil {t.Fatal(err)}
	if err:=s.DeleteUIProvider(ctx,p.Name);err!=nil {t.Fatal(err)}
}

func TestRegisteredUnauthenticatedEngineInference(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected engine request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chat_local","choices":[{"message":{"role":"assistant","content":"local answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`))
	}))
	defer engine.Close()
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store
	engineProvider := store.EngineProvider{Name: "local-engine", Kind: "openai", Node: "gpu", BaseURL: engine.URL + "/v1"}
	if err := s.CreateEngineProvider(ctx, engineProvider, config.UnauthenticatedEngineKey); err != nil {
		t.Fatal(err)
	}
	saved, _, err := s.EngineProviderCredential(ctx, engineProvider.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddDiscoveredModel(ctx, "local-model", config.Model{
		Provider: engineProvider.Name, Model: "upstream-model", MaxInputTokens: 4096, MaxOutputTokens: 512,
	}, saved); err != nil {
		t.Fatal(err)
	}
	_, key, err := s.CreateKey(ctx, store.Key{Name: "local-client", Models: []string{"local-model"}, RPM: 10, Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ := f.call("POST", "/v1/chat/completions", key, chat("local-model", false), false)
	if status != http.StatusOK || !strings.Contains(string(body), "local answer") {
		t.Fatalf("inference returned %d: %s", status, body)
	}
}

func TestEngineManagementWizardAPI(t *testing.T) {
	// Serve only on a local non-loopback interface, satisfying production address
	// validation without external network or inference.
	var bind string
	addrs,_:=net.InterfaceAddrs()
	for _,a:=range addrs {
		p,err:=netip.ParsePrefix(a.String())
		if err==nil && p.Addr().Is4() && p.Addr().IsPrivate() && !p.Addr().IsLoopback() {bind=p.Addr().String();break}
	}
	if bind=="" {t.Skip("no private local IPv4 interface for engine fixture")}
	listener,err:=net.Listen("tcp",net.JoinHostPort(bind,"0"))
	if err!=nil {t.Fatal(err)}
	defer listener.Close()
	var modelRequests atomic.Int32
	engine:=httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer fixture-secret" || r.Method!="GET" {t.Error("unexpected upstream request");http.Error(w,"unauthorized",401);return}
		switch r.URL.Path {
		case "/health": w.WriteHeader(200)
		case "/v1/models": modelRequests.Add(1);_,_=w.Write([]byte(`{"data":[{"id":"qwen/coder"}]}`))
		case "/metrics": _,_=w.Write([]byte("vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"))
		default:http.NotFound(w,r);t.Error("unexpected engine path")
		}
	}))
	engine.Listener.Close()
	engine.Listener=listener
	engine.Start()
	defer engine.Close()
	port:=listener.Addr().(*net.TCPAddr).Port
	var changed, reserved atomic.Bool
	token:=strings.Repeat("t",32)
	controller:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Method != "GET" || r.Header.Get("Authorization")!="Bearer "+token {t.Error("unexpected inventory request");http.Error(w,"unauthorized",401);return}
		switch r.URL.Path {
		case "/node-registry":
			fp:="SHA256:original"
			if changed.Load(){fp="SHA256:changed"}
			_ = json.NewEncoder(w).Encode(infrastructure.NodeRegistryView{Enabled:true,Nodes:[]infrastructure.NodeRecord{{NodeDraft:infrastructure.NodeDraft{ID:"gpu",Host:bind,Fingerprint:fp},Source:"registry"}}})
		case "/deployment-profiles":
			v:=infrastructure.DeploymentView{Enabled:true,Profiles:[]infrastructure.DeploymentProfileView{}}
			if reserved.Load() {
				v.Profiles=append(v.Profiles,infrastructure.DeploymentProfileView{ID:"reserved",Origin:fmt.Sprintf("http://%s",net.JoinHostPort(bind,fmt.Sprint(port)))})
			}
			_ = json.NewEncoder(w).Encode(v)
		case "/replicas":
			_ = json.NewEncoder(w).Encode([]infrastructure.ReplicaView{})
		default:
			t.Error("unexpected inventory path")
			http.NotFound(w,r)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
	f:=newFixture(t,nil)
	path:="/admin/api/infrastructure/engine-providers"
	draft:=fmt.Sprintf(`{"name":"test-engine","node":"gpu","engine":"vllm","scheme":"http","port":%d,"api_key":"fixture-secret"}`,port)
	call:=func(method,url,body string,want int) []byte {
		t.Helper()
		status,b,_:=f.call(method,url,"",body,true)
		if status!=want {t.Fatalf("%s %s = %d want %d: %s",method,url,status,want,b)}
		if strings.Contains(string(b),"fixture-secret") {t.Fatal("credential returned")}
		return b
	}
	reserved.Store(true)
	call("POST",path+"/test",draft,409)
	call("PUT",path+"/test-engine",draft,409)
	if modelRequests.Load()!=0 { t.Fatal("reserved Fleet endpoint received a direct model probe") }
	reserved.Store(false)
	call("POST",path+"/test",draft,200)
	if p,err:=f.rt.Store.EngineProviders(context.Background());err!=nil || len(p)!=0 {t.Fatal("test persisted provider")}
	call("PUT",path+"/test-engine",draft,200)
	call("PUT",path+"/test-engine",draft,409)
	call("GET",path,"",200)
	call("POST",path+"/test-engine/discover","",200)
	alias:=`{"alias":"local-coder","model":{"provider":"test-engine","model":"qwen/coder","max_input_tokens":4096,"max_output_tokens":512,"input_usd_per_million":0,"output_usd_per_million":0}}`
	call("POST",path+"/test-engine/aliases",strings.Replace(alias,"qwen/coder","not-present",1),409)
	call("POST",path+"/test-engine/aliases",alias,200)
	call("POST",path+"/test-engine/aliases",alias,409)
	status,b,_:=f.call("GET","/admin/api/models","","",true)
	if status!=200 || !strings.Contains(string(b),"local-coder") || strings.Contains(string(b),"fixture-secret"){t.Fatal("alias not in Queen catalog")}
	call("DELETE","/admin/api/providers/test-engine","",409)
	changed.Store(true)
	prev:=modelRequests.Load()
	call("POST",path+"/test-engine/discover","",409)
	if modelRequests.Load()!=prev {t.Fatal("changed node received a credential")}
}
