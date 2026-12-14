package infrastructure

import (
	"sort"
	"time"
)

// Inventory uses observations already collected by Fleet. It never loads,
// unloads, benchmarks, or probes a model. Model IDs are exact upstream IDs.
const ModelInventoryLimit = 128

type PoolModelInventory struct {
	Pool string `json:"pool"`
	Registered int `json:"registered"`
	Observed int `json:"observed"`
}

type ModelInventoryEntry struct {
	Pool string `json:"pool"`
	Model string `json:"model"`
	Replicas []string `json:"replicas"`
	Engines []string `json:"engines"`
	EligibleReplicas int `json:"eligible_replicas"`
	EligibleNodes int `json:"eligible_nodes"`
}

type ModelInventory struct {
	SchemaVersion int `json:"schema_version"`
	ObservedAt time.Time `json:"observed_at"`
	Available bool `json:"available"`
	Truncated bool `json:"truncated"`
	Pools []PoolModelInventory `json:"pools"`
	Models []ModelInventoryEntry `json:"models"`
}

func (f *Fleet) ModelInventory() ModelInventory {
	out:=ModelInventory{SchemaVersion:1,ObservedAt:time.Now().UTC(),Pools:[]PoolModelInventory{},Models:[]ModelInventoryEntry{}}
	if f==nil {return out}
	f.mu.Lock()
	defer f.mu.Unlock()
	now:=time.Now().UTC()
	out.ObservedAt=now
	out.Available=true
	type key struct {pool,model string}
	type entry struct {view ModelInventoryEntry; engines,nodes map[string]bool}
	pools:=map[string]*PoolModelInventory{}
	models:=map[key]*entry{}
	// Sort replica IDs so truncation and presentation are deterministic.
	replicas:=append([]*replica{},f.replicas...)
	sort.Slice(replicas,func(i,j int)bool{return replicas[i].view.ID<replicas[j].view.ID})
	for _,r:=range replicas {
		if !r.visible() {continue}
		v:=r.view
		p:=pools[v.Pool]
		if p==nil {p=&PoolModelInventory{Pool:v.Pool};pools[v.Pool]=p}
		p.Registered++
		if !freshAt(v.ObservedAt,now,freshness) || !v.Capabilities.Discovery || len(v.Models)==0 {continue}
		p.Observed++
		eligible:=f.replicaRoutingReason(r,now)=="" && !f.poolAtCapacity(v.Pool)
		ids:=append([]string{},v.Models...)
		sort.Strings(ids)
		seen:=map[string]bool{}
		for _,id:=range ids {
			if seen[id] {continue};seen[id]=true
			if id=="" || len(id)>512 {out.Truncated=true;continue}
			k:=key{v.Pool,id}
			e:=models[k]
			if e==nil {
				if len(models)>=ModelInventoryLimit {out.Truncated=true;continue}
				e=&entry{view:ModelInventoryEntry{Pool:v.Pool,Model:id,Replicas:[]string{},Engines:[]string{}},engines:map[string]bool{},nodes:map[string]bool{}}
				models[k]=e
			}
			e.view.Replicas=append(e.view.Replicas,v.ID)
			e.engines[v.Engine]=true
			if eligible {e.view.EligibleReplicas++;e.nodes[v.Node]=true}
		}
	}
	for _,p:=range pools {out.Pools=append(out.Pools,*p)}
	for _,e:=range models {
		for engine:=range e.engines {e.view.Engines=append(e.view.Engines,engine)}
		sort.Strings(e.view.Engines)
		e.view.EligibleNodes=len(e.nodes)
		out.Models=append(out.Models,e.view)
	}
	sort.Slice(out.Pools,func(i,j int)bool{return out.Pools[i].Pool<out.Pools[j].Pool})
	sort.Slice(out.Models,func(i,j int)bool{a,b:=out.Models[i],out.Models[j];if a.Pool!=b.Pool{return a.Pool<b.Pool};return a.Model<b.Model})
	return out
}
