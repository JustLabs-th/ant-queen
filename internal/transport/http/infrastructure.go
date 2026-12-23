package httptransport

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/identity"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/infrastructure/engines"
)

// The collector is optional and only this admin read endpoint can reach it. Neither clients nor
// inference requests can choose a target URL. Do not forward browser headers, cookies or credentials.
func infrastructureHandler() http.HandlerFunc {
	origin := os.Getenv("QUEEN_INFRASTRUCTURE_URL")
	token := os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	client := infrastructure.Client(5*time.Second)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if origin == "" {
			respond(w, infrastructure.Snapshot{Enabled:false, Nodes:[]infrastructure.Sample{}})
			return
		}
		u, err := infrastructure.Origin(origin)
		if err != nil || len(token) < 32 {
			http.Error(w, "infrastructure collector configuration invalid", http.StatusServiceUnavailable)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String()+"/nodes", nil)
		if err != nil {
			http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
			return
		}
		var snapshot infrastructure.Snapshot
		d := json.NewDecoder(io.LimitReader(res.Body, 1<<20))
		if err := d.Decode(&snapshot); err != nil {
			http.Error(w, "invalid infrastructure response", http.StatusBadGateway)
			return
		}
		respond(w, snapshot)
	}
}

// Admin/Owner read replica state; only Owner may change admissions or run an
// operator-configured lifecycle script. The router applies auth and CSRF.
func infrastructureReplicas() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("QUEEN_INFRASTRUCTURE_URL") == "" {
			respond(w, []infrastructure.ReplicaView{})
			return
		}
		infrastructureControlProxy(w, r, "/replicas")
	}
}

func infrastructureEngines() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("QUEEN_INFRASTRUCTURE_URL") == "" {
			respond(w, []engines.Descriptor{})
			return
		}
		infrastructureControlProxy(w, r, "/engines")
	}
}

func (a *Admin) infrastructureAction(w http.ResponseWriter, r *http.Request) {
	id, action := chi.URLParam(r, "id"), chi.URLParam(r, "action")
	if !infrastructure.ValidReplicaAction(id, action) {
		http.Error(w, "invalid replica action", http.StatusBadRequest)
		return
	}
	var request infrastructure.ReplicaRequest
	if r.ContentLength != 0 && infrastructure.DecodeNodeJSON(http.MaxBytesReader(w, r.Body, 4096), &request) != nil {
		http.Error(w, "invalid replica request", http.StatusBadRequest)
		return
	}
	if !a.audit(w, r, "infrastructure."+action, id) {
		return
	}
	// New controllers expose the dedicated origin. Reject known direct
	// provider bypasses before lifecycle commands. Existing older controllers
	// retain the legacy behavior for their operator-owned static replicas.
	if action=="start" || action=="stop" || action=="restart" {
		if !a.checkReplicaLifecycle(w,r,id) { return }
	}
	body, err := json.Marshal(request)
	if err != nil {
		http.Error(w, "invalid replica request", http.StatusBadRequest)
		return
	}
	infrastructureProxy(w, r, "/replicas/"+id+"/"+action, bytes.NewReader(body), 5*time.Second)
}

func infrastructureControlProxy(w http.ResponseWriter, r *http.Request, route string) {
	infrastructureProxy(w, r, route, nil, 5*time.Second)
}

