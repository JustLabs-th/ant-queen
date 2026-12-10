package httptransport

import (
	"context"
	"slices"
	"testing"

	"ant-queen/internal/store"
)

func TestCompanyDenyRulesAreConnectorRulesOnly(t *testing.T) {
	a := &Admin{} // no default model is set, so the store is not consulted
	got, err := a.cleanClient(context.Background(), store.ClientSettings{DenyRules: []string{" mcp(github) ", "mcp(github)", "", "mcp(mail__send)"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.DenyRules, []string{"mcp(github)", "mcp(mail__send)"}) {
		t.Errorf("rules are trimmed and deduplicated: %v", got.DenyRules)
	}
	for _, rule := range []string{"shell(curl *)", "read(**/.env)", "rm -rf"} {
		if _, err := a.cleanClient(context.Background(), store.ClientSettings{DenyRules: []string{rule}}); err == nil {
			t.Errorf("%q is refused: the Drones policy decides what Codex may do", rule)
		}
	}
}
