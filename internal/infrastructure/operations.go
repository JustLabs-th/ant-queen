package infrastructure

import (
	"errors"
	"math"
	"net/http"
	"regexp"
	"sort"
	"time"
)

const (
	headerSampleLimit=256
	headerSampleWindow=5*time.Minute
)

type headerObservation struct {
	at time.Time
	ms float64
}

// Each configured pool keeps bounded aggregate diagnostics only. No request
// bodies, model IDs, credentials, customer metadata or raw engine errors.
type poolHeaderStats struct {
	Successful,RateLimited,ClientErrors,ServerErrors,Other,TransportErrors,CallerEnded uint64
	samples [headerSampleLimit]headerObservation
	next int
}

func (f *Fleet) recordRouteOutcome(pool string,status int,callerEnded bool,elapsed time.Duration,at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stats:=f.routingStats[pool]
	if stats==nil {return}
	h:=&stats.Headers
	switch {
	case status>=200 && status<300:
		h.Successful++
		if elapsed>=0 {
			h.samples[h.next]=headerObservation{at:at,ms:float64(elapsed)/float64(time.Millisecond)}
			h.next=(h.next+1)%headerSampleLimit
		}
	case status==429:h.RateLimited++
	case status>=400 && status<500:h.ClientErrors++
	case status>=500 && status<600:h.ServerErrors++
	case status!=0:h.Other++
	case callerEnded:h.CallerEnded++
	default:h.TransportErrors++
	}
}

type PoolOperations struct {
	Pool string `json:"pool"`
	InFlight int `json:"in_flight"`
	Admitted uint64 `json:"admitted"`
	Rejected uint64 `json:"rejected"`
	CapacityRejected uint64 `json:"capacity_rejected"`
	SuccessfulHeaders uint64 `json:"successful_headers"`
	RateLimited uint64 `json:"rate_limited"`
	ClientErrors uint64 `json:"client_errors"`
	ServerErrors uint64 `json:"server_errors"`
	OtherHeaders uint64 `json:"other_headers"`
	TransportErrors uint64 `json:"transport_errors"`
	CallerEnded uint64 `json:"caller_ended"`
	LatencySamples int `json:"latency_samples"`
	P50HeaderMS *float64 `json:"p50_header_ms"`
	P95HeaderMS *float64 `json:"p95_header_ms"`
}

func (f *Fleet) poolOperations(now time.Time) []PoolOperations {
	out:=[]PoolOperations{}
	if f==nil {return out}
	type snapshot struct {view PoolOperations;headers poolHeaderStats}
	f.mu.Lock()
	snapshots:=make([]snapshot,0,len(f.routingStats))
	for pool,s:=range f.routingStats {
		h:=s.Headers
		snapshots=append(snapshots,snapshot{PoolOperations{Pool:pool,InFlight:f.poolInFlight(pool),
			Admitted:s.Admitted,Rejected:s.Rejected,CapacityRejected:s.CapacityRejected,
			SuccessfulHeaders:h.Successful,RateLimited:h.RateLimited,ClientErrors:h.ClientErrors,
			ServerErrors:h.ServerErrors,OtherHeaders:h.Other,TransportErrors:h.TransportErrors,CallerEnded:h.CallerEnded},h})
	}
	f.mu.Unlock()
	for _,s:=range snapshots {
		v:=s.view
		values:=make([]float64,0,headerSampleLimit)
		for _,observation:=range s.headers.samples {
			if freshAt(observation.at,now,headerSampleWindow) {values=append(values,observation.ms)}
		}
		sort.Float64s(values)
		v.LatencySamples=len(values)
		if len(values)>0 {
			p50:=values[int(math.Ceil(.50*float64(len(values))))-1];v.P50HeaderMS=&p50
		}
		// Avoid implying a tail estimate from just a handful of observations.
		if len(values)>=20 {
			p95:=values[int(math.Ceil(.95*float64(len(values))))-1];v.P95HeaderMS=&p95
		}
		out=append(out,v)
	}
	sort.Slice(out,func(i,j int)bool{return out[i].Pool<out[j].Pool})
	return out
}

