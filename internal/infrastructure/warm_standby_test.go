package infrastructure

import (
	"testing"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

func TestDemandHistoryIsBoundedAndSpaced(t *testing.T) {
	var h demandHistory
	now := time.Now()
	h.record("p", DemandSample{At: now, Percent: 10})
	h.record("p", DemandSample{At: now.Add(time.Second), Percent: 99})
	if got := h.series("p"); len(got) != 1 || got[0].Percent != 10 {
		t.Fatalf("samples closer than the spacing must be dropped, got %+v", got)
	}
	for i := 1; i <= demandSampleLimit*3; i++ {
		h.record("p", DemandSample{At: now.Add(time.Duration(i) * demandSampleSpacing), Percent: float64(i)})
	}
	got := h.series("p")
	if len(got) > demandSampleLimit {
		t.Fatalf("history must stay bounded, got %d samples", len(got))
	}
	if span := got[len(got)-1].At.Sub(got[0].At); span > forecastWindow {
		t.Fatalf("history must not keep samples older than the window, span %v", span)
	}
}

func TestUtilizationPercentRejectsUnknownCapacity(t *testing.T) {
	if _, ok := utilizationPercent(3, 0); ok {
		t.Fatal("zero capacity is unknown, not 0% load")
	}
	if _, ok := utilizationPercent(-1, 4); ok {
		t.Fatal("negative load is invalid")
	}
	if got, ok := utilizationPercent(3, 4); !ok || got != 75 {
		t.Fatalf("expected 75, got %v %v", got, ok)
	}
}

func warmStandbyFleet(t *testing.T, now time.Time) (*Fleet, *replica, *replica) {
	t.Helper()
	zero := float64(0)
	build := func(id, state string) *replica {
		u, err := Origin("http://" + id + ":8000")
		if err != nil {
			t.Fatal(err)
		}
		return &replica{origin: u, spec: ReplicaConfig{ID: id, MaxInFlight: 4}, view: ReplicaView{
			ID: id, Pool: "coding", Node: id, State: state, Ready: true, Models: []string{"model"}, ObservedAt: now,
			Metrics: engines.Metrics{Running: &zero, Waiting: &zero}}}
	}
	a, b := build("a", "active"), build("b", "drained")
	return &Fleet{replicas: []*replica{a, b}, cordoned: map[string]bool{}}, a, b
}

func TestWarmStandbyViewReportsReadinessAndBlockers(t *testing.T) {
	now := time.Now().UTC()
	f, _, b := warmStandbyFleet(t, now)
	view := f.WarmStandbyView()
	if len(view.Pools) != 1 || view.Pools[0].Active != 1 || view.Pools[0].StandbyReady != 1 || !view.Pools[0].Standby[0].Ready {
		t.Fatalf("an idle ready drained replica is a ready standby, got %+v", view)
	}
	b.view.InFlight = 1
	if got := f.WarmStandbyView().Pools[0].Standby[0]; got.Ready || got.Reason != "not_idle" {
		t.Fatalf("a replica with work must not be ready, got %+v", got)
	}
	b.view.InFlight = 0
	b.view.ObservedAt = now.Add(-time.Hour)
	if got := f.WarmStandbyView().Pools[0].Standby[0]; got.Ready || got.Reason != "unready_or_stale" {
		t.Fatalf("a stale replica must not be ready, got %+v", got)
	}
	f.cordoned["b"] = true
	b.view.ObservedAt = now
	if got := f.WarmStandbyView().Pools[0].Standby[0]; got.Ready || got.Reason != "cordoned" {
		t.Fatalf("a cordoned replica must not be ready, got %+v", got)
	}
}

func TestWarmStandbyViewDoesNotChangeFleet(t *testing.T) {
	now := time.Now().UTC()
	f, a, b := warmStandbyFleet(t, now)
	f.WarmStandbyView()
	if a.view.State != "active" || b.view.State != "drained" || a.view.InFlight != 0 || b.view.InFlight != 0 {
		t.Fatal("the inventory must be read-only")
	}
}

func TestRecordDemandSkipsUnknownMetrics(t *testing.T) {
	now := time.Now().UTC()
	f, a, _ := warmStandbyFleet(t, now)
	a.view.InFlight = 2
	f.recordDemand(now)
	if got := f.demand.series("coding"); len(got) != 1 || got[0].Percent != 50 {
		t.Fatalf("expected one 50%% sample, got %+v", got)
	}
	a.view.Metrics.Running = nil
	f.recordDemand(now.Add(time.Minute))
	if got := f.demand.series("coding"); len(got) != 1 {
		t.Fatalf("unknown metrics must not be recorded as zero load, got %+v", got)
	}
}
