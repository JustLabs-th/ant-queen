package httptransport

import (
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
)

func infrastructureOperations(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.OperationsView{Incidents:[]infrastructure.Incident{},Pools:[]infrastructure.PoolOperations{},ServiceOperations:[]infrastructure.Operation{}})
		return
	}
	infrastructureControlProxy(w,r,"/operations")
}

func infrastructureServiceOperation(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	if !infrastructure.ValidIncidentID(id) {http.Error(w,"invalid operation ID",400);return}
	infrastructureControlProxy(w,r,"/operations/"+id)
}

// Settling never sends a command to a machine: it reads the machine again, or records
// that an owner checked it.
func (a *Admin) infrastructureServiceOperationSettle(w http.ResponseWriter,r *http.Request) {
	id,action:=chi.URLParam(r,"id"),chi.URLParam(r,"action")
	if !infrastructure.ValidOperationAction(id,action) || r.ContentLength!=0 || len(r.TransferEncoding)!=0 {
		http.Error(w,"invalid operation request",400);return
	}
	if !a.audit(w,r,"infrastructure.operation."+action,id) {return}
	infrastructureControlProxy(w,r,"/operations/"+id+"/"+action)
}

func (a *Admin) infrastructureIncidentAcknowledge(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	if !infrastructure.ValidIncidentID(id) || r.ContentLength!=0 || len(r.TransferEncoding)!=0 {
		http.Error(w,"invalid incident acknowledgement",400);return
	}
	if !a.audit(w,r,"infrastructure.incident.acknowledge",id) {return}
	infrastructureControlProxy(w,r,"/incidents/"+id+"/acknowledge")
}
