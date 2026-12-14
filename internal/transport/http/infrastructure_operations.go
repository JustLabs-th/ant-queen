package httptransport

import (
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
)

func infrastructureOperations(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.OperationsView{Incidents:[]infrastructure.Incident{},Pools:[]infrastructure.PoolOperations{}})
		return
	}
	infrastructureControlProxy(w,r,"/operations")
}

func (a *Admin) infrastructureIncidentAcknowledge(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	if !infrastructure.ValidIncidentID(id) || r.ContentLength!=0 || len(r.TransferEncoding)!=0 {
		http.Error(w,"invalid incident acknowledgement",400);return
	}
	if !a.audit(w,r,"infrastructure.incident.acknowledge",id) {return}
	infrastructureControlProxy(w,r,"/incidents/"+id+"/acknowledge")
}
