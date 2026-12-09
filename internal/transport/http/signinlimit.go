package httptransport

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"ant-queen/internal/quota"
)

// signInLimit bounds what one client address may send, per minute, to an endpoint that works before anyone is
// authenticated: starting a device sign-in stores a grant, enrolment checks a token, and none of them has a key
// to apply a quota to.
func signInLimit(q *quota.Limiter, perMinute int, trustForwarded bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ok, e := q.Allow(r.Context(), "signin:"+r.URL.Path+":"+clientAddress(r, trustForwarded), perMinute)
			if e != nil {
				http.Error(w, "sign-in is unavailable right now; try again shortly", http.StatusServiceUnavailable)
				return
			}
			if !ok {
				// In OAuth's words: a tool polling for its sign-in (RFC 8628) reads slow_down as "wait longer"
				// and keeps going, where any other answer would end the sign-in.
				w.Header().Set("Retry-After", "60")
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "slow_down", "error_description": "Too many sign-in requests from this address; wait a minute and try again."})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// clientAddress is the address a request came from: the connection's, or behind a trusted proxy the last entry of
// X-Forwarded-For, which that proxy added (earlier entries are whatever the client sent).
func clientAddress(r *http.Request, trustForwarded bool) string {
	if trustForwarded {
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			parts := strings.Split(v, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		return r.RemoteAddr
	}
	return host
}
