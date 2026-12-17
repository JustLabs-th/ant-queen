package infrastructure

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

// Readiness is an observation-only assessment, not a production certification.
type ReadinessCheck struct {
	Group string `json:"group"`
	Subject string `json:"subject"`
	Status string `json:"status"`
	Evidence string `json:"evidence"`
}
type ReadinessModel struct {
	Pool string `json:"pool"`
	Model string `json:"model"`
	EligibleReplicas int `json:"eligible_replicas"`
	EligibleNodes int `json:"eligible_nodes"`
	SurvivingReplicas int `json:"surviving_replicas_after_node_loss"`
	MinimumReady int `json:"minimum_ready"`
}
type ReadinessReport struct {
	SchemaVersion int `json:"schema_version"`
	ObservedAt time.Time `json:"observed_at"`
	Overall string `json:"overall"`
	Counts map[string]int `json:"counts"`
	Checks []ReadinessCheck `json:"checks"`
	Models []ReadinessModel `json:"models"`
	InventoryTruncated bool `json:"inventory_truncated"`
}

// Origins stay inside the authenticated controller/gateway exchange. The admin
// endpoint returns only Report, never endpoints or credentials.
type ReadinessOrigin struct {
	ID string `json:"id"`
	Pool string `json:"pool"`
	Origin string `json:"origin"`
	Registered bool `json:"registered"`
}
type ReadinessEnvelope struct {
	Report ReadinessReport `json:"report"`
	Origins []ReadinessOrigin `json:"origins"`
}

func NewReadinessReport(now time.Time) ReadinessReport {
	return ReadinessReport{SchemaVersion:1,ObservedAt:now.UTC(),Checks:[]ReadinessCheck{},Models:[]ReadinessModel{}}
}
func (r *ReadinessReport) Add(group,subject,status,evidence string) {
	r.Checks=append(r.Checks,ReadinessCheck{group,subject,status,evidence})
}
func (r *ReadinessReport) Finalize() {
	r.Counts=map[string]int{"pass":0,"warning":0,"blocker":0,"unknown":0}
	r.Overall="checks_passed"
	for i:=range r.Checks {
		c:=&r.Checks[i]
		if _,ok:=r.Counts[c.Status];!ok {c.Status="unknown"}
		r.Counts[c.Status]++
	}
	if r.Counts["blocker"]>0 {r.Overall="blocked"} else if len(r.Checks)==0 || r.Counts["unknown"]+r.Counts["warning"]>0 {r.Overall="needs_review"}
	sort.SliceStable(r.Checks,func(i,j int)bool{
		a,b:=r.Checks[i],r.Checks[j]
		if a.Group!=b.Group {return a.Group<b.Group}
		return a.Subject<b.Subject
	})
}

