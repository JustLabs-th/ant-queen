package httptransport

import (
	"net/http"
	"sync/atomic"
)

// Draining answers /readyz with 503 once draining is set, so load balancers send no new requests to a gateway
// that is shutting down while the ones it already has finish. Everything else is served as usual.
func Draining(draining *atomic.Bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/readyz" && draining.Load() {
				http.Error(w, "shutting down", http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
