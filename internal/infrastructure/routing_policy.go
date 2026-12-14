package infrastructure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func validateRoutingSettings(c Config) error {
	pools:=map[string]bool{}
	for _,r:=range allReplicaSpecs(c) { pools[r.Pool]=true }
	for pool,p:=range c.RoutingPolicies {
		if !nodeID.MatchString(pool) || !pools[pool] {return errors.New("routing policy references unknown pool")}
		if err:=ValidateRoutingPolicy(p);err!=nil {return err}
	}
	path:=c.RoutingPolicyPath
	if path!="" && (!filepath.IsAbs(path) || filepath.Clean(path)!=path || path==c.SSHKey || path==c.KnownHosts ||
		path==c.NodeRegistryPath || path==c.DeploymentRegistryPath || (c.Analytics!=nil && path==c.Analytics.HistoryPath)) {
		return errors.New("routing_policy_path must be a separate absolute file")
	}
	return nil
}
func routingRevision(p RoutingPolicy) string {
	b,_:=json.Marshal(p);sum:=sha256.Sum256(b);return hex.EncodeToString(sum[:])
}
type RoutingPolicyUpdate struct { Policy RoutingPolicy `json:"policy"`; Revision string `json:"revision"` }

func (f *Fleet) initRouting(c Config) error {
	f.routingPath=c.RoutingPolicyPath
	f.policies=map[string]RoutingPolicy{}
	f.overrides=map[string]RoutingPolicy{}
	f.routingStats=map[string]*poolRoutingStats{}
	f.nodePressure=map[string]nodeRoutingPressure{}
	for _,r:=range f.replicas {
		p:=DefaultRoutingPolicy()
		if configured,ok:=c.RoutingPolicies[r.view.Pool];ok {p=configured}
		f.policies[r.view.Pool]=p
		f.routingStats[r.view.Pool]=&poolRoutingStats{}
	}
	if f.routingPath=="" {return nil}
	if d,err:=os.Stat(filepath.Dir(f.routingPath));err!=nil || !d.IsDir() || d.Mode().Perm()&0077!=0 {
		return errors.New("routing policy directory must exist and be private (0700)")
	}
	info,err:=os.Lstat(f.routingPath)
	if errors.Is(err,os.ErrNotExist) {return nil}
	if err!=nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077!=0 {return errors.New("routing policy file must be a private regular file")}
	file,err:=os.Open(f.routingPath);if err!=nil {return err};defer file.Close()
	b,err:=io.ReadAll(io.LimitReader(file,1<<20+1))
	var saved map[string]RoutingPolicy
	if err!=nil || len(b)>1<<20 || DecodeNodeJSON(strings.NewReader(string(b)),&saved)!=nil || saved==nil || len(saved)>64 {
		return errors.New("invalid routing policy file")
	}
	for pool,p:=range saved {
		if _,ok:=f.policies[pool];!ok || ValidateRoutingPolicy(p)!=nil {return errors.New("stored routing policy invalid or pool removed")}
		f.policies[pool],f.overrides[pool]=p,p
	}
	return nil
}
// Persist before changing the policy. Existing in-flight requests continue under
// their original admission; lowering a cap only blocks future admissions.
func (f *Fleet) SetRoutingPolicy(pool string,update RoutingPolicyUpdate) (int,error) {
	if !nodeID.MatchString(pool) || ValidateRoutingPolicy(update.Policy)!=nil || len(update.Revision)!=64 {return 400,errors.New("invalid routing policy update")}
	f.mu.Lock();defer f.mu.Unlock()
	if f.maintenanceLocked() {return 409,errors.New("maintenance step owns fleet lifecycle; finish or cancel it first")}
	old,ok:=f.policies[pool]
	if !ok {return 404,errors.New("unknown pool")}
	if f.routingPath=="" {return 409,errors.New("routing policy editing is disabled; configure routing_policy_path")}
	if routingRevision(old)!=update.Revision {return 409,errors.New("routing policy changed; reload before saving")}
	next:=make(map[string]RoutingPolicy,len(f.overrides)+1)
	for k,v:=range f.overrides {next[k]=v}
	next[pool]=update.Policy
	b,err:=json.Marshal(next)
	if err!=nil {return 409,errors.New("cannot encode routing policy")}
	file,err:=os.CreateTemp(filepath.Dir(f.routingPath),".queen-routing-*")
	if err!=nil {return 409,errors.New("cannot write routing policy; no changes applied")}
	defer os.Remove(file.Name())
	_,err=file.Write(b);if err==nil {err=file.Sync()}
	closeErr:=file.Close()
	if err!=nil || closeErr!=nil || os.Rename(file.Name(),f.routingPath)!=nil {return 409,errors.New("cannot persist routing policy; no changes applied")}
	f.overrides=next
	f.policies[pool]=update.Policy
	return 200,nil
}