func infrastructureProxy(w http.ResponseWriter, r *http.Request, route string, body io.Reader, timeout time.Duration) {
	w.Header().Set("Cache-Control", "no-store")
	u, err := infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	token := os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	if err != nil || len(token) < 32 {
		http.Error(w, "infrastructure collector configuration invalid", http.StatusServiceUnavailable)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String()+route, body)
	if err != nil {
		http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil { req.Header.Set("Content-Type","application/json") }
	// From the gateway's own session, never from a browser header.
	if actor := identity.From(r.Context()).ID; actor != "" { req.Header.Set(infrastructure.ActorHeader, actor) }
	res, err := infrastructure.Client(timeout).Do(req)
	if err != nil {
		http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		http.Error(w, "invalid infrastructure response", http.StatusBadGateway)
		return
	}
	if res.StatusCode == 200 || res.StatusCode == 202 {
		if !json.Valid(b) {
			http.Error(w, "invalid infrastructure response", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(b)
		return
	}
	if res.StatusCode == 400 || res.StatusCode == 404 || res.StatusCode == 409 {
		http.Error(w, string(b), res.StatusCode)
		return
	}
	http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
}

var infrastructureID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func infrastructureAnalytics(w http.ResponseWriter, r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.AnalyticsView{Series:[]infrastructure.Series{},Alerts:[]infrastructure.Alert{},Benchmarks:[]infrastructure.Benchmark{}})
		return
	}
	infrastructureControlProxy(w,r,"/analytics")
}

func infrastructureHistory(w http.ResponseWriter, r *http.Request) {
	kind,id:=chi.URLParam(r,"kind"),chi.URLParam(r,"id")
	if (kind!="node" && kind!="replica") || !infrastructureID.MatchString(id) {
		http.Error(w,"invalid history series",400); return
	}
	infrastructureControlProxy(w,r,"/history/"+kind+"/"+id)
}

func (a *Admin) infrastructureBenchmark(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	if !infrastructureID.MatchString(id) { http.Error(w,"invalid replica",400); return }
	if !a.audit(w,r,"infrastructure.benchmark",id) { return }
	infrastructureControlProxy(w,r,"/benchmarks/"+id)
}

func infrastructureTopology(w http.ResponseWriter, r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL") == "" {
		respond(w, infrastructure.ClusterView{Nodes: []infrastructure.ClusterNode{}})
		return
	}
	infrastructureControlProxy(w, r, "/topology")
}

func (a *Admin) infrastructureNodeAction(w http.ResponseWriter, r *http.Request) {
	id, action := chi.URLParam(r, "id"), chi.URLParam(r, "action")
	if !infrastructure.ValidNodeAction(id, action) { http.Error(w, "invalid node action", 400); return }
	if !a.audit(w, r, "infrastructure.node."+action, id) { return }
	infrastructureControlProxy(w, r, "/nodes/"+id+"/"+action)
}

func infrastructureNodeRegistry(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.NodeRegistryView{Nodes:[]infrastructure.NodeRecord{}})
		return
	}
	infrastructureControlProxy(w,r,"/node-registry")
}

// Owner + existing CSRF middleware authorize all requests that perform active
// connection tests or change the registry. Forward only a bounded typed body.
func (a *Admin) infrastructureNodeRegistryWrite(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	var body any
	route,action:="/node-registry/test","test"
	if r.Method==http.MethodPost {
		d:=new(infrastructure.NodeDraft)
		if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),d)!=nil || !infrastructureID.MatchString(d.ID) {
			http.Error(w,"invalid node request",400);return
		}
		id=d.ID
		body=d
	} else {
		if !infrastructureID.MatchString(id) {http.Error(w,"invalid node ID",400);return}
		route="/node-registry/"+id
		switch r.Method {
		case http.MethodPut:
			d:=new(infrastructure.NodeDraft)
			if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),d)!=nil || d.ID!=id {http.Error(w,"invalid node request",400);return}
			body,action=d,"save"
		case http.MethodDelete:
			d:=new(infrastructure.NodeRevision)
			if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),d)!=nil {http.Error(w,"invalid node request",400);return}
			body,action=d,"delete"
		default: http.Error(w,"invalid node registry method",400);return
		}
	}
	if !a.audit(w,r,"infrastructure.registry."+action,id) {return}
	b,err:=json.Marshal(body)
	if err!=nil {http.Error(w,"invalid node request",400);return}
	infrastructureProxy(w,r,route,bytes.NewReader(b),20*time.Second)
}
