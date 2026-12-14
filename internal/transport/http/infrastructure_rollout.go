package httptransport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
)
func infrastructureRollouts(w http.ResponseWriter,r *http.Request) {infrastructureControlProxy(w,r,"/rollouts")}
func (a *Admin) infrastructureRolloutAction(w http.ResponseWriter,r *http.Request) {
	id,action:=chi.URLParam(r,"id"),chi.URLParam(r,"action")
	var d infrastructure.RolloutDraft
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&d)!=nil || !infrastructure.ValidRolloutAction(id,action,d) {
		http.Error(w,"invalid rollout action or acknowledgement",400);return
	}
	var replicas []infrastructure.ReplicaView
	if deploymentRead(r.Context(),"/replicas",&replicas)!=nil || replicas==nil || len(replicas)>64 {http.Error(w,"replica inventory unavailable",503);return}
	for _,v:=range replicas {
		if v.ID!=id || !v.ManagedProfile {continue}
		if action!="rollback" && !a.exclusiveFleetOrigin(w,r,v.Origin) {return}
		if !a.audit(w,r,"infrastructure.rollout."+action,id) {return}
		body,err:=json.Marshal(infrastructure.RolloutRequest{Draft:d,ExpectedOrigin:v.Origin})
		if err!=nil {http.Error(w,"invalid rollout request",400);return}
		infrastructureProxy(w,r,"/rollouts/"+id+"/"+action,bytes.NewReader(body),5*time.Second)
		return
	}
	http.Error(w,"registered deployment profile not found",404)
}
