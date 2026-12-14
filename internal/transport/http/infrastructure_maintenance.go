package httptransport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
)

func infrastructureMaintenance(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.MaintenanceView{Candidates:[]infrastructure.MaintenanceCandidate{},Runs:[]infrastructure.MaintenanceRun{}})
		return
	}
	infrastructureControlProxy(w,r,"/maintenance")
}

func (a *Admin) infrastructureMaintenanceCreate(w http.ResponseWriter,r *http.Request) {
	var p infrastructure.MaintenancePlan
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&p)!=nil || infrastructure.ValidateMaintenancePlan(p)!=nil {
		http.Error(w,"invalid maintenance plan",400);return
	}
	if !a.audit(w,r,"infrastructure.maintenance.create","fleet") {return}
	b,err:=json.Marshal(p)
	if err!=nil {http.Error(w,"invalid maintenance plan",400);return}
	infrastructureProxy(w,r,"/maintenance",bytes.NewReader(b),5*time.Second)
}

func (a *Admin) infrastructureMaintenanceStep(w http.ResponseWriter,r *http.Request) {
	id,replica,action:=chi.URLParam(r,"id"),chi.URLParam(r,"replica"),chi.URLParam(r,"action")
	if !infrastructure.ValidIncidentID(id) || !infrastructureID.MatchString(replica) ||
		(action!="drain" && action!="restart") || r.ContentLength!=0 || len(r.TransferEncoding)!=0 {
		http.Error(w,"invalid maintenance step",400);return
	}
	if !a.audit(w,r,"infrastructure.maintenance."+action,id+"/"+replica) {return}
	// Unlike legacy actions, the new workflow requires a known dedicated origin.
	// Repeat the provider catalog check at restart, after the potentially long drain.
	var replicas []infrastructure.ReplicaView
	if deploymentRead(r.Context(),"/replicas",&replicas)!=nil {http.Error(w,"replica inventory unavailable",503);return}
	for _,v:=range replicas {
		if v.ID!=replica {continue}
		if !a.exclusiveFleetOrigin(w,r,v.Origin) {return}
		infrastructureControlProxy(w,r,"/maintenance/"+id+"/steps/"+replica+"/"+action)
		return
	}
	http.Error(w,"replica not found",404)
}

func (a *Admin) infrastructureMaintenanceCancel(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	if !infrastructure.ValidIncidentID(id) || r.ContentLength!=0 || len(r.TransferEncoding)!=0 {
		http.Error(w,"invalid maintenance cancellation",400);return
	}
	if !a.audit(w,r,"infrastructure.maintenance.cancel",id) {return}
	infrastructureControlProxy(w,r,"/maintenance/"+id+"/cancel")
}
