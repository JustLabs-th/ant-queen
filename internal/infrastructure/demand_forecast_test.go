package infrastructure

import (
	"math"
	"testing"
	"time"
)

func demandSeries(now time.Time, count int, step time.Duration, percent func(i int) float64) []DemandSample {
	out := make([]DemandSample, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, DemandSample{At: now.Add(-time.Duration(count-1-i) * step), Percent: percent(i)})
	}
	return out
}

func TestForecastDemandRisingProjectsAhead(t *testing.T) {
	now := time.Now()
	got := ForecastDemand(demandSeries(now, 10, time.Minute, func(i int) float64 { return 40 + 5*float64(i) }), now)
	if got.State != "rising" || math.Abs(got.SlopePerMinute-5) > .01 {
		t.Fatalf("expected rising at 5 points per minute, got %+v", got)
	}
	if math.Abs(got.CurrentPercent-85) > .01 || math.Abs(got.ProjectedPercent-110) > .01 {
		t.Fatalf("expected 85%% now and 110%% projected, got %+v", got)
	}
}

func TestForecastDemandSteadyAndFalling(t *testing.T) {
	now := time.Now()
	if got := ForecastDemand(demandSeries(now, 10, time.Minute, func(int) float64 { return 50 }), now); got.State != "steady" {
		t.Fatalf("flat load must be steady, got %+v", got)
	}
	got := ForecastDemand(demandSeries(now, 10, time.Minute, func(i int) float64 { return 90 - 4*float64(i) }), now)
	if got.State != "falling" || got.ProjectedPercent < 0 {
		t.Fatalf("expected falling and a non-negative projection, got %+v", got)
	}
}

func TestForecastDemandNeedsEnoughEvidence(t *testing.T) {
	now := time.Now()
	for name, samples := range map[string][]DemandSample{
		"none":      nil,
		"too few":   demandSeries(now, forecastMinSamples-1, time.Minute, func(i int) float64 { return float64(i) }),
		"too short": demandSeries(now, 10, 10*time.Second, func(i int) float64 { return float64(i) }),
		"too old":   demandSeries(now.Add(-time.Hour), 10, time.Minute, func(i int) float64 { return float64(i) }),
		"negative":  demandSeries(now, 10, time.Minute, func(i int) float64 { return float64(i) - 5 }),
		"not a number": demandSeries(now, 10, time.Minute, func(i int) float64 {
			if i == 3 {
				return math.NaN()
			}
			return 10
		}),
	} {
		if got := ForecastDemand(samples, now); got.State != "insufficient" {
			t.Fatalf("%s: expected insufficient, got %+v", name, got)
		}
	}
}

func TestForecastDemandIsBounded(t *testing.T) {
	now := time.Now()
	got := ForecastDemand(demandSeries(now, 10, time.Minute, func(i int) float64 { return 100 * float64(i+1) }), now)
	if got.ProjectedPercent > forecastMaxPercent || got.CurrentPercent > forecastMaxPercent {
		t.Fatalf("forecast must be clamped to %v, got %+v", forecastMaxPercent, got)
	}
}

func TestForecastDemandIgnoresFutureSamplesAndOrder(t *testing.T) {
	now := time.Now()
	samples := demandSeries(now, 10, time.Minute, func(i int) float64 { return 40 + 5*float64(i) })
	samples = append(samples, DemandSample{At: now.Add(time.Hour), Percent: 1})
	samples[0], samples[5] = samples[5], samples[0]
	if got := ForecastDemand(samples, now); got.State != "rising" || got.Samples != 10 {
		t.Fatalf("future samples must be ignored and order must not matter, got %+v", got)
	}
}
