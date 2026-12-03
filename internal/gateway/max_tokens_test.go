package gateway

import (
	"testing"

	"ant-queen/internal/config"
)

func TestARequestWithoutAnOutputBudgetGetsTheModelsDefault(t *testing.T) {
	for _, c := range []struct {
		name  string
		model config.Model
		want  int64
	}{
		{"the operator's default", config.Model{MaxOutputTokens: 16384, DefaultMaxTokens: 8192}, 8192},
		{"no default stated", config.Model{MaxOutputTokens: 16384}, 1024},
		{"a small model cap", config.Model{MaxOutputTokens: 512}, 512},
		{"a default above the cap", config.Model{MaxOutputTokens: 4096, DefaultMaxTokens: 8192}, 4096},
	} {
		if got := unstatedMaxTokens(c.model); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}
