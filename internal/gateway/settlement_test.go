package gateway

import (
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/store"
)

func TestCompleteChargesOnlyWhatIsKnown(t *testing.T) {
	model := config.Model{InputUSDPerMillion: 1, OutputUSDPerMillion: 2}
	for _, c := range []struct {
		name      string
		usage     provider.Usage
		uncertain int64
		status    string
		cost      int64
	}{
		{"reported", provider.Usage{Input: 10, Output: 4, Known: true}, 0, "reported", 18},
		{"after an uncertain attempt", provider.Usage{Input: 10, Output: 4, Known: true}, 100, "partially_estimated", 118},
		{"not reported", provider.Usage{}, 100, "unknown", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := store.Request{State: "failed", UsageStatus: "unknown"}
			complete(&r, c.usage, model, c.uncertain)
			if r.State != "completed" || r.UsageStatus != c.status || r.Cost != c.cost {
				t.Fatalf("%+v", r)
			}
		})
	}
}
