package infrastructure

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"

	"ant-queen/internal/infrastructure/engines"
)

// Handler exposes distinct management and inference credentials. No management
// credential is accepted for inference, and vice versa.
func Handler(c *Collector, f *Fleet, managementToken, routingToken string) http.Handler {
	mux := http.NewServeMux()
	authorize := func(token string, h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if len(token) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		}
	}
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /nodes", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, c.Snapshot())
	}))
	mux.HandleFunc("GET /engines", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, engines.Registry())
	}))
	mux.HandleFunc("GET /replicas", authorize(managementToken, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, f.Views())
	}))
	mux.HandleFunc("POST /replicas/{id}/{action}", authorize(managementToken, func(w http.ResponseWriter, r *http.Request) {
		status, err := f.Action(r.PathValue("id"), r.PathValue("action"))
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]bool{"accepted": true})
	}))
	if routingToken != managementToken {
		mux.HandleFunc("POST /pools/{pool}/v1/chat/completions", authorize(routingToken, func(w http.ResponseWriter, r *http.Request) {
			f.Route(w, r, r.PathValue("pool"))
		}))
	}
	return mux
}
