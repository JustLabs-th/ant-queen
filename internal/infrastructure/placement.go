package infrastructure

import (
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ant-queen/internal/infrastructure/engines"
)

const (
	PlacementNodeLimit = 128
	PlacementDeviceLimit = 256
	mib int64 = 1 << 20
	maxPlacementMiB int64 = 1 << 24
)

type PlacementGPU struct {
	Name string `json:"name"`
	Total *float64 `json:"total_mib"`
	Used *float64 `json:"used_mib"`
}

type PlacementNode struct {
	ID string `json:"id"`
	Kind string `json:"kind"`
	Status string `json:"status"`
	State string `json:"state"`
	ObservedAt time.Time `json:"observed_at"`
	Total *float64 `json:"total_mib"`
	Used *float64 `json:"used_mib"`
	GPUs []PlacementGPU `json:"gpus"`
	ConfiguredEngines []string `json:"configured_engines"`
	ObservedEngines []string `json:"observed_engines"`
}

type PlacementInventory struct {
	SchemaVersion int `json:"schema_version"`
	ObservedAt time.Time `json:"observed_at"`
	Available bool `json:"available"`
	Truncated bool `json:"truncated"`
	MaintenanceActive bool `json:"maintenance_active"`
	Nodes []PlacementNode `json:"nodes"`
}

func EmptyPlacementInventory() PlacementInventory {
	return PlacementInventory{SchemaVersion:1,Nodes:[]PlacementNode{}}
}

func placementGauge(v *float64) *float64 {
	if v==nil || math.IsNaN(*v) || math.IsInf(*v,0) || *v<0 || *v>float64(maxPlacementMiB) {return nil}
	x:=*v
	return &x
}

func placementEngine(list []string, engine string) []string {
	if engine=="" || !engines.Valid(engine) {return list}
	for _,v:=range list {if v==engine {return list}}
	return append(list,engine)
}

// PlacementInventorySnapshot is observational only: no probes, reservations,
// state transitions, or model/lifecycle operations are performed.
func PlacementInventorySnapshot(c *Collector,f *Fleet) PlacementInventory {
	if c==nil {return EmptyPlacementInventory()}
	snapshot:=c.Snapshot()
	if f!=nil {f.mu.Lock();defer f.mu.Unlock()}
	return placementInventoryLocked(snapshot,f,time.Now().UTC())
}

// Caller holds f.mu (if there is a Fleet). Collector snapshot is taken
// before acquiring that lock, preserving the existing lock order.
func placementInventoryLocked(snapshot Snapshot,f *Fleet,now time.Time) PlacementInventory {
	out:=EmptyPlacementInventory()
	out.Available,out.ObservedAt=snapshot.Enabled,now
	sort.Slice(snapshot.Nodes,func(i,j int)bool{return snapshot.Nodes[i].ID<snapshot.Nodes[j].ID})
	if len(snapshot.Nodes)>PlacementNodeLimit {out.Truncated=true;snapshot.Nodes=snapshot.Nodes[:PlacementNodeLimit]}
	if f!=nil {
		if run:=f.currentMaintenance();run!=nil {out.MaintenanceActive=!maintenanceTerminal(run.State)}
	}
	devices:=0
	for _,s:=range snapshot.Nodes {
		n:=PlacementNode{ID:s.ID,Kind:s.Kind,Status:s.Status,State:"monitoring_only",ObservedAt:s.ObservedAt,
			Total:placementGauge(s.MemoryTotal),Used:placementGauge(s.MemoryUsed),GPUs:[]PlacementGPU{},
			ConfiguredEngines:[]string{},ObservedEngines:[]string{}}
		for _,g:=range s.GPUs {
			if len(n.GPUs)>=32 || devices>=PlacementDeviceLimit {out.Truncated=true;break}
			name:=g.Name
			if !placementLabel(name,160) {name="GPU"}
			n.GPUs=append(n.GPUs,PlacementGPU{Name:name,Total:placementGauge(g.MemoryTotal),Used:placementGauge(g.MemoryUsed)})
			devices++
		}
		if s.Engine!=nil && freshAt(s.ObservedAt,now,sampleStaleAfter) && s.Status=="online" && s.Engine.Status=="ready" && s.Engine.Capabilities.Discovery {
			n.ObservedEngines=placementEngine(n.ObservedEngines,s.Engine.Type)
		}
		if f!=nil {
			for _,node:=range f.nodes {if node.ID==s.ID {n.State="available";break}}
			for _,r:=range f.replicas {
				v:=r.view
				if v.Node!=s.ID || !r.visible() {continue}
				n.ConfiguredEngines=placementEngine(n.ConfiguredEngines,v.Engine)
				if v.Ready && freshAt(v.ObservedAt,now,freshness) && v.Capabilities.Discovery {
					n.ObservedEngines=placementEngine(n.ObservedEngines,v.Engine)
				}
				if v.Benchmarking || changingLifecycle(v.State) || v.State=="draining" {n.State="transitioning"} else if v.State=="drained" && n.State!="transitioning" {n.State="drained"}
			}
			if f.cordoned[s.ID] {n.State="cordoned"}
		}
		sort.Strings(n.ConfiguredEngines)
		sort.Strings(n.ObservedEngines)
		out.Nodes=append(out.Nodes,n)
	}
	return out
}

