package httptransport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"ant-queen/internal/infrastructure"
)
func infrastructureScaling(w http.ResponseWriter,r *http.Request) {infrastructureControlProxy(w,r,"/autoscaling")}
func (a *Admin) infrastructureScalingAction(w http.ResponseWriter,r *http.Request) {
	pool,action:=chi.URLParam(r,"pool"),chi.URLParam(r,"action")
	var d infrastructure.ScalingDraft
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&d)!=nil || !infrastructure.ValidScalingAction(pool,action,d) {
		http.Error(w,"invalid scaling action or acknowledgement",400);return
	}
	req:=infrastructure.ScalingRequest{Draft:d}
	if action=="start" {
		var replicas []infrastructure.ReplicaView
		if deploymentRead(r.Context(),"/replicas",&replicas)!=nil || replicas==nil || len(replicas)>64 {
			http.Error(w,"replica inventory unavailable",503);return
		}
		req.Origins=map[string]string{}
		for _,v:=range replicas {
			if v.Pool!=pool {continue}
			if !a.exclusiveFleetOrigin(w,r,v.Origin) {return}
			req.Origins[v.ID]=v.Origin
		}
	}
	if !a.audit(w,r,"infrastructure.scaling."+action,pool) {return}
	b,err:=json.Marshal(req)
	if err!=nil {http.Error(w,"invalid scaling request",400);return}
	infrastructureProxy(w,r,"/autoscaling/"+pool+"/"+action,bytes.NewReader(b),5*time.Second)
}
