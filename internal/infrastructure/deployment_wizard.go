package infrastructure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const wizardReviewTTL = 5*time.Minute

// A selection names only an existing operator-owned profile and an observed
// memory candidate. The draft is advisory, never passed to a lifecycle script.
type DeploymentWizardDraft struct {
	Placement PlacementDraft `json:"placement"`
	ProfileID string `json:"profile_id"`
	Node string `json:"node"`
	Device string `json:"device"`
	ReviewedAt int64 `json:"reviewed_at,omitempty"`
	Revision string `json:"revision,omitempty"`
	Acknowledge bool `json:"acknowledge,omitempty"`
}

// Only the gateway's management-token request contains resolved catalog
// metadata and the exact origin that was checked against direct providers.
type DeploymentWizardRequest struct {
	Draft DeploymentWizardDraft `json:"draft"`
	Model PlacementModel `json:"model"`
	ExpectedOrigin string `json:"expected_origin"`
}

type WizardProfile struct {
	ID string `json:"id"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	CanStart bool `json:"can_start"`
	CanStop bool `json:"can_stop"`
	MaxInFlight int `json:"max_in_flight"`
}

type DeploymentWizardReview struct {
	SchemaVersion int `json:"schema_version"`
	Profile WizardProfile `json:"profile"`
	Model PlacementModel `json:"model"`
	Estimate PlacementEstimate `json:"estimate"`
	Candidate *PlacementCandidate `json:"candidate,omitempty"`
	WorkloadStatus string `json:"workload_status"`
	Eligible bool `json:"eligible"`
	Reasons []string `json:"reasons"`
	Warnings []string `json:"warnings"`
	ReviewedAt int64 `json:"reviewed_at"`
	ExpiresAt int64 `json:"expires_at"`
	Revision string `json:"revision,omitempty"`
	Registered bool `json:"registered"`
	State string `json:"state"`
}

func ValidateDeploymentWizardDraft(d DeploymentWizardDraft,register bool) error {
	if !nodeID.MatchString(d.ProfileID) || !nodeID.MatchString(d.Node) || !placementLabel(d.Device,256) {
		return errors.New("select a valid deployment profile, node and memory device")
	}
	if err:=ValidatePlacementDraft(d.Placement);err!=nil {return err}
	if register {
		b,err:=hex.DecodeString(d.Revision)
		if !d.Acknowledge || d.ReviewedAt<=0 || err!=nil || len(b)!=sha256.Size {
			return errors.New("confirm the reviewed plan and acknowledge the operator checks")
		}
	} else if d.Acknowledge || d.ReviewedAt!=0 || d.Revision!="" {
		return errors.New("preview must not include a prior approval")
	}
	return nil
}

// The revision binds the approved inputs to the immutable profile definition,
// membership epoch, and resolved catalog metadata. It is a review consistency
// check, not a credential. Fresh memory and lifecycle state are re-evaluated.
func wizardRevision(req DeploymentWizardRequest, r *replica, model PlacementModel, at int64) string {
	d:=req.Draft
	d.Revision,d.ReviewedAt,d.Acknowledge="",0,false
	b,_:=json.Marshal(struct{
		Draft DeploymentWizardDraft
		Model PlacementModel
		Definition string
		Epoch uint64
		Origin string
		ReviewedAt int64
	}{d,model,r.definition,r.epoch,req.ExpectedOrigin,at})
	hash:=sha256.Sum256(b)
	return hex.EncodeToString(hash[:])
}

// ReviewDeployment uses the same Fleet lock for checking lifecycle state and
// registering. A registration only persists drained membership; no process
// start, model download, routing change, or configuration rewrite occurs.
func ReviewDeployment(c *Collector,f *Fleet,req DeploymentWizardRequest,register bool)(DeploymentWizardReview,int,error) {
	d:=req.Draft
	if err:=ValidateDeploymentWizardDraft(d,register);err!=nil {return DeploymentWizardReview{},400,err}
	if c==nil || f==nil {return DeploymentWizardReview{},409,errors.New("controller inventory unavailable")}
	if d.Placement.Alias!="" && (req.Model.Alias!=d.Placement.Alias || !placementLabel(req.Model.Model,512)) {
		return DeploymentWizardReview{},400,errors.New("resolved model alias does not match")
	}
	snapshot:=c.Snapshot()
	f.mu.Lock()
	defer f.mu.Unlock()
	now:=time.Now().UTC()
	var target *replica
	for _,r:=range f.replicas {if r.profile && r.spec.ID==d.ProfileID {target=r;break}}
	if target==nil {return DeploymentWizardReview{},404,errors.New("deployment profile not found")}
	v:=target.view
	if target.origin==nil || target.origin.String()!=req.ExpectedOrigin {
		return DeploymentWizardReview{},409,errors.New("profile origin changed; review again")
	}
	inventory:=placementInventoryLocked(snapshot,f,now)
	plan,err:=PlanPlacement(d.Placement,req.Model,inventory,now)
	if err!=nil {return DeploymentWizardReview{},400,err}
	out:=DeploymentWizardReview{SchemaVersion:1,Profile:WizardProfile{ID:v.ID,Node:v.Node,Pool:v.Pool,Engine:v.Engine,
		CanStart:v.CanStart,CanStop:v.CanStop,MaxInFlight:v.MaxInFlight},Model:plan.Model,Estimate:plan.Estimate,
		WorkloadStatus:plan.WorkloadStatus,Reasons:[]string{},Warnings:[]string{
			"Registration saves drained membership only. It does not load the model, execute scripts, change the profile configuration, or activate routing.",
			"The operator must verify that the existing profile scripts or external service use the intended model, device, context, and engine options. Device observation labels are not CUDA IDs.",
			"Memory is an estimate, not a resource reservation. Verify hardware and engine compatibility again before starting or resuming."},
		Registered:target.registered,State:"unregistered"}
	block:=func(reason string){out.Reasons=append(out.Reasons,reason)}
	if target.registered {out.State=v.State;block("Profile is already registered.")}
	if f.deploymentPath=="" {block("Deployment registry is disabled.")}
	if v.Node!=d.Node || v.Engine!=d.Placement.Engine {block("Profile node and engine must match the reviewed placement.")}
	if !inventory.Available || inventory.Truncated {block("Complete controller inventory is required.")}
	if inventory.MaintenanceActive {block("Active fleet maintenance blocks registration.")}
	if plan.WorkloadStatus!="within_declared_limits" {block("Workload must fit a declared context and model limits.")}
	for _,candidate:=range plan.Candidates {
		if candidate.Node==d.Node && candidate.Device==d.Device {
			x:=candidate
			out.Candidate=&x
			break
		}
	}
	if out.Candidate==nil {block("Selected memory device is no longer observed.")}
	if x:=out.Candidate;x!=nil {
		if x.NodeState!="available" || x.PlacementStatus=="blocked" {block("Node is not available for placement.")}
		if x.MemoryStatus!="fit" {block("Fresh telemetry must show enough additional memory.")}
		if x.EngineEvidence!="observed" {out.Warnings=append(out.Warnings,"Selected engine is not freshly observed; the operator-owned profile is configuration evidence only.")}
	}
	if !v.CanStart || !v.CanStop {out.Warnings=append(out.Warnings,"Profile lacks start or stop capability; lifecycle may require an external operator.")}
	out.Eligible=len(out.Reasons)==0
	if register {
		if !out.Eligible {return out,409,errors.New(strings.Join(out.Reasons," "))}
		at:=time.Unix(d.ReviewedAt,0)
		if !freshAt(at,now,wizardReviewTTL) || d.Revision!=wizardRevision(req,target,plan.Model,d.ReviewedAt) {
			return out,409,errors.New("review expired or placement, catalog, or profile changed; preview again")
		}
		status,err:=f.setDeploymentLocked(d.ProfileID,true)
		if err!=nil {return out,status,err}
		out.Registered,out.State=true,"drained"
		return out,200,nil
	}
	if out.Eligible {
		out.ReviewedAt=now.Unix()
		out.ExpiresAt=out.ReviewedAt+int64(wizardReviewTTL/time.Second)
		out.Revision=wizardRevision(req,target,plan.Model,out.ReviewedAt)
	}
	return out,200,nil
}
