package infrastructure

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"strings"
	"time"
)

// AnalyticsConfig is optional. The operator enables sampling explicitly and
// chooses a controller-owned local file for persistence, if desired.
type AnalyticsConfig struct {
	HistoryPath string `json:"history_path,omitempty"`
	TemperatureC float64 `json:"temperature_c,omitempty"`
	KVRatio float64 `json:"kv_ratio,omitempty"`
	WaitingRequests float64 `json:"waiting_requests,omitempty"`
	MemoryPressureRatio float64 `json:"memory_pressure_ratio,omitempty"`
	Benchmark bool `json:"benchmark,omitempty"`
	CapacityBenchmark bool `json:"capacity_benchmark,omitempty"`
}
func (c *AnalyticsConfig) defaults() error {
	if c == nil { return nil }
	if c.CapacityBenchmark && !c.Benchmark { return errors.New("capacity benchmark requires benchmark opt-in") }
	if c.HistoryPath != "" && (!filepath.IsAbs(c.HistoryPath) || filepath.Clean(c.HistoryPath) != c.HistoryPath || c.HistoryPath == "/") {
		return errors.New("analytics history_path must be an absolute file path")
	}
	if c.TemperatureC == 0 { c.TemperatureC = 85 }
	if c.KVRatio == 0 { c.KVRatio = .9 }
	if c.WaitingRequests == 0 { c.WaitingRequests = 16 }
	if c.MemoryPressureRatio == 0 { c.MemoryPressureRatio = .95 }
	if c.TemperatureC < 1 || c.TemperatureC > 150 || c.KVRatio <= 0 || c.KVRatio > 1 || c.WaitingRequests < 1 || c.WaitingRequests > 100000 ||
		math.IsNaN(c.TemperatureC) || math.IsNaN(c.KVRatio) || math.IsNaN(c.WaitingRequests) || !validGauge(&c.MemoryPressureRatio,true) || c.MemoryPressureRatio<=0 {
		return errors.New("invalid analytics thresholds")
	}
	return nil
}

