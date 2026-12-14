package httptransport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"ant-queen/internal/infrastructure"
)

func (a *Admin) infrastructureDeploymentWizardPreview(w http.ResponseWriter,r *http.Request) {
	a.infrastructureDeploymentWizard(w,r,false)
}
func (a *Admin) infrastructureDeploymentWizardRegister(w http.ResponseWriter,r *http.Request) {
	a.infrastructureDeploymentWizard(w,r,true)
}

// The browser cannot supply model metadata, a destination, an origin or an
// executable. Recheck the existing direct-provider exclusion on both calls.
func (a *Admin) infrastructureDeploymentWizard(w http.ResponseWriter,r *http.Request,register bool) {
	w.Header().Set("Cache-Control","no-store")
	var d infrastructure.DeploymentWizardDraft
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,16<<10),&d)!=nil {http.Error(w,"invalid deployment wizard draft",400);return}
	if err:=infrastructure.ValidateDeploymentWizardDraft(d,register);err!=nil {http.Error(w,err.Error(),400);return}
	model,ok:=a.resolvePlacementModel(w,r,d.Placement)
	if !ok {return}
	var view infrastructure.DeploymentView
	if deploymentRead(r.Context(),"/deployment-profiles",&view)!=nil || view.Profiles==nil || len(view.Profiles)>64 {
		http.Error(w,"deployment inventory unavailable",503);return
	}
	if !view.Enabled {http.Error(w,"deployment registry disabled",409);return}
	var selected *infrastructure.DeploymentProfileView
	for _,p:=range view.Profiles {if p.ID==d.ProfileID {x:=p;selected=&x;break}}
	if selected==nil {http.Error(w,"deployment profile not found",404);return}
	if selected.Registered || selected.Node!=d.Node || selected.Engine!=d.Placement.Engine {
		http.Error(w,"profile is registered or does not match selected placement; refresh",409);return
	}
	if !a.exclusiveFleetOrigin(w,r,selected.Origin) {return}
	route:="/deployment-wizard/preview"
	if register {
		if !a.audit(w,r,"infrastructure.deployment.wizard_register",d.ProfileID) {return}
		route="/deployment-wizard/register"
	}
	body,err:=json.Marshal(infrastructure.DeploymentWizardRequest{Draft:d,Model:model,ExpectedOrigin:selected.Origin})
	if err!=nil {http.Error(w,"invalid placement review",400);return}
	infrastructureProxy(w,r,route,bytes.NewReader(body),5*time.Second)
}
