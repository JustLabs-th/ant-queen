package httptransport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/infrastructure"
)
func infrastructureRouting(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.RoutingView{Pools:[]infrastructure.PoolRoutingView{}})
		return
	}
	infrastructureControlProxy(w,r,"/routing")
}
func infrastructureRoutingPreview(w http.ResponseWriter,r *http.Request) {
	pool:=chi.URLParam(r,"pool")
	model,mode:=r.URL.Query().Get("model"),r.URL.Query().Get("stream")
	if !infrastructureID.MatchString(pool) || len(model)==0 || len(model)>512 || (mode!="true" && mode!="false") {
		http.Error(w,"invalid routing preview",400);return
	}
	q:=url.Values{"model":{model},"stream":{mode}}
	infrastructureControlProxy(w,r,"/routing/"+pool+"/preview?"+q.Encode())
}
func (a *Admin) infrastructureRoutingUpdate(w http.ResponseWriter,r *http.Request) {
	pool:=chi.URLParam(r,"pool")
	var update infrastructure.RoutingPolicyUpdate
	if !infrastructureID.MatchString(pool) || infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&update)!=nil ||
		infrastructure.ValidateRoutingPolicy(update.Policy)!=nil || len(update.Revision)!=64 {
		http.Error(w,"invalid routing policy update",400);return
	}
	if !a.audit(w,r,"infrastructure.routing.update",pool) {return}
	b,err:=json.Marshal(update)
	if err!=nil {http.Error(w,"invalid routing policy",400);return}
	infrastructureProxy(w,r,"/routing/"+pool,bytes.NewReader(b),5*time.Second)
}