const (
	historyInterval = time.Minute
	historyRetention = 24*time.Hour
	historyLimit = 1440
	historyFileLimit = 64<<20
)
type Point struct {
	At time.Time `json:"at"`
	Status string `json:"status"`
	CPU *float64 `json:"cpu_pct"`
	Memory *float64 `json:"memory_pct"`
	MemoryPressure *float64 `json:"memory_pressure_ratio,omitempty"`
	MemoryPressureKind string `json:"memory_pressure_kind,omitempty"`
	GPU *float64 `json:"gpu_pct"`
	Temperature *float64 `json:"temperature_c"`
	Running *float64 `json:"running_requests"`
	Waiting *float64 `json:"waiting_requests"`
	KV *float64 `json:"kv_cache_ratio"`
	Generated *float64 `json:"generated_tokens_total"`
	InFlight *int `json:"in_flight"`
}
type Series struct {
	Kind string `json:"kind"`
	ID string `json:"id"`
}
type Alert struct {
	IncidentID string `json:"incident_id"`
	Severity string `json:"severity"`
	Observation string `json:"observation"`
	EvaluatedAt time.Time `json:"evaluated_at"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
	Series Series `json:"series"`
	Rule string `json:"rule"`
	Message string `json:"message"`
	State string `json:"state"`
	Since time.Time `json:"since"`
	Updated time.Time `json:"updated"`
}
type alertTrack struct {
	alert Alert
	bad int
}
type AnalyticsView struct {
	Enabled bool `json:"enabled"`
	BenchmarkEnabled bool `json:"benchmark_enabled"`
	Persistent bool `json:"persistent"`
	StorageError string `json:"storage_error,omitempty"`
	Series []Series `json:"series"`
	Alerts []Alert `json:"alerts"`
	Benchmarks []Benchmark `json:"benchmarks"`
}
type Analytics struct {
	mu sync.Mutex
	config *AnalyticsConfig
	series map[string]Series
	managed map[string]string
	points map[string][]Point
	alerts map[string]*alertTrack
	events []Alert
	storageError string
	lastSampleAt time.Time
	replicaNodes map[string]bool
	benchmarks []Benchmark
	capacityRuns []CapacityRun
	benchmarkRunning bool
	lastBenchmark time.Time
}
func seriesKey(kind,id string) string { return kind+"/"+id }

func NewAnalytics(c Config, registries ...*NodeRegistry) (*Analytics,error) {
	a := &Analytics{series:map[string]Series{},managed:map[string]string{},points:map[string][]Point{},alerts:map[string]*alertTrack{},events:[]Alert{},benchmarks:[]Benchmark{},replicaNodes:map[string]bool{}}
	if c.Analytics == nil { return a,nil }
	cfg := *c.Analytics
	if err:=cfg.defaults(); err!=nil { return nil,err }
	a.config=&cfg
	for _, n:=range c.Nodes { a.series[seriesKey("node",n.ID)]=Series{Kind:"node",ID:n.ID} }
	for _, r:=range allReplicaSpecs(c) { a.series[seriesKey("replica",r.ID)]=Series{Kind:"replica",ID:r.ID}; a.replicaNodes[r.Node]=true }
	if len(registries)>0 { a.syncManaged(registries[0].Samples()) }
	if cfg.HistoryPath != "" {
		if err:=a.load(); err!=nil { return nil,fmt.Errorf("load analytics history: %w",err) }
	}
	return a,nil
}
func (a *Analytics) load() error {
	f,err:=os.Open(a.config.HistoryPath)
	if errors.Is(err,os.ErrNotExist) { return nil }
	if err!=nil { return err }
	defer f.Close()
	b,err:=io.ReadAll(io.LimitReader(f,historyFileLimit+1))
	if err!=nil || len(b)>historyFileLimit { return errors.New("history read failed or exceeds limit") }
	var disk map[string][]Point
	if json.Unmarshal(b, &disk) != nil || disk == nil {
		return errors.New("invalid history file")
	}
	now:=time.Now().UTC()
	for k,v:=range disk {
		if _,ok:=a.series[k]; !ok { continue }
		last:=time.Time{}
		for _,p:=range v {
			if p.At.After(now) || !p.At.After(last) || p.At.Before(now.Add(-historyRetention)) { continue }
			a.points[k]=append(a.points[k],p)
			last=p.At
		}
		a.points[k]=trimPoints(a.points[k],now)
	}
	return nil
}
func trimPoints(v []Point, now time.Time) []Point {
	i:=0
	for i<len(v) && v[i].At.Before(now.Add(-historyRetention)) { i++ }
	if len(v)-i>historyLimit { i=len(v)-historyLimit }
	return append([]Point(nil),v[i:]...)
}
func (a *Analytics) save() {
	if a.config.HistoryPath=="" { return }
	a.mu.Lock()
	// Clone slices while locked; never hold the state lock over disk I/O.
	disk:=make(map[string][]Point,len(a.points))
	for k,v:=range a.points { disk[k]=append([]Point(nil),v...) }
	a.mu.Unlock()
	err:=writeHistory(a.config.HistoryPath,disk)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.storageError=""
	if err!=nil { a.storageError="history persistence failed; inspect controller storage" }
}
func writeHistory(path string,disk map[string][]Point) error {
	b,err:=json.Marshal(disk)
	if err!=nil { return err }
	if len(b)>historyFileLimit { return errors.New("history exceeds file limit") }
	f,err:=os.CreateTemp(filepath.Dir(path),".queen-history-*")
	if err!=nil { return err }
	defer os.Remove(f.Name())
	if _,err=f.Write(b); err!=nil { f.Close(); return err }
	if err=f.Sync(); err!=nil { f.Close(); return err }
	if err=f.Close(); err!=nil { return err }
	return os.Rename(f.Name(),path)
}

func (a *Analytics) View() AnalyticsView {
	a.mu.Lock()
	defer a.mu.Unlock()
	v:=AnalyticsView{Enabled:a.config!=nil,Series:[]Series{},Alerts:[]Alert{},Benchmarks:append([]Benchmark{},a.benchmarks...),StorageError:a.storageError}
	if a.config==nil { return v }
	v.BenchmarkEnabled=a.config.Benchmark
	v.Persistent=a.config.HistoryPath!=""
	for _,s:=range a.series { v.Series=append(v.Series,s) }
	sort.Slice(v.Series,func(i,j int)bool{return seriesKey(v.Series[i].Kind,v.Series[i].ID)<seriesKey(v.Series[j].Kind,v.Series[j].ID)})
	for _,t:=range a.alerts { if t.alert.State=="firing" { v.Alerts=append(v.Alerts,t.alert) } }
	sort.Slice(v.Alerts,func(i,j int)bool{return seriesKey(v.Alerts[i].Series.Kind,v.Alerts[i].Series.ID)+v.Alerts[i].Rule<seriesKey(v.Alerts[j].Series.Kind,v.Alerts[j].Series.ID)+v.Alerts[j].Rule})
	v.Alerts=append(v.Alerts,a.events...)
	return v
}
func (a *Analytics) History(kind,id string) ([]Point,bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	k:=a.key(kind,id)
	_,ok:=a.series[k]
	return append([]Point{},a.points[k]...),ok
}
func maxMetric(old,next *float64) *float64 {
	if next!=nil && (old==nil || *next>*old) { return next }
	return old
}
func (a *Analytics) record(now time.Time,nodes []Sample,replicas []ReplicaView) {
	if a.config==nil { return }
	a.mu.Lock()
	defer a.mu.Unlock()
	if !now.After(a.lastSampleAt) { return }
	a.lastSampleAt=now
	a.syncManaged(nodes)
	for _,n:=range nodes {
		p:=Point{At:now,Status:n.Status}
		if n.Status!="stale" && n.Status!="offline" && n.Status!="pending" {
			p.CPU=n.CPU
			if n.MemoryTotal!=nil && n.MemoryUsed!=nil && *n.MemoryTotal>0 {
				v:=100 * (*n.MemoryUsed) / (*n.MemoryTotal)
				p.Memory=&v
			}
			for _,g:=range n.GPUs { p.GPU=maxMetric(p.GPU,g.Utilization); p.Temperature=maxMetric(p.Temperature,g.Temperature) }
			if n.Engine!=nil && n.Engine.Status=="ready" { p.Running,p.Waiting,p.KV,p.Generated=n.Engine.Running,n.Engine.Waiting,n.Engine.KVCache,n.Engine.GeneratedTokens }
		}
		pressure,known:=pressureOf(n,now)
		if known {p.MemoryPressure=&pressure.Ratio;p.MemoryPressureKind=pressure.Kind}
		a.appendPoint("node",n.ID,p)
		a.evaluate("node",n.ID,"node_unavailable","Node offline or stale",n.Status!="pending",n.Status=="offline"||n.Status=="stale",now)
		a.evaluate("node",n.ID,"gpu_temperature","GPU temperature exceeds threshold",validGauge(p.Temperature,false),validGauge(p.Temperature,false) && *p.Temperature>=a.config.TemperatureC,now)
		// Hardware telemetry degradation is distinct from an offline host.
		a.evaluate("node",n.ID,"telemetry_degraded","Node telemetry is incomplete",n.Status=="online"||n.Status=="degraded",n.Status=="degraded",now)
		a.evaluate("node",n.ID,"memory_pressure","Node memory pressure exceeds threshold",known,known && pressure.Ratio>=a.config.MemoryPressureRatio,now)
		// A configured replica already has lifecycle-aware health alerts. Do
		// not double-report its intentional engine stop as a node incident.
		if !a.replicaNodes[n.ID] {
			engineKnown:=n.Engine!=nil && n.Status=="online" && (n.Engine.Status=="ready"||n.Engine.Status=="unavailable")
			a.evaluate("node",n.ID,"node_engine_unavailable","Monitored engine is unavailable",engineKnown,engineKnown && n.Engine.Status=="unavailable",now)
		}
	}
	seenReplicas:=map[string]bool{}
	for _,r:=range replicas {
		seenReplicas[r.ID]=true
		p:=Point{At:now,Status:r.State,InFlight:&r.InFlight}
		if r.State=="active" && !r.Ready { p.Status="unready" }
		if r.Ready { p.Running,p.Waiting,p.KV,p.Generated=r.Metrics.Running,r.Metrics.Waiting,r.Metrics.KVCache,r.Metrics.GeneratedTokens }
		a.appendPoint("replica",r.ID,p)
		a.evaluate("replica",r.ID,"replica_unready","Active replica is not ready",true,r.State=="active" && !r.Ready,now)
		// Intentional drain/stop resolves load alerts; absent observations on active engines do not.
		active:=r.State=="active"
		a.evaluate("replica",r.ID,"kv_pressure","KV cache exceeds threshold",!active||validGauge(p.KV,true),active&&validGauge(p.KV,true)&&*p.KV>=a.config.KVRatio,now)
		a.evaluate("replica",r.ID,"queue_pressure","Waiting requests exceed threshold",!active||validGauge(p.Waiting,false),active&&validGauge(p.Waiting,false)&&*p.Waiting>=a.config.WaitingRequests,now)
	}
	for _,series:=range a.series {
		if series.Kind!="replica" || seenReplicas[series.ID] { continue }
		a.appendPoint("replica",series.ID,Point{At:now,Status:"unregistered"})
		for _,rule:=range []string{"replica_unready","kv_pressure","queue_pressure"} {
			a.evaluate("replica",series.ID,rule,"",true,false,now)
		}
	}
}
func (a *Analytics) appendPoint(kind,id string,p Point) {
	k:=a.key(kind,id)
	if _,ok:=a.series[k]; !ok { return }
	v:=a.points[k]
	if len(v)>0 && !p.At.After(v[len(v)-1].At) { return }
	a.points[k]=trimPoints(append(v,p),p.At)
}
func (a *Analytics) evaluate(kind,id,rule,message string,known,bad bool,now time.Time) {
	base:=a.key(kind,id)
	k:=base+"/"+rule
	s,ok:=a.series[base]
	if !ok { return }
	t:=a.alerts[k]
	if t==nil { t=&alertTrack{}; a.alerts[k]=t }
	if t.alert.State=="firing" {
		t.alert.EvaluatedAt=now
		switch {
		case !known:t.alert.Observation="unknown"
		case bad:t.alert.Observation="breaching"
		default:t.alert.Observation="cleared"
		}
	}
	if !known { t.bad=0; return }
	if bad {
		if t.bad<2 {t.bad++}
		if t.alert.State=="firing" { t.alert.Updated=now; return }
		if t.bad>=2 {
			t.alert=Alert{IncidentID:rand.Text(),Severity:incidentSeverity(rule),Observation:"breaching",EvaluatedAt:now,Series:s,Rule:rule,Message:message,State:"firing",Since:now,Updated:now}
		}
		return
	}
	t.bad=0
	if t.alert.State=="firing" {
		t.alert.State="resolved"
		t.alert.Updated=now
		a.events=append([]Alert{t.alert},a.events...)
		if len(a.events)>128 { a.events=a.events[:128] }
	}
}
func (a *Analytics) Run(ctx context.Context,c *Collector,f *Fleet) {
	if a.config==nil { return }
	t:=time.NewTicker(historyInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done(): return
		case now:=<-t.C:
			a.record(now.UTC(),c.Snapshot().Nodes,f.Views())
			a.save()
		}
	}
}

// Each saved registry revision has its own lineage, so deleting or changing an
// IP cannot attribute previous hardware history to a different machine.
// Caller holds a.mu (or is constructing the unpublished Analytics).
func (a *Analytics) key(kind,id string) string {
	if kind=="node" { if key,ok:=a.managed[id];ok {return key} }
	return seriesKey(kind,id)
}
func (a *Analytics) syncManaged(nodes []Sample) {
	next:=map[string]string{}
	for _,n:=range nodes {
		if validRevision(n.registryRevision) {next[n.ID]="managed/"+n.ID+"/"+n.registryRevision}
	}
	for id,key:=range a.managed {
		if next[id]==key {continue}
		delete(a.series,key)
		delete(a.points,key)
		for k:=range a.alerts {if strings.HasPrefix(k,key+"/") {delete(a.alerts,k)}}
		events:=a.events[:0]
		for _,e:=range a.events {if e.Series.Kind!="node" || e.Series.ID!=id {events=append(events,e)}}
		a.events=events
	}
	for id,key:=range next {a.series[key]=Series{Kind:"node",ID:id}}
	a.managed=next
}
