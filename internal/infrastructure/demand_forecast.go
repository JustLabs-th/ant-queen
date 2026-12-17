package infrastructure

import (
	"math"
	"sort"
	"time"
)

// A forecast is a bounded, read-only estimate from recent utilization samples.
// It never changes routing: it only tells the operator whether a warm standby
// is likely to be needed soon.
const (
	forecastWindow         = 15 * time.Minute
	forecastHorizon        = 5 * time.Minute
	forecastMinSamples     = 6
	forecastMinSpan        = 3 * time.Minute
	forecastTrendPerMinute = 1.0 // utilization percentage points per minute
	forecastMaxPercent     = 200.0
)

// DemandSample is pool utilization as a percentage of admitted capacity.
type DemandSample struct {
	At      time.Time
	Percent float64
}

type DemandForecast struct {
	State            string  `json:"state"` // insufficient, steady, rising or falling
	Samples          int     `json:"samples"`
	SlopePerMinute   float64 `json:"slope_percent_per_minute"`
	CurrentPercent   float64 `json:"current_percent"`
	ProjectedPercent float64 `json:"projected_percent"`
	HorizonMinutes   int     `json:"horizon_minutes"`
}

// ForecastDemand fits a straight line to the samples of the last window. With
// too few samples, too short a span or invalid values it says "insufficient"
// instead of guessing.
func ForecastDemand(samples []DemandSample, now time.Time) DemandForecast {
	out := DemandForecast{State: "insufficient", HorizonMinutes: int(forecastHorizon / time.Minute)}
	recent := make([]DemandSample, 0, len(samples))
	for _, s := range samples {
		if s.At.After(now) || now.Sub(s.At) > forecastWindow {
			continue
		}
		if math.IsNaN(s.Percent) || math.IsInf(s.Percent, 0) || s.Percent < 0 {
			return out
		}
		recent = append(recent, s)
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].At.Before(recent[j].At) })
	out.Samples = len(recent)
	if len(recent) < forecastMinSamples || recent[len(recent)-1].At.Sub(recent[0].At) < forecastMinSpan {
		return out
	}
	first := recent[0].At
	var sumX, sumY, sumXX, sumXY float64
	for _, s := range recent {
		x := s.At.Sub(first).Minutes()
		sumX, sumY, sumXX, sumXY = sumX+x, sumY+s.Percent, sumXX+x*x, sumXY+x*s.Percent
	}
	n := float64(len(recent))
	denominator := n*sumXX - sumX*sumX
	if denominator <= 0 {
		return out
	}
	slope := (n*sumXY - sumX*sumY) / denominator
	intercept := (sumY - slope*sumX) / n
	last := recent[len(recent)-1].At.Sub(first).Minutes()
	current := min(max(intercept+slope*last, 0), forecastMaxPercent)
	out.SlopePerMinute = slope
	out.CurrentPercent = current
	out.ProjectedPercent = min(max(current+slope*forecastHorizon.Minutes(), 0), forecastMaxPercent)
	switch {
	case slope >= forecastTrendPerMinute:
		out.State = "rising"
	case slope <= -forecastTrendPerMinute:
		out.State = "falling"
	default:
		out.State = "steady"
	}
	return out
}
