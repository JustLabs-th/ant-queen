package infrastructure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

// A profile is an operator-owned, dedicated deployment. The browser can select
// its ID, never supply executable paths, credentials, environment names or URLs.
func allReplicaSpecs(c Config) []ReplicaConfig {
	out := append([]ReplicaConfig(nil), c.Replicas...)
	return append(out,c.DeploymentProfiles...)
}

func validateDeploymentPath(c Config) error {
	p := c.DeploymentRegistryPath
	if p == "" {
		if len(c.DeploymentProfiles)>0 { return errors.New("deployment profiles require deployment_registry_path") }
		return nil
	}
	if !filepath.IsAbs(p) || filepath.Clean(p)!=p || p==c.SSHKey || p==c.KnownHosts || p==c.NodeRegistryPath ||
		(c.Analytics!=nil && p==c.Analytics.HistoryPath) {
		return errors.New("deployment_registry_path must be a separate absolute file")
	}
	return nil
}

func deploymentDefinition(c Config,n Node,spec ReplicaConfig) string {
	b,_:=json.Marshal(struct{Node Node; Replica ReplicaConfig; SSHKey,KnownHosts string}{n,spec,c.SSHKey,c.KnownHosts})
	sum:=sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (r *replica) visible() bool { return !r.profile || r.registered }
func changingLifecycle(state string) bool { return state=="starting" || state=="stopping" || state=="restarting" }

type DeploymentProfileView struct {
	ID string `json:"id"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	Origin string `json:"origin"`
	Registered bool `json:"registered"`
	CanStart bool `json:"can_start"`
	CanStop bool `json:"can_stop"`
	Weight int `json:"weight"`
	MaxInFlight int `json:"max_in_flight"`
	State string `json:"state"`
	CanRemove bool `json:"can_remove"`
}
type DeploymentView struct {
	Enabled bool `json:"enabled"`
	Profiles []DeploymentProfileView `json:"profiles"`
}
type deploymentRecord struct {
	ID string `json:"id"`
	Definition string `json:"definition"`
	Registered bool `json:"registered"`
}

func (f *Fleet) loadDeployments() error {
	if f.deploymentPath=="" { return nil }
	if d,err:=os.Stat(filepath.Dir(f.deploymentPath)); err!=nil || !d.IsDir() || d.Mode().Perm()&0077!=0 {
		return errors.New("deployment registry directory must exist and be private (0700)")
	}
	info,err:=os.Lstat(f.deploymentPath)
	if errors.Is(err,os.ErrNotExist) { return nil }
	if err!=nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077!=0 { return errors.New("deployment registry must be a private regular file") }
	file,err:=os.Open(f.deploymentPath)
	if err!=nil { return err }
	defer file.Close()
	b,err:=io.ReadAll(io.LimitReader(file,1<<20+1))
	var records []deploymentRecord
	if err!=nil || len(b)>1<<20 || DecodeNodeJSON(strings.NewReader(string(b)),&records)!=nil || records==nil || len(records)>64 {
		return errors.New("invalid deployment registry")
	}
	seen:=map[string]bool{}
	for _,record:=range records {
		var match *replica
		for _,r:=range f.replicas { if r.profile && r.spec.ID==record.ID { match=r;break } }
		if match==nil || seen[record.ID] || record.Definition!=match.definition {
			return errors.New("deployment profile definition changed or was removed; reconcile registry offline")
		}
		seen[record.ID]=true
		match.registered=record.Registered
	}
	// Every registration remains drained after controller restart. Never restore
	// active admissions or replay a lifecycle operation.
	return nil
}

// Called under f.mu. Persist selection before publishing in-memory membership.
// Store definitions even for removed profiles so IDs cannot silently be reused.
func (f *Fleet) persistDeployment(target *replica,registered bool) error {
	records:=[]deploymentRecord{}
	for _,r:=range f.replicas {
		if !r.profile { continue }
		active:=r.registered
		if r==target { active=registered }
		records=append(records,deploymentRecord{ID:r.spec.ID,Definition:r.definition,Registered:active})
	}
	b,err:=json.Marshal(records)
	if err!=nil { return errors.New("cannot encode deployment registry") }
	file,err:=os.CreateTemp(filepath.Dir(f.deploymentPath),".queen-deployments-*")
	if err!=nil { return errors.New("cannot write deployment registry") }
	defer os.Remove(file.Name())
	_,err=file.Write(b)
	if err==nil { err=file.Sync() }
	closeErr:=file.Close()
	if err!=nil || closeErr!=nil || os.Rename(file.Name(),f.deploymentPath)!=nil {
		return errors.New("cannot persist deployment registry; no changes applied")
	}
	return nil
}

func (f *Fleet) Deployments() DeploymentView {
	f.mu.Lock()
	defer f.mu.Unlock()
	out:=DeploymentView{Enabled:f.deploymentPath!="",Profiles:[]DeploymentProfileView{}}
	for _,r:=range f.replicas {
		if !r.profile { continue }
		v:=r.view
		state:="unregistered"
		if r.registered { state=v.State }
		out.Profiles=append(out.Profiles,DeploymentProfileView{
			ID:v.ID,Node:v.Node,Pool:v.Pool,Engine:v.Engine,Origin:r.origin.String(),Registered:r.registered,
			CanStart:v.CanStart,CanStop:v.CanStop,Weight:v.Weight,MaxInFlight:v.MaxInFlight,State:state,
			CanRemove:r.registered && !activationOwned(r) && !f.rolloutOwned(r) && !f.scalingQualificationOwned(r) && v.InFlight==0 && !v.Benchmarking && (v.State=="drained" || v.State=="stopped"),
		})
	}
	return out
}

// Register does not start a process or admit traffic. Unregister only removes a
// drained membership; it does not run a remote command or tear down the engine.
func (f *Fleet) SetDeployment(id string,registered bool) (int,error) {
	if !nodeID.MatchString(id) { return 400,errors.New("invalid deployment profile") }
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setDeploymentLocked(id,registered)
}

// Shared by conventional registration and the wizard after its fresh review.
func (f *Fleet) setDeploymentLocked(id string,registered bool) (int,error) {
	if f.deploymentPath=="" { return 409,errors.New("deployment registry disabled") }
	if f.maintenanceLocked() {return 409,errors.New("maintenance step owns fleet lifecycle; finish or cancel it first")}
	for _,r:=range f.replicas {
		if !r.profile || r.spec.ID!=id { continue }
		if r.registered==registered { return 200,nil }
		if activationOwned(r) || f.rolloutOwned(r) || f.scalingQualificationOwned(r) {return 409,errors.New("activation, canary or scaling qualification owns replica; finish or cancel it first")}
		v:=&r.view
		if !registered && (v.InFlight!=0 || v.Benchmarking || (v.State!="drained" && v.State!="stopped")) {
			return 409,errors.New("drain the replica and finish lifecycle operations before unregistering")
		}
		if registered && f.cordoned[v.Node] { return 409,errors.New("node is cordoned for maintenance") }
		if err:=f.persistDeployment(r,registered); err!=nil { return 409,err }
		r.registered=registered
		r.activation=nil
		r.epoch++
		r.latencies=nil
		v.State="drained"
		v.Ready=false
		v.Models=[]string{}
		v.ObservedAt = time.Time{}
		v.Capabilities,v.Metrics=engines.Capabilities{},engines.Metrics{}
		v.Error=""
		return 200,nil
	}
	return 404,errors.New("deployment profile not found")
}

// PoolModels is a read-only routing-token endpoint. Models are exact IDs seen
// in fresh health/discovery observations, not a promise of active capacity.
func (f *Fleet) PoolModels(pool string) ([]string,bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !nodeID.MatchString(pool) { return nil,false }
	ids:=map[string]bool{}
	found:=false
	for _,r:=range f.replicas {
		if !r.visible() || r.view.Pool!=pool { continue }
		found=true
		if ready(r.view,time.Now()) {
			for _,id:=range r.view.Models { ids[id]=true }
		}
	}
	out:=make([]string,0,len(ids))
	for id:=range ids { out=append(out,id) }
	sort.Strings(out)
	return out,found
}
