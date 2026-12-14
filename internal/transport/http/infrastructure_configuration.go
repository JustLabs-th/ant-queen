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

func infrastructureConfiguration(w http.ResponseWriter, r *http.Request) {
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL") == "" {
		respond(w, infrastructure.ConfigurationView{
			Configuration: infrastructure.ConfigurationSnapshot{SchemaVersion:1, Pools:map[string]infrastructure.RoutingPolicy{}, Replicas:map[string]infrastructure.ReplicaTuning{}},
			Replicas: []infrastructure.ConfigurationReplica{}, History: []infrastructure.ConfigurationVersion{},
		})
		return
	}
	infrastructureControlProxy(w,r,"/configuration")
}
func infrastructureConfigurationVersion(w http.ResponseWriter, r *http.Request) {
	revision:=chi.URLParam(r,"revision")
	if !infrastructure.ValidConfigurationRevision(revision) { http.Error(w,"invalid configuration revision",400); return }
	infrastructureControlProxy(w,r,"/configuration/versions/"+revision)
}
func proxyConfigurationBody(w http.ResponseWriter,r *http.Request,path string,body any) {
	b,err:=json.Marshal(body)
	if err!=nil { http.Error(w,"invalid configuration",400); return }
	infrastructureProxy(w,r,path,bytes.NewReader(b),5*time.Second)
}
func infrastructureConfigurationPreview(w http.ResponseWriter,r *http.Request) {
	var d infrastructure.ConfigurationDraft
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,infrastructure.ConfigurationMaxBody),&d)!=nil ||
		!infrastructure.ValidConfigurationRevision(d.Revision) || infrastructure.ValidateConfigurationSnapshot(d.Configuration)!=nil {
		http.Error(w,"invalid configuration draft",400); return
	}
	proxyConfigurationBody(w,r,"/configuration/preview",d)
}
func (a *Admin) infrastructureConfigurationApply(w http.ResponseWriter,r *http.Request) {
	var d infrastructure.ConfigurationApply
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,infrastructure.ConfigurationMaxBody),&d)!=nil ||
		!infrastructure.ValidConfigurationRevision(d.Revision) || !infrastructure.ValidConfigurationRevision(d.Review) || infrastructure.ValidateConfigurationSnapshot(d.Configuration)!=nil {
		http.Error(w,"invalid configuration apply",400); return
	}
	if !a.audit(w,r,"infrastructure.configuration.apply",d.Revision) { return }
	proxyConfigurationBody(w,r,"/configuration",d)
}
func (a *Admin) infrastructureConfigurationRollback(w http.ResponseWriter,r *http.Request) {
	var d infrastructure.ConfigurationRollback
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,4096),&d)!=nil ||
		!infrastructure.ValidConfigurationRevision(d.Revision) || !infrastructure.ValidConfigurationRevision(d.TargetRevision) || !infrastructure.ValidConfigurationRevision(d.Review) {
		http.Error(w,"invalid configuration rollback",400); return
	}
	if !a.audit(w,r,"infrastructure.configuration.rollback",d.TargetRevision) { return }
	proxyConfigurationBody(w,r,"/configuration/rollback",d)
}
