package httptransport

import (
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

func TestGatewayEvidenceChangesWhatMayBeOffered(t *testing.T) {
	allowed := map[string]infrastructure.ActionCapability{"stop": {Allowed: true}, "drain": {Allowed: true}}
	view := infrastructure.CapabilitiesView{Enabled: true, Nodes: []infrastructure.NodeCapabilities{
		{NodeID: "watched", Mode: infrastructure.ModeMonitor},
		{NodeID: "lab", Mode: infrastructure.ModeManaged, Services: []infrastructure.ServiceCapability{
			{ID: "coding", Source: "fleet", Managed: true, Origin: "http://192.0.2.10:8000", Actions: allowed},
		}},
	}}
	registered := []store.EngineProvider{{Name: "spark-qwen", Node: "watched", Kind: "vllm"}}
	pool := map[string]config.Provider{"pool": {BaseURL: "http://controller:4190/pools/coding/v1"}}

	out := withGatewayEvidence(view, registered, pool)
	if !out.Enabled || out.Nodes[0].Mode != infrastructure.ModeExternal || out.Nodes[0].Actions["stop"].Allowed {
		t.Fatalf("a directly called engine must be external: %+v", out.Nodes[0])
	}
	if lab := out.Nodes[1]; !lab.Actions["stop"].Allowed || lab.Services[0].Origin != "" {
		t.Fatalf("a pool provider is not a bypass, and the address stays private: %+v", lab)
	}

	pool["legacy"] = config.Provider{BaseURL: "http://192.0.2.10:8000/v1"}
	out = withGatewayEvidence(view, registered, pool)
	if lab := out.Nodes[1]; lab.Actions["stop"].Reason != "direct_provider" || !lab.Actions["drain"].Allowed {
		t.Fatalf("a direct provider must block stop, as the action route does: %+v", lab.Actions)
	}
}