type Incident struct {
	Alert
	Runbook []string `json:"runbook"`
	Latest *Point `json:"latest,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
	Unit string `json:"unit,omitempty"`
}

type OperationsView struct {
	Enabled bool `json:"enabled"`
	ObservedAt time.Time `json:"observed_at"`
	LastSampleAt *time.Time `json:"last_sample_at,omitempty"`
	SamplingStale bool `json:"sampling_stale"`
	HistoryStorageError string `json:"history_storage_error,omitempty"`
	Incidents []Incident `json:"incidents"`
	Pools []PoolOperations `json:"pools"`
	// Starts, stops and restarts, newest first. They do not depend on analytics.
	ServiceOperations []Operation `json:"service_operations"`
	JournalPersistent bool `json:"journal_persistent"`
	JournalError string `json:"journal_error,omitempty"`
	Active int `json:"active"`
	Unacknowledged int `json:"unacknowledged"`
	Critical int `json:"critical"`
	HeaderWindowSeconds int `json:"header_window_seconds"`
	HeaderSampleLimit int `json:"header_sample_limit"`
}

func incidentSeverity(rule string) string {
	switch rule {
	case "node_unavailable","replica_unready","node_engine_unavailable","gpu_temperature":return "critical"
	default:return "warning"
	}
}

// Fixed advice, never executable commands or an assumption of root cause.
func incidentRunbook(rule string) []string {
	switch rule {
	case "node_unavailable":return []string{"Check the node's last observation, network reachability and SSH host-key configuration.","Inspect power, hardware and collector logs. Verify available replicas before any maintenance."}
	case "replica_unready":return []string{"Inspect model discovery, engine health and engine logs on the configured node.","Use routing preview to inspect eligible replicas; drain and confirm no active requests before lifecycle operations."}
	case "node_engine_unavailable":return []string{"Verify the configured engine origin, API credential and health/model discovery.","Inspect engine logs locally; confirm the engine is intended to be running."}
	case "gpu_temperature":return []string{"Compare the peak measured GPU temperature with the operator threshold and hardware guidance.","Inspect cooling, airflow and workload; use planned drain before maintenance."}
	case "memory_pressure":return []string{"Check unified host memory on GB10 or peak GPU memory on a discrete GPU node.","Inspect model and KV allocation; compare with measured capacity before changing concurrency."}
	case "telemetry_degraded":return []string{"Inspect missing CPU, memory or GPU readings and the collector's SSH diagnostics.","Verify tool/driver availability and access; missing telemetry does not mean zero utilization."}
	case "kv_pressure":return []string{"Review the replica's KV cache ratio, context length, queue depth and in-flight requests.","Compare capacity benchmark evidence before changing limits; do not terminate active requests."}
	case "queue_pressure":return []string{"Compare waiting/running requests, pool rejections and ready replicas.","Review measured capacity and routing preview before adjusting admission limits."}
	default:return []string{"Review current observations and existing diagnostics."}
	}
}

func (a *Analytics) operationsIncident(alert Alert,stale bool) Incident {
	v:=Incident{Alert:alert,Runbook:incidentRunbook(alert.Rule)}
	if alert.State=="firing" {
		if stale {v.Observation="unknown"}
		// Only expose the latest sample for a current incident, not for a
		// historic occurrence or changed registry revision.
		if !stale {
			points:=a.points[a.key(alert.Series.Kind,alert.Series.ID)]
			if len(points)>0 && points[len(points)-1].At.Equal(alert.EvaluatedAt) {
				p:=points[len(points)-1]
				v.Latest=&p
			}
		}
	}
	switch alert.Rule {
	case "gpu_temperature":v.Threshold=&a.config.TemperatureC;v.Unit="°C"
	case "kv_pressure":v.Threshold=&a.config.KVRatio;v.Unit="ratio"
	case "memory_pressure":v.Threshold=&a.config.MemoryPressureRatio;v.Unit="ratio"
	case "queue_pressure":v.Threshold=&a.config.WaitingRequests;v.Unit="requests"
	}
	return v
}

func (a *Analytics) OperationsView(f *Fleet) OperationsView {
	now:=time.Now().UTC()
	v:=OperationsView{ObservedAt:now,Incidents:[]Incident{},Pools:[]PoolOperations{},HeaderWindowSeconds:int(headerSampleWindow/time.Second),HeaderSampleLimit:headerSampleLimit}
	a.mu.Lock()
	v.Enabled=a.config!=nil
	if v.Enabled {
		v.HistoryStorageError=a.storageError
		v.SamplingStale=!freshAt(a.lastSampleAt,now,2*historyInterval)
		if !a.lastSampleAt.IsZero() {at:=a.lastSampleAt;v.LastSampleAt=&at}
		for _,track:=range a.alerts {
			if track.alert.State!="firing" {continue}
			v.Active++
			if track.alert.AcknowledgedAt==nil {v.Unacknowledged++}
			if track.alert.Severity=="critical" {v.Critical++}
			v.Incidents=append(v.Incidents,a.operationsIncident(track.alert,v.SamplingStale))
		}
		sort.Slice(v.Incidents,func(i,j int)bool{
			x,y:=v.Incidents[i],v.Incidents[j]
			if x.Severity!=y.Severity {return x.Severity=="critical"}
			if (x.AcknowledgedAt==nil)!=(y.AcknowledgedAt==nil) {return x.AcknowledgedAt==nil}
			if !x.Since.Equal(y.Since) {return x.Since.Before(y.Since)}
			return x.IncidentID<y.IncidentID
		})
		for _,alert:=range a.events {v.Incidents=append(v.Incidents,a.operationsIncident(alert,false))}
	}
	a.mu.Unlock()
	if v.Enabled {v.Pools=f.poolOperations(now)}
	v.ServiceOperations=f.Operations()
	v.JournalPersistent,v.JournalError=f.journalStatus()
	return v
}

var incidentID=regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
func ValidIncidentID(id string) bool {return incidentID.MatchString(id)}

func (a *Analytics) AcknowledgeIncident(id string) (int,error) {
	if !ValidIncidentID(id) {return http.StatusBadRequest,errors.New("invalid incident ID")}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.config==nil {return http.StatusConflict,errors.New("analytics disabled")}
	for _,track:=range a.alerts {
		if track.alert.IncidentID!=id {continue}
		if track.alert.State!="firing" {return http.StatusConflict,errors.New("incident is resolved")}
		if track.alert.AcknowledgedAt==nil {now:=time.Now().UTC();track.alert.AcknowledgedAt=&now}
		return http.StatusOK,nil
	}
	for _,alert:=range a.events {
		if alert.IncidentID==id {return http.StatusConflict,errors.New("incident is resolved")}
	}
	return http.StatusNotFound,errors.New("incident not found")
}
