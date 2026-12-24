package httptransport

import (
	"net/http"
	"sync/atomic"
)

// Draining answers /readyz with 503 once draining is set, so load balancers send no new requests to a gateway
// that is shutting down. Reject new inference on connections still open during
// shutdown while allowing previously admitted streams to finish.
func Draining(draining *atomic.Bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/readyz" && draining.Load() {
				http.Error(w, "shutting down", http.StatusServiceUnavailable)
				return
			}
			if draining.Load() && r.Method == http.MethodPost && (r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/v1/responses") {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "1")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":"gateway_draining","message":"Gateway is shutting down. Retry shortly."}}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
