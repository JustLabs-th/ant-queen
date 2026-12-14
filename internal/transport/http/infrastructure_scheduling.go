package httptransport

import (
 "bytes"
 "encoding/json"
 "net/http"
 "time"
 "github.com/go-chi/chi/v5"
 "ant-queen/internal/infrastructure"
)
func infrastructureScheduling(w http.ResponseWriter,r *http.Request){infrastructureControlProxy(w,r,"/scheduling")}
func (a *Admin) infrastructureSchedulingUpdate(w http.ResponseWriter,r *http.Request){
 pool:=chi.URLParam(r,"pool")
 var u infrastructure.SchedulingUpdate
 if !infrastructureID.MatchString(pool)||infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&u)!=nil||!u.Acknowledge||u.Revision==0||infrastructure.ValidateSchedulingTuning(u.Tuning)!=nil {
  http.Error(w,"invalid scheduling update",400);return
 }
 if !a.audit(w,r,"infrastructure.scheduling.update",pool){return}
 b,err:=json.Marshal(u);if err!=nil{http.Error(w,"invalid scheduling update",400);return}
 infrastructureProxy(w,r,"/scheduling/"+pool,bytes.NewReader(b),5*time.Second)
}