type PlacementDraft struct {
	Alias string `json:"alias"`
	Model string `json:"model"`
	DeclaredContextTokens int64 `json:"declared_context_tokens"`
	Engine string `json:"engine"`
	PromptTokens int64 `json:"prompt_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	Concurrency int64 `json:"concurrency"`
	WeightsMiB int64 `json:"weights_mib"`
	RuntimeMiB int64 `json:"runtime_mib"`
	ReservePercent int64 `json:"reserve_percent"`
	KVMode string `json:"kv_mode"`
	Layers int64 `json:"layers"`
	KVHeads int64 `json:"kv_heads"`
	HeadDimension int64 `json:"head_dimension"`
	KVElementBytes int64 `json:"kv_element_bytes"`
	KVBytesPerToken int64 `json:"kv_bytes_per_token"`
}

type PlacementModel struct {
	Alias string `json:"alias,omitempty"`
	Model string `json:"model"`
	ContextWindowTokens int64 `json:"context_window_tokens,omitempty"`
	MaxInputTokens int64 `json:"max_input_tokens,omitempty"`
	MaxOutputTokens int64 `json:"max_output_tokens,omitempty"`
	Quantization string `json:"quantization,omitempty"`
}

func placementLabel(s string,max int) bool {
	return s!="" && len(s)<=max && strings.TrimSpace(s)==s && strings.IndexFunc(s,func(r rune)bool{return !unicode.IsPrint(r)})<0
}

func between(v,lo,hi int64) bool {return v>=lo && v<=hi}

func (d PlacementDraft) kvBytes() (int64,error) {
	switch d.KVMode {
	case "manual":
		if !between(d.KVBytesPerToken,1,64*mib) || d.Layers!=0 || d.KVHeads!=0 || d.HeadDimension!=0 || d.KVElementBytes!=0 {
			return 0,errors.New("manual KV mode requires only bytes per token (1–67108864)")
		}
		return d.KVBytesPerToken,nil
	case "attention":
		if d.KVBytesPerToken!=0 || !between(d.Layers,1,1024) || !between(d.KVHeads,1,1024) || !between(d.HeadDimension,1,4096) ||
			(d.KVElementBytes!=1 && d.KVElementBytes!=2 && d.KVElementBytes!=4) {
			return 0,errors.New("invalid conventional attention KV geometry")
		}
		v:=2*d.Layers*d.KVHeads*d.HeadDimension*d.KVElementBytes
		if v>64*mib {return 0,errors.New("KV bytes per token exceeds planner limit")}
		return v,nil
	default:return 0,errors.New("select attention or manual KV mode")
	}
}

func ValidatePlacementDraft(d PlacementDraft) error {
	if d.Alias!="" {
		if !placementLabel(d.Alias,512) || d.Model!="" || d.DeclaredContextTokens!=0 {return errors.New("select a catalog alias or a manual model, not both")}
	} else if !placementLabel(d.Model,512) || !between(d.DeclaredContextTokens,0,11000000) {return errors.New("invalid manual model or declared context")}
	if d.Engine=="" || !engines.Valid(d.Engine) {return errors.New("select a registered engine")}
	if !between(d.PromptTokens,1,10000000) || !between(d.OutputTokens,1,1000000) || !between(d.Concurrency,1,1024) {return errors.New("invalid workload token or concurrency limits")}
	if !between(d.WeightsMiB,1,maxPlacementMiB) || !between(d.RuntimeMiB,1,maxPlacementMiB) || !between(d.ReservePercent,5,90) {return errors.New("invalid resident weights, runtime overhead or reserve (5–90%)")}
	_,err:=d.kvBytes()
	return err
}

type PlacementEstimate struct {
	ContextTokens int64 `json:"context_tokens"`
	KVBytesPerToken int64 `json:"kv_bytes_per_token"`
	WeightsMiB int64 `json:"weights_mib"`
	RuntimeMiB int64 `json:"runtime_mib"`
	KVMiB int64 `json:"kv_mib"`
	RequiredMiB int64 `json:"required_mib"`
}

type PlacementCandidate struct {
	Node string `json:"node"`
	Device string `json:"device"`
	MemoryKind string `json:"memory_kind"`
	NodeState string `json:"node_state"`
	TelemetryStatus string `json:"telemetry_status"`
	ObservedAt time.Time `json:"observed_at"`
	EngineEvidence string `json:"engine_evidence"`
	MemoryStatus string `json:"memory_status"`
	PlacementStatus string `json:"placement_status"`
	BudgetMiB *int64 `json:"budget_mib,omitempty"`
	RemainingMiB *int64 `json:"remaining_mib,omitempty"`
	MaxConcurrency *int64 `json:"max_concurrency,omitempty"`
	MaxContextTokens *int64 `json:"max_context_tokens,omitempty"`
}

type PlacementReport struct {
	SchemaVersion int `json:"schema_version"`
	EvaluatedAt time.Time `json:"evaluated_at"`
	InventoryObservedAt time.Time `json:"inventory_observed_at"`
	InventoryAvailable bool `json:"inventory_available"`
	InventoryTruncated bool `json:"inventory_truncated"`
	Model PlacementModel `json:"model"`
	Draft PlacementDraft `json:"draft"`
	Estimate PlacementEstimate `json:"estimate"`
	WorkloadStatus string `json:"workload_status"`
	Candidates []PlacementCandidate `json:"candidates"`
	Top *PlacementCandidate `json:"top,omitempty"`
	Warnings []string `json:"warnings"`
}

func placementDeviceName(index int,name string) string {return "GPU observation "+strconv.Itoa(index+1)+" · "+name}

func containsEngine(values []string,engine string)bool {
	for _,v:=range values {if v==engine {return true}}
	return false
}

func placementBudget(total,used *float64,reserve int64)(int64,bool) {
	total,used=placementGauge(total),placementGauge(used)
	if total==nil || used==nil || *total<=0 || *used>*total {return 0,false}
	return max(0,int64(math.Floor(*total))-int64(math.Ceil(*used))-int64(math.Ceil(*total*float64(reserve)/100))),true
}

// PlanPlacement estimates an ADDITIONAL single-device replica. It never
// subtracts resident weights from observed usage or combines discrete GPUs.
func PlanPlacement(d PlacementDraft,model PlacementModel,inventory PlacementInventory,now time.Time)(PlacementReport,error) {
	if err:=ValidatePlacementDraft(d);err!=nil {return PlacementReport{},err}
	if d.Alias=="" {model=PlacementModel{Model:d.Model,ContextWindowTokens:d.DeclaredContextTokens}}
	kv,_:=d.kvBytes()
	tokens:=d.PromptTokens+d.OutputTokens
	kvMiB:=(tokens*d.Concurrency*kv+mib-1)/mib // bounded by validation, fits int64
	e:=PlacementEstimate{ContextTokens:tokens,KVBytesPerToken:kv,WeightsMiB:d.WeightsMiB,RuntimeMiB:d.RuntimeMiB,KVMiB:kvMiB,RequiredMiB:d.WeightsMiB+d.RuntimeMiB+kvMiB}
	out:=PlacementReport{SchemaVersion:1,EvaluatedAt:now,InventoryObservedAt:inventory.ObservedAt,
		InventoryAvailable:inventory.Available,InventoryTruncated:inventory.Truncated,Model:model,Draft:d,Estimate:e,
		WorkloadStatus:"within_declared_limits",Candidates:[]PlacementCandidate{},
		Warnings:[]string{"Dry run only. Estimates do not verify engine/model compatibility, throughput, or deployment readiness.",
			"Use measured resident weight and runtime memory, including temporary buffers, fragmentation, and engine-specific preallocation. Existing allocations remain in use.",
			"One independent replica per candidate; no tensor/pipeline parallelism, CPU offload, pooling of discrete VRAM, or simultaneous placement guarantees."}}
	if (model.MaxInputTokens>0 && d.PromptTokens>model.MaxInputTokens) || (model.MaxOutputTokens>0 && d.OutputTokens>model.MaxOutputTokens) ||
		(model.ContextWindowTokens>0 && tokens>model.ContextWindowTokens) {
		out.WorkloadStatus="exceeds_declared_limits"
		out.Warnings=append(out.Warnings,"Workload exceeds declared model limits; memory fit does not override those limits.")
	} else if model.ContextWindowTokens<=0 {
		out.WorkloadStatus="unknown_context"
		out.Warnings=append(out.Warnings,"No declared context window; verify the model and engine limits.")
	}
	if !inventory.Available {
		out.Warnings=append(out.Warnings,"Controller inventory unavailable; no hardware placement can be evaluated.")
		return out,nil
	}
	if inventory.Truncated {out.Warnings=append(out.Warnings,"Inventory is incomplete; no top candidate is selected.")}
	if inventory.MaintenanceActive {out.Warnings=append(out.Warnings,"Active fleet maintenance blocks placement suggestions.")}
	add:=func(n PlacementNode,device,kind string,total,used *float64){
		c:=PlacementCandidate{Node:n.ID,Device:device,MemoryKind:kind,NodeState:n.State,TelemetryStatus:n.Status,ObservedAt:n.ObservedAt,
			EngineEvidence:"unverified",MemoryStatus:"unknown",PlacementStatus:"review"}
		if containsEngine(n.ObservedEngines,d.Engine) {c.EngineEvidence="observed"} else if containsEngine(n.ConfiguredEngines,d.Engine) {c.EngineEvidence="configured"}
		if n.Status=="online" && freshAt(n.ObservedAt,now,sampleStaleAfter) {
			if budget,ok:=placementBudget(total,used,d.ReservePercent);ok {
				remaining:=budget-e.RequiredMiB
				freeKV:=max(int64(0),budget-d.WeightsMiB-d.RuntimeMiB)*mib
				maxConcurrency,maxContext:=freeKV/(tokens*kv),freeKV/(d.Concurrency*kv)
				c.BudgetMiB,c.RemainingMiB,c.MaxConcurrency,c.MaxContextTokens=&budget,&remaining,&maxConcurrency,&maxContext
				c.MemoryStatus="insufficient"
				if remaining>=0 {c.MemoryStatus="fit"}
			}
		}
		switch {
		case inventory.MaintenanceActive || n.State=="cordoned" || n.State=="transitioning" || n.State=="drained" || out.WorkloadStatus=="exceeds_declared_limits":c.PlacementStatus="blocked"
		case c.MemoryStatus=="fit" && n.State=="available" && c.EngineEvidence=="observed" && out.WorkloadStatus=="within_declared_limits" && !inventory.Truncated:c.PlacementStatus="estimated_fit"
		}
		out.Candidates=append(out.Candidates,c)
	}
	for _,n:=range inventory.Nodes {
		switch n.Kind {
		case "gb10":
			// Host MemAvailable is only a proxy for allocatable unified memory.
			if len(n.GPUs)>0 {add(n,"Unified memory","unified_host",n.Total,n.Used)} else {add(n,"GPU not detected","unified_host",nil,nil)}
		case "nvidia":
			if len(n.GPUs)==0 {add(n,"GPU not detected","discrete_gpu",nil,nil)}
			for i,g:=range n.GPUs {add(n,placementDeviceName(i,g.Name),"discrete_gpu",g.Total,g.Used)}
		default:add(n,"Unknown hardware","unknown",nil,nil)
		}
	}
	sort.SliceStable(out.Candidates,func(i,j int)bool{
		a,b:=out.Candidates[i],out.Candidates[j]
		rank:=func(c PlacementCandidate)int {
			if c.PlacementStatus=="estimated_fit" {return 0}
			if c.PlacementStatus=="blocked" {return 3}
			if c.MemoryStatus=="fit" {return 1}
			return 2
		}
		if rank(a)!=rank(b) {return rank(a)<rank(b)}
		if a.RemainingMiB!=nil && b.RemainingMiB!=nil && *a.RemainingMiB!=*b.RemainingMiB {return *a.RemainingMiB>*b.RemainingMiB}
		if (a.RemainingMiB!=nil)!=(b.RemainingMiB!=nil) {return a.RemainingMiB!=nil}
		if a.Node!=b.Node {return a.Node<b.Node}
		return a.Device<b.Device
	})
	if len(out.Candidates)>0 && out.Candidates[0].PlacementStatus=="estimated_fit" {out.Top=&out.Candidates[0]}
	return out,nil
}
