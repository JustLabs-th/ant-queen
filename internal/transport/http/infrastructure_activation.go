package httptransport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
)

func infrastructureActivation(w http.ResponseWriter,r *http.Request) {
	// Management-only, sanitized controller view; older controllers fail closed.
	infrastructureControlProxy(w,r,"/activation")
}

func (a *Admin) infrastructureActivationAction(w http.ResponseWriter,r *http.Request) {
	id,action:=chi.URLParam(r,"id"),chi.URLParam(r,"action")
	var d infrastructure.ActivationDraft
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&d)!=nil || !infrastructure.ValidActivationAction(id,action,d) {
		http.Error(w,"invalid activation action or acknowledgement",400);return
	}
	var replicas []infrastructure.ReplicaView
	if deploymentRead(r.Context(),"/replicas",&replicas)!=nil || replicas==nil || len(replicas)>64 {
		http.Error(w,"replica inventory unavailable",503);return
	}
	for _,v:=range replicas {
		if v.ID!=id || !v.ManagedProfile {continue}
		// Cancel and rollback of an active replica only disable/control Queen
		// admission; no engine command. Other actions recheck dedicated origin,
		// including activation after verification and rollback before routing.
		if action!="cancel" && !(action=="rollback" && v.State=="active") && !a.exclusiveFleetOrigin(w,r,v.Origin) {return}
		if !a.audit(w,r,"infrastructure.activation."+action,id) {return}
		body,err:=json.Marshal(infrastructure.ActivationRequest{Draft:d,ExpectedOrigin:v.Origin})
		if err!=nil {http.Error(w,"invalid activation request",400);return}
		infrastructureProxy(w,r,"/activation/"+id+"/"+action,bytes.NewReader(body),5*time.Second)
		return
	}
	http.Error(w,"registered deployment profile not found",404)
}
