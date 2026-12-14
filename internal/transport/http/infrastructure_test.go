package httptransport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ant-queen/internal/infrastructure"
)

func TestInfrastructureDisabled(t *testing.T) {
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", "")
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", "")
	w := httptest.NewRecorder()
	infrastructureHandler()(w, httptest.NewRequest(http.MethodGet, "/nodes", nil))
	var result infrastructure.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Enabled || w.Code != 200 {
		t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
	}
}

func TestInfrastructureProxy(t *testing.T) {
	token := strings.Repeat("x", 32)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nodes" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" {
			t.Error("unexpected upstream request")
		}
		_, _ = w.Write([]byte("{\"enabled\":true,\"nodes\":[]}"))
	}))
	defer s.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", s.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", token)
	r := httptest.NewRequest(http.MethodGet, "/nodes", nil)
	r.Header.Set("Authorization", "Bearer browser")
	r.Header.Set("Cookie", "private=value")
	w := httptest.NewRecorder()
	infrastructureHandler()(w,r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "\"enabled\":true") { t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String()) }
}