func (a *Analytics) ProductionReadiness(c *Collector,f *Fleet) ReadinessEnvelope {
	var nodes []Sample
	if c!=nil {nodes=c.Snapshot().Nodes}
	// Snapshot analytics and effective routing together in the established
	// analytics -> fleet lock order. No probes, commands, admissions or
	// maintenance state transitions are performed.
	a.mu.Lock()
	if f!=nil {f.mu.Lock()}
	now:=time.Now().UTC()
	e:=ReadinessEnvelope{Report:NewReadinessReport(now),Origins:[]ReadinessOrigin{}}
	out:=&e.Report
	if len(nodes)==0 {out.Add("health","Node telemetry","unknown","No configured or registered node observations.")}
	for _,n:=range nodes {
		switch {
		case !freshAt(n.ObservedAt,now,sampleStaleAfter):out.Add("health",n.ID,"unknown","Node telemetry is missing or stale (45 seconds).")
		case n.Status=="online":out.Add("health",n.ID,"pass","Current CPU, memory and GPU telemetry is online; hardware stress is not tested.")
		case n.Status=="offline":out.Add("health",n.ID,"blocker","Node reported offline.")
		default:out.Add("health",n.ID,"warning","Node telemetry is incomplete or degraded.")
		}
	}
	critical,active:=0,0
	for _,t:=range a.alerts {
		if t.alert.State=="firing" {active++;if t.alert.Severity=="critical" {critical++}}
	}
	switch {
	case a.config==nil || !freshAt(a.lastSampleAt,now,2*historyInterval):out.Add("health","Alert sampling","unknown","Analytics is disabled or its last sample is stale.")
	case critical>0:out.Add("health","Alert sampling","blocker",fmt.Sprintf("%d active critical incidents.",critical))
	case active>0 || a.storageError!="":out.Add("health","Alert sampling","warning",fmt.Sprintf("%d active incidents; history storage may require review.",active))
	default:out.Add("health","Alert sampling","pass","Fresh analytics; no active incidents or history storage error.")
	}
	if f==nil {
		a.mu.Unlock()
		out.Add("configuration","Fleet","unknown","Managed fleet is unavailable.")
		out.Finalize()
		return e
	}
	// Current effective configuration. Check the bounded journal on disk after
	// releasing locks, comparing against the snapshot's expected hash.
	configPath,configHash:=f.configurationPath,f.configFileHash
	snapshot:=f.configurationSnapshotLocked()
	if !f.configurationInventoryValid(snapshot) {
		out.Add("configuration","Effective configuration","blocker","Pool policies or replica tuning do not match the inventory.")
	} else if f.configJournal!=nil && (len(f.configJournal.Versions)==0 || configDigest(snapshot)!=configDigest(f.configJournal.Versions[0].Snapshot)) {
		out.Add("configuration","Effective configuration","blocker","Effective settings differ from the current journal revision.")
	} else {
		out.Add("configuration","Effective configuration","pass","Pool and replica tuning match the inventory.")
	}
	if run:=f.currentMaintenance();run!=nil && !maintenanceTerminal(run.State) {
		out.Add("health","Maintenance","warning","A maintenance plan is active; wait for it to finish and reassess.")
	}
	recs:=map[string]CapacityRecommendation{}
	if a.config!=nil && a.config.Benchmark && a.config.CapacityBenchmark {
		for _,r:=range capacityRecommendations(a.capacityRuns,f.capacityTargetsLocked(now),now) {recs[r.Replica]=r}
	}
	type modelKey struct {pool,model string}
	models:=map[modelKey]map[string]int{}
	registered:=0
	minReady:=f.minimumReady()
	for _,r:=range f.replicas {
		v:=r.view
		origin:=""
		if r.origin!=nil {origin=r.origin.String()}
		e.Origins=append(e.Origins,ReadinessOrigin{v.ID,v.Pool,origin,r.visible()})
		if !r.visible() {out.Add("configuration",v.ID,"warning","Deployment profile is not registered; excluded from availability.");continue}
		registered++
		fresh:=freshAt(v.ObservedAt,now,freshness)
		reason:=f.replicaRoutingReason(r,now)
		if !fresh {reason="unready_or_stale"}
		if reason=="" && f.poolAtCapacity(v.Pool) {reason="pool_capacity"}
		switch {
		case !fresh:out.Add("health",v.ID,"unknown","Replica observation is missing, future-dated or older than 20 seconds.")
		case reason!="":out.Add("health",v.ID,"warning","Not currently eligible for admission: "+reason+".")
		default:out.Add("health",v.ID,"pass","Current admission gates allow traffic.")
		}
		switch {
		case !engines.Valid(v.Engine):out.Add("compatibility",v.ID,"blocker","Engine adapter is not registered.")
		case !fresh:out.Add("compatibility",v.ID,"unknown","No fresh engine capability observation.")
		case !v.Capabilities.Health || !v.Capabilities.Discovery || len(v.Models)==0:out.Add("compatibility",v.ID,"blocker","Health or exact model discovery is unavailable ("+v.Engine+").")
		case !v.Capabilities.Idle || !v.Metrics.IdleKnown():out.Add("compatibility",v.ID,"warning","Serving contract observed ("+v.Engine+"); safe idle evidence is unavailable.")
		default:out.Add("compatibility",v.ID,"pass","Health, model discovery and idle gauges observed ("+v.Engine+"); model-specific features are not tested.")
		}
		tuning:=f.replicaTuning(r)
		rec,ok:=recs[v.ID]
		switch {
		case !fresh || !ok || !exactModel(v.Models,rec.Model):out.Add("capacity",v.ID,"unknown","No current matching completed benchmark recommendation (24-hour limit, same replica definition and epoch).")
		case tuning.MaxInFlight==0 || tuning.MaxInFlight>rec.SuggestedMaxInFlight:
			out.Add("capacity",v.ID,"warning",fmt.Sprintf("Configured limit %d (0 = unlimited) exceeds measured recommendation %d for %s; run %s.",tuning.MaxInFlight,rec.SuggestedMaxInFlight,rec.Model,rec.RunID))
		default:out.Add("capacity",v.ID,"pass",fmt.Sprintf("Limit %d <= recommended %d for %s; run %s, measured prompt tokens %d–%d, %.1f tokens/s. Only this synthetic workload is covered.",tuning.MaxInFlight,rec.SuggestedMaxInFlight,rec.Model,rec.RunID,rec.PromptTokensMin,rec.PromptTokensMax,rec.MeasuredTokensPerSecond))
		}
		if fresh && ok && (len(v.Models)!=1 || !exactModel(v.Models,rec.Model)) {out.Add("capacity",v.ID+" / model coverage","unknown","Benchmark covers only its selected model; other advertised models need workload evidence.")}
		if !fresh {continue}
		seen:=map[string]bool{}
		for _,model:=range v.Models {
			if seen[model] {continue};seen[model]=true
			if model=="" || len(model)>512 {out.InventoryTruncated=true;continue}
			key:=modelKey{v.Pool,model}
			if _,ok:=models[key];!ok {
				if len(models)>=128 {out.InventoryTruncated=true;continue}
				models[key]=map[string]int{}
			}
			if reason=="" {models[key][v.Node]++}
		}
	}
	if registered==0 {out.Add("health","Replica fleet","unknown","No registered serving replicas.")}
	if len(models)==0 {out.Add("failover","Model inventory","unknown","No fresh exact-model advertisements.")}
	if out.InventoryTruncated {out.Add("failover","Model inventory","unknown","Model evidence exceeded report bounds; coverage is incomplete.")}
	for k,byNode:=range models {
		total,biggest:=0,0
		for _,n:=range byNode {total+=n;biggest=max(biggest,n)}
		m:=ReadinessModel{k.pool,k.model,total,len(byNode),total-biggest,minReady}
		out.Models=append(out.Models,m)
		subject:=k.pool+" / "+k.model
		switch {
		case total==0:out.Add("failover",subject,"blocker","No currently eligible replica for exact model.")
		case total<minReady:out.Add("failover",subject,"blocker",fmt.Sprintf("%d eligible replicas below minimum %d.",total,minReady))
		case len(byNode)<2 || m.SurvivingReplicas<minReady:out.Add("failover",subject,"warning",fmt.Sprintf("Loss of largest eligible node leaves %d replicas, minimum %d; %d eligible nodes.",m.SurvivingReplicas,minReady,len(byNode)))
		default:out.Add("failover",subject,"pass",fmt.Sprintf("%d eligible replicas on %d distinct node IDs; largest-node loss leaves %d replicas (minimum %d). Actual failover not exercised.",total,len(byNode),m.SurvivingReplicas,minReady))
		}
	}
	sort.Slice(out.Models,func(i,j int)bool{a,b:=out.Models[i],out.Models[j];if a.Pool!=b.Pool{return a.Pool<b.Pool};return a.Model<b.Model})
	sort.Slice(e.Origins,func(i,j int)bool{return e.Origins[i].ID<e.Origins[j].ID})
	f.mu.Unlock()
	a.mu.Unlock()
	if configPath=="" {
		out.Add("configuration","Version journal","warning","Versioned configuration is not enabled; review operator config and rollback procedure.")
	} else {
		b,err:=readConfigurationFile(configPath)
		f.mu.Lock()
		changed:=f.configFileHash!=configHash
		f.mu.Unlock()
		switch {
		case changed:out.Add("configuration","Version journal","unknown","Configuration changed during assessment; refresh.")
		case err!=nil || sha256.Sum256(b)!=configHash:out.Add("configuration","Version journal","blocker","Configuration journal is unreadable or differs from the loaded revision.")
		default:out.Add("configuration","Version journal","pass","Private persisted journal matches the loaded revision.")
		}
	}
	out.Finalize()
	return e
}
