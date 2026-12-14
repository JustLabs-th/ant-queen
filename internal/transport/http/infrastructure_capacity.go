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

func infrastructureCapacity(w http.ResponseWriter,r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL")=="" {
		respond(w,infrastructure.CapacityView{Targets:[]infrastructure.CapacityTarget{},Runs:[]infrastructure.CapacityRun{},Recommendations:[]infrastructure.CapacityRecommendation{}})
		return
	}
	infrastructureControlProxy(w,r,"/capacity-benchmarks")
}

func (a *Admin) infrastructureCapacityBenchmark(w http.ResponseWriter,r *http.Request) {
	id:=chi.URLParam(r,"id")
	var plan infrastructure.CapacityPlan
	if !infrastructureID.MatchString(id) || infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,8192),&plan)!=nil || infrastructure.ValidateCapacityPlan(plan)!=nil {
		http.Error(w,"invalid capacity benchmark plan",400);return
	}
	if !a.audit(w,r,"infrastructure.capacity.benchmark",id) {return}
	b,err:=json.Marshal(plan)
	if err!=nil {http.Error(w,"invalid capacity benchmark plan",400);return}
	infrastructureProxy(w,r,"/capacity-benchmarks/"+id,bytes.NewReader(b),5*time.Second)
}
