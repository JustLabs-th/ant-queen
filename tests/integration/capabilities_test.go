package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ant-queen/internal/infrastructure"
)

func TestCapabilitiesAdminProxy(t *testing.T) {
	token := strings.Repeat("m", 32)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/capabilities" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected controller request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unauthorized", 401)
			return
		}
		_ = json.NewEncoder(w).Encode(infrastructure.CapabilitiesView{Enabled: true, Nodes: []infrastructure.NodeCapabilities{
			{NodeID: "gpu-lab", Mode: infrastructure.ModeMonitor},
		}})
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", token)
	f := newFixture(t, nil)
	for _, owner := range []bool{false, true} {
		status, b, _ := f.call("GET", "/admin/api/infrastructure/capabilities", "", "", owner)
		var view infrastructure.CapabilitiesView
		if status != 200 || json.Unmarshal(b, &view) != nil || !view.Enabled || len(view.Nodes) != 1 {
			t.Fatalf("list: %d %s", status, b)
		}
		status, b, _ = f.call("GET", "/admin/api/infrastructure/nodes/gpu-lab/capabilities", "", "", owner)
		var node infrastructure.NodeCapabilities
		if status != 200 || json.Unmarshal(b, &node) != nil || node.Actions["start"].Reason != "profile_missing" {
			t.Fatalf("one machine: %d %s", status, b)
		}
	}
	if status, _, _ := f.call("GET", "/admin/api/infrastructure/nodes/gone/capabilities", "", "", true); status != 404 {
		t.Fatalf("unknown machine: %d", status)
	}
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", "")
	if status, b, _ := f.call("GET", "/admin/api/infrastructure/capabilities", "", "", false); status != 200 || !strings.Contains(string(b), `"enabled":false`) {
		t.Fatalf("no controller: %d %s", status, b)
	}
}
