package infrastructure

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

// ActorHeader names the console user behind a request, for the operation journal. The
// gateway sets it from its own session; it grants nothing.
const ActorHeader = "X-Queen-Actor"

func actor(r *http.Request) string {
	if id := r.Header.Get(ActorHeader); reportToken.MatchString(id) {
		return id
	}
	return ""
}

// Handler exposes distinct management and inference credentials. No management
// credential is accepted for inference, and vice versa.
func Handler(c *Collector, f *Fleet, managementToken, routingToken string, analytics ...*Analytics) http.Handler {
	a, _ := NewAnalytics(Config{})
	if len(analytics)>0 && analytics[0]!=nil { a=analytics[0] }
	mux := http.NewServeMux()
	authorize := func(token string, h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if len(token) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		}
	}
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /placement-inventory", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, PlacementInventorySnapshot(c,f))
	}))
	mux.HandleFunc("GET /model-inventory", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, f.ModelInventory())
	}))
	mux.HandleFunc("GET /readiness", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, a.ProductionReadiness(c,f))
	}))
	mux.HandleFunc("GET /nodes", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, c.Snapshot())
	}))
	mux.HandleFunc("GET /capabilities", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, Capabilities(c, f, time.Now().UTC()))
	}))
	mux.HandleFunc("GET /node-registry", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, c.Registry.View())
	}))
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if err := DecodeNodeJSON(http.MaxBytesReader(w, r.Body, 8192), v); err != nil {
			http.Error(w, "invalid node request", 400)
			return false
		}
		return true
	}
	mux.HandleFunc("POST /node-registry/test", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var d NodeDraft
		if !read(w, r, &d) { return }
		if !c.Registry.enabled() { http.Error(w, "node registry is disabled", 409); return }
		v, err := c.Registry.Test(r.Context(), d)
		if err != nil { http.Error(w, err.Error(), 409); return }
		writeJSON(w, v)
	}))
	mux.HandleFunc("PUT /node-registry/{id}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var d NodeDraft
		if !read(w, r, &d) { return }
		if d.ID != r.PathValue("id") || !nodeID.MatchString(d.ID) { http.Error(w, "invalid node ID", 400); return }
		if !c.Registry.enabled() { http.Error(w, "node registry is disabled", 409); return }
		v, err := c.Registry.Save(r.Context(), d)
		if err != nil { http.Error(w, err.Error(), 409); return }
		writeJSON(w, v)
	}))
	mux.HandleFunc("DELETE /node-registry/{id}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var d NodeRevision
		if !read(w, r, &d) { return }
		id := r.PathValue("id")
		if !nodeID.MatchString(id) { http.Error(w, "invalid node ID", 400); return }
		if !c.Registry.enabled() { http.Error(w, "node registry is disabled", 409); return }
		if err := c.Registry.Delete(id,d.Revision); err != nil { http.Error(w, err.Error(), 409); return }
		writeJSON(w, map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("GET /engines", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, engines.Registry())
	}))
	mux.HandleFunc("GET /topology", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		v := f.Topology()
		for _, n := range c.Registry.View().Nodes {
			if n.Source != "registry" { continue }
			group := n.Cluster
			if group == "" { group = "default" }
			v.Nodes = append(v.Nodes, ClusterNode{ID:n.ID, Cluster:group, State:"monitoring", Replicas:[]string{}, Pools:[]string{}})
		}
		writeJSON(w, v)
	}))
	mux.HandleFunc("POST /nodes/{id}/{action}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		status, err := f.NodeAction(r.PathValue("id"), r.PathValue("action"))
		if err != nil { http.Error(w, err.Error(), status); return }
		writeJSON(w, map[string]bool{"accepted":true})
	}))
	for _,route:=range []string{"preview","register"} {
		mux.HandleFunc("POST /deployment-wizard/"+route, authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
			var req DeploymentWizardRequest
			if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,32<<10),&req)!=nil {http.Error(w,"invalid deployment wizard request",400);return}
			review,status,err:=ReviewDeployment(c,f,req,route=="register")
			if err!=nil {http.Error(w,err.Error(),status);return}
			writeJSON(w,review)
		}))
	}
	mux.HandleFunc("GET /deployment-profiles", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, f.Deployments())
	}))
	for _, method := range []string{"PUT","DELETE"} {
		mux.HandleFunc(method+" /deployment-profiles/{id}", authorize(managementToken, func(w http.ResponseWriter,r *http.Request) {
			// No browser-supplied deployment config or payload is accepted.
			if r.ContentLength != 0 || len(r.TransferEncoding)!=0 { http.Error(w,"deployment request must have no body",400);return }
			status,err:=f.SetDeployment(r.PathValue("id"),r.Method=="PUT")
			if err!=nil { http.Error(w,err.Error(),status);return }
			writeJSON(w,map[string]bool{"accepted":true})
		}))
	}
	mux.HandleFunc("GET /routing", authorize(managementToken,func(w http.ResponseWriter,_ *http.Request) {
		writeJSON(w,f.RoutingOverview())
	}))
	mux.HandleFunc("GET /routing/{pool}/preview", authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		model,mode:=r.URL.Query().Get("model"),r.URL.Query().Get("stream")
		if !nodeID.MatchString(r.PathValue("pool")) || len(model)==0 || len(model)>512 || (mode!="true" && mode!="false") {
			http.Error(w,"invalid routing preview",400);return
		}
		d,ok:=f.PreviewRouting(r.PathValue("pool"),model,mode=="true")
		if !ok {http.Error(w,"pool not found",404);return}
		writeJSON(w,d)
	}))
	mux.HandleFunc("PUT /routing/{pool}", authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		var update RoutingPolicyUpdate
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&update)!=nil {http.Error(w,"invalid routing policy",400);return}
		status,err:=f.SetRoutingPolicy(r.PathValue("pool"),update)
		if err!=nil {http.Error(w,err.Error(),status);return}
		writeJSON(w,map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("GET /configuration", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, f.ConfigurationView())
	}))
	mux.HandleFunc("GET /configuration/versions/{revision}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		revision := r.PathValue("revision")
		if !ValidConfigurationRevision(revision) { http.Error(w,"invalid configuration revision",400); return }
		s,ok:=f.ConfigurationVersion(revision)
		if !ok { http.Error(w,"configuration version not retained",404); return }
		writeJSON(w,s)
	}))
	mux.HandleFunc("POST /configuration/preview", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var d ConfigurationDraft
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,ConfigurationMaxBody),&d)!=nil || !ValidConfigurationRevision(d.Revision) { http.Error(w,"invalid configuration draft",400); return }
		p,status,err:=f.PreviewConfiguration(d)
		if err!=nil { http.Error(w,err.Error(),status); return }
		writeJSON(w,p)
	}))
	mux.HandleFunc("PUT /configuration", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var d ConfigurationApply
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,ConfigurationMaxBody),&d)!=nil || !ValidConfigurationRevision(d.Revision) || !ValidConfigurationRevision(d.Review) { http.Error(w,"invalid configuration apply",400); return }
		status,err:=f.ApplyConfiguration(d)
		if err!=nil { http.Error(w,err.Error(),status); return }
		writeJSON(w,map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("POST /configuration/rollback", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var d ConfigurationRollback
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,4096),&d)!=nil || !ValidConfigurationRevision(d.Revision) || !ValidConfigurationRevision(d.TargetRevision) || !ValidConfigurationRevision(d.Review) { http.Error(w,"invalid configuration rollback",400); return }
		status,err:=f.RollbackConfiguration(d)
		if err!=nil { http.Error(w,err.Error(),status); return }
		writeJSON(w,map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("GET /scheduling",authorize(managementToken,func(w http.ResponseWriter,_ *http.Request){writeJSON(w,f.SchedulingView())}))
 mux.HandleFunc("PUT /scheduling/{pool}",authorize(managementToken,func(w http.ResponseWriter,r *http.Request){
  var u SchedulingUpdate
  if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&u)!=nil{http.Error(w,"invalid scheduling update",400);return}
  status,err:=f.UpdateScheduling(r.PathValue("pool"),u);if err!=nil{http.Error(w,err.Error(),status);return}
  writeJSON(w,map[string]bool{"accepted":true})
 }))
 mux.HandleFunc("POST /scheduling/{pool}/qualification",authorize(managementToken,func(w http.ResponseWriter,r *http.Request){
  var req QualificationRequest
  if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,4096),&req)!=nil{http.Error(w,"invalid qualification request",400);return}
  status,err:=f.StartQualification(r.PathValue("pool"),req)
  if err!=nil{http.Error(w,err.Error(),status);return}
  w.Header().Set("Content-Type","application/json");w.WriteHeader(status)
  _=json.NewEncoder(w).Encode(map[string]bool{"accepted":true})
 }))
 mux.HandleFunc("GET /warm-standby",authorize(managementToken,func(w http.ResponseWriter,_ *http.Request){writeJSON(w,f.WarmStandbyView())}))
 mux.HandleFunc("GET /autoscaling",authorize(managementToken,func(w http.ResponseWriter,_ *http.Request) {
		writeJSON(w,f.ScalingView())
	}))
	mux.HandleFunc("POST /autoscaling/{pool}/{action}",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		var req ScalingRequest
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,65536),&req)!=nil {http.Error(w,"invalid scaling request",400);return}
		v,status,err:=f.ScalingAction(r.PathValue("pool"),r.PathValue("action"),req)
		if err!=nil {http.Error(w,err.Error(),status);return}
		writeJSON(w,v)
	}))
	mux.HandleFunc("GET /rollouts",authorize(managementToken,func(w http.ResponseWriter,_ *http.Request) {
		writeJSON(w,f.RolloutView())
	}))
	mux.HandleFunc("POST /rollouts/{id}/{action}",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		var d RolloutRequest
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&d)!=nil {http.Error(w,"invalid rollout request",400);return}
		v,status,err:=f.RolloutAction(r.PathValue("id"),r.PathValue("action"),d)
		if err!=nil {http.Error(w,err.Error(),status);return}
		writeJSON(w,v)
	}))
	mux.HandleFunc("GET /activation", authorize(managementToken,func(w http.ResponseWriter,_ *http.Request) {
		writeJSON(w,f.ActivationView())
	}))
	mux.HandleFunc("POST /activation/{id}/{action}",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		var req ActivationRequest
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&req)!=nil {http.Error(w,"invalid activation request",400);return}
		req.Actor=actor(r)
		target,status,err:=f.ActivationAction(r.PathValue("id"),r.PathValue("action"),req)
		if err!=nil {http.Error(w,err.Error(),status);return}
		writeJSON(w,target)
	}))
	mux.HandleFunc("GET /replicas", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, f.Views())
	}))
	mux.HandleFunc("POST /replicas/{id}/{action}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		var request ReplicaRequest
		if r.ContentLength != 0 && !read(w, r, &request) { return }
		request.Actor = actor(r)
		operation, status, err := f.Request(r.PathValue("id"), r.PathValue("action"), request)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(ReplicaResponse{Accepted: true, OperationID: operation})
	}))
	mux.HandleFunc("GET /operations/{id}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		op, ok := f.Operation(r.PathValue("id"))
		if !ok { http.Error(w, "operation not found", 404); return }
		writeJSON(w, op)
	}))
	mux.HandleFunc("POST /operations/{id}/{action}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		status, err := f.SettleOperation(r.PathValue("id"), r.PathValue("action"))
		if err != nil { http.Error(w, err.Error(), status); return }
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(ReplicaResponse{Accepted: true, OperationID: r.PathValue("id")})
	}))
	mux.HandleFunc("GET /maintenance",authorize(managementToken,func(w http.ResponseWriter,_ *http.Request) {
		writeJSON(w,f.MaintenanceView())
	}))
	mux.HandleFunc("POST /maintenance",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		var p MaintenancePlan
		if DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&p)!=nil || ValidateMaintenancePlan(p)!=nil {http.Error(w,"invalid maintenance plan",400);return}
		if f==nil {http.Error(w,"maintenance disabled",409);return}
		v,status,err:=f.CreateMaintenance(p)
		if err!=nil {http.Error(w,err.Error(),status);return}
		writeJSON(w,v)
	}))
	mux.HandleFunc("POST /maintenance/{id}/steps/{replica}/{action}",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		if r.ContentLength!=0 || len(r.TransferEncoding)!=0 {http.Error(w,"maintenance step must have no body",400);return}
		if f==nil {http.Error(w,"maintenance disabled",409);return}
		status,err:=f.MaintenanceAction(r.PathValue("id"),r.PathValue("replica"),r.PathValue("action"),actor(r))
		if err!=nil {http.Error(w,err.Error(),status);return}
		w.Header().Set("Content-Type","application/json");w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("POST /maintenance/{id}/cancel",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		if r.ContentLength!=0 || len(r.TransferEncoding)!=0 {http.Error(w,"maintenance cancellation must have no body",400);return}
		if f==nil {http.Error(w,"maintenance disabled",409);return}
		status,err:=f.CancelMaintenance(r.PathValue("id"))
		if err!=nil {http.Error(w,err.Error(),status);return}
		w.Header().Set("Content-Type","application/json");w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("GET /operations",authorize(managementToken,func(w http.ResponseWriter,_ *http.Request) {
		writeJSON(w,a.OperationsView(f))
	}))
	mux.HandleFunc("POST /incidents/{id}/acknowledge",authorize(managementToken,func(w http.ResponseWriter,r *http.Request) {
		if r.ContentLength!=0 || len(r.TransferEncoding)!=0 {http.Error(w,"acknowledgement must have no body",400);return}
		status,err:=a.AcknowledgeIncident(r.PathValue("id"))
		if err!=nil {http.Error(w,err.Error(),status);return}
		writeJSON(w,map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("GET /analytics", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w,a.View())
	}))
	mux.HandleFunc("GET /history/{kind}/{id}", authorize(managementToken, func(w http.ResponseWriter,r *http.Request) {
		points,ok:=a.History(r.PathValue("kind"),r.PathValue("id"))
		if !ok { http.Error(w,"unknown history series",404); return }
		writeJSON(w,points)
	}))
	mux.HandleFunc("GET /capacity-benchmarks", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w,a.CapacityView(f))
	}))
	mux.HandleFunc("POST /capacity-benchmarks/{id}", authorize(managementToken, func(w http.ResponseWriter,r *http.Request) {
		var plan CapacityPlan
		id:=r.PathValue("id")
		if !nodeID.MatchString(id) || DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&plan)!=nil || ValidateCapacityPlan(plan)!=nil {
			http.Error(w,"invalid capacity benchmark plan",400);return
		}
		if err:=a.StartCapacityBenchmark(f,id,plan);err!=nil {http.Error(w,err.Error(),409);return}
		w.Header().Set("Content-Type","application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]bool{"accepted":true})
	}))
	mux.HandleFunc("POST /benchmarks/{id}", authorize(managementToken, func(w http.ResponseWriter,r *http.Request) {
		if err:=a.StartBenchmark(f,r.PathValue("id")); err!=nil { http.Error(w,err.Error(),409); return }
		w.Header().Set("Content-Type","application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]bool{"accepted":true})
	}))
	if routingToken != managementToken {
		mux.HandleFunc("GET /pools/{pool}/v1/models", authorize(routingToken,func(w http.ResponseWriter,r *http.Request) {
			ids,ok:=f.PoolModels(r.PathValue("pool"))
			if !ok { http.Error(w,"pool not found",404);return }
			data:=make([]map[string]string,0,len(ids))
			for _,id:=range ids { data=append(data,map[string]string{"id":id,"object":"model"}) }
			writeJSON(w,map[string]any{"object":"list","data":data})
		}))
		mux.HandleFunc("POST /pools/{pool}/v1/chat/completions", authorize(routingToken, func(w http.ResponseWriter, r *http.Request) {
			f.Route(w, r, r.PathValue("pool"))
		}))
	}
	return mux
}
