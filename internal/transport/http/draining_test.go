package httptransport

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDrainingRejectsNewInference(t *testing.T) {
	var draining atomic.Bool
	h := Draining(&draining)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	status := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code
	}
	if status("/readyz") != 200 {
		t.Fatal("ready before draining")
	}
	draining.Store(true)
	for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
		if rec.Code != 503 || rec.Header().Get("Retry-After") != "1" {
			t.Fatal(path, rec.Code)
		}
	}
	if status("/readyz") != 503 {
		t.Fatal("/readyz must fail while draining")
	}
	if status("/v1/models") != 200 || status("/healthz") != 200 {
		t.Fatal("other routes keep working while draining")
	}
}
