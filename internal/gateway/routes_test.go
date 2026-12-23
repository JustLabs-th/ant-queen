package gateway

import (
	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/store"
	"context"
	"strings"
	"testing"
)

func TestFallbackPlan(t *testing.T) {
	req, err := provider.Decode([]byte(`{"model":"fast","messages":[{"role":"user","content":"hi"}],"max_tokens":40}`))
	if err != nil {
		t.Fatal(err)
	}
	primary := route{model: config.Model{Provider: "local", Fallbacks: []config.Fallback{{Alias: "restricted", Provider: "private"}, {Alias: "backup", Provider: "cloud"}}}}
	backup := config.Model{Provider: "cloud", Model: "target", MaxInputTokens: 1000, MaxOutputTokens: 100, InputUSDPerMillion: 2, OutputUSDPerMillion: 3}
	plan := func() []route {
		return planRoutes(t.Context(), req, store.Key{Models: []string{"fast", "backup"}, Budget: 10000}, primary, 2,
			func(_ context.Context, id string) (config.Model, error) {
				if id != "backup" {
					t.Fatal("unauthorized lookup", id)
				}
				return backup, nil
			}, func(_ context.Context, id string) (config.Provider, error) {
				if id != "cloud" {
					t.Fatal(id)
				}
				return config.Provider{Type: "anthropic", APIKey: "test"}, nil
			})
	}
	routes := plan()
	if len(routes) != 2 || routes[1].unit != 2120 || !strings.Contains(string(routes[1].body), `"model":"target"`) {
		t.Fatal(routes)
	}
	backup.Provider = "changed"
	if len(plan()) != 1 {
		t.Fatal("provider changed")
	}
	backup.Provider = "cloud"
	backup.MaxOutputTokens = 20
	if len(plan()) != 1 {
		t.Fatal("token limit")
	}
	backup.MaxOutputTokens = 100
	backup.InputUSDPerMillion = 0
	backup.OutputUSDPerMillion = 0
	if len(plan()) != 1 {
		t.Fatal("missing price")
	}
	primary.model.Fallbacks = nil
	if len(plan()) != 3 {
		t.Fatal("legacy retry count")
	}
}

func TestFallbackValidation(t *testing.T) {
	p := map[string]config.Provider{"p": {Type: "openai", BaseURL: "https://example.org/v1"}}
	m := config.Model{Provider: "p", Model: "a", MaxInputTokens: 100, MaxOutputTokens: 20}
	for _, names := range [][]string{{"a"}, {"b", "b"}, {"b", "c", "d"}} {
		m.Fallbacks = nil
		for _, name := range names {
			m.Fallbacks = append(m.Fallbacks, config.Fallback{Alias: name, Provider: "p"})
		}
		if config.ValidateModel("a", m, p) == nil {
			t.Fatal(names)
		}
	}
}
