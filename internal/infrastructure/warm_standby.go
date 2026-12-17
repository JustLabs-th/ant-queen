package infrastructure

import (
	"sort"
	"time"
)

// Warm standby inventory is read-only. It reports how much load a pool carries,
// where that load is heading, and which drained replicas could take traffic
// now. It never resumes, drains or probes anything.
const (
	demandSampleSpacing = 20 * time.Second
	demandSampleLimit   = int(forecastWindow/demandSampleSpacing) + 2
)

// demandHistory keeps a short, bounded series of utilization samples per pool.
type demandHistory struct{ pools map[string][]DemandSample }

func (h *demandHistory) record(pool string, sample DemandSample) {
	series := h.pools[pool]
	if n := len(series); n > 0 && sample.At.Sub(series[n-1].At) < demandSampleSpacing {
		return
	}
	series = append(series, sample)
	start := 0
	for start < len(series) && sample.At.Sub(series[start].At) > forecastWindow {
		start++
	}
	series = series[start:]
	if len(series) > demandSampleLimit {
		series = series[len(series)-demandSampleLimit:]
	}
	if h.pools == nil {
		h.pools = map[string][]DemandSample{}
	}
	h.pools[pool] = append([]DemandSample(nil), series...)
}

func (h *demandHistory) series(pool string) []DemandSample { return h.pools[pool] }

// utilizationPercent is load over capacity. Unknown or zero capacity is not
// zero load, so it yields no sample.
func utilizationPercent(load, capacity float64) (float64, bool) {
	if capacity <= 0 || load < 0 {
		return 0, false
	}
	return 100 * load / capacity, true
}

type StandbyReplica struct {
	Replica string `json:"replica"`
	Node    string `json:"node"`
	Ready   bool   `json:"ready"`
	Reason  string `json:"reason,omitempty"`
}

type WarmStandbyPool struct {
	Pool                string           `json:"pool"`
	Active              int              `json:"active"`
	StandbyReady        int              `json:"standby_ready"`
	StrictQualification bool             `json:"strict_qualification"`
	Forecast            DemandForecast   `json:"forecast"`
	Standby             []StandbyReplica `json:"standby"`
}

type WarmStandbyView struct {
	SchemaVersion int               `json:"schema_version"`
	Pools         []WarmStandbyPool `json:"pools"`
}

// recordDemand samples every pool that has active replicas reporting load.
func (f *Fleet) recordDemand(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	load, capacity := map[string]float64{}, map[string]float64{}
	unknown := map[string]bool{}
	for _, r := range f.replicas {
		v := r.view
		if !r.visible() || v.State != "active" {
			continue
		}
		if !freshAt(v.ObservedAt, now, freshness) || !validGauge(v.Metrics.Running, false) {
			unknown[v.Pool] = true
			continue
		}
		load[v.Pool] += max(float64(v.InFlight), *v.Metrics.Running)
		capacity[v.Pool] += float64(f.replicaTuning(r).MaxInFlight)
	}
	for pool := range capacity {
		if unknown[pool] {
			continue
		}
		if percent, ok := utilizationPercent(load[pool], capacity[pool]); ok {
			f.demand.record(pool, DemandSample{At: now, Percent: percent})
		}
	}
}

func (f *Fleet) WarmStandbyView() WarmStandbyView {
	out := WarmStandbyView{SchemaVersion: 1, Pools: []WarmStandbyPool{}}
	if f == nil {
		return out
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now().UTC()
	pools := map[string]*WarmStandbyPool{}
	for _, r := range f.replicas {
		v := r.view
		if !r.visible() {
			continue
		}
		p := pools[v.Pool]
		if p == nil {
			p = &WarmStandbyPool{Pool: v.Pool, Standby: []StandbyReplica{}, StrictQualification: f.strictScheduling(v.Pool) != nil}
			pools[v.Pool] = p
		}
		switch v.State {
		case "active":
			p.Active++
		case "drained":
			candidate := *r
			candidate.view.State = "active"
			reason := f.replicaRoutingReason(&candidate, now)
			if reason == "" && !(v.InFlight == 0 && v.Metrics.Idle()) {
				reason = "not_idle"
			}
			p.Standby = append(p.Standby, StandbyReplica{Replica: v.ID, Node: v.Node, Ready: reason == "", Reason: reason})
			if reason == "" {
				p.StandbyReady++
			}
		}
	}
	for pool, p := range pools {
		p.Forecast = ForecastDemand(f.demand.series(pool), now)
		sort.Slice(p.Standby, func(i, j int) bool { return p.Standby[i].Replica < p.Standby[j].Replica })
		out.Pools = append(out.Pools, *p)
	}
	sort.Slice(out.Pools, func(i, j int) bool { return out.Pools[i].Pool < out.Pools[j].Pool })
	return out
}
