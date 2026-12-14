package httptransport

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"

	"ant-queen/internal/infrastructure"
)

// The collector is optional and only this admin read endpoint can reach it. Neither clients nor
// inference requests can choose a target URL. Do not forward browser headers, cookies or credentials.
func infrastructureHandler() http.HandlerFunc {
	origin := os.Getenv("QUEEN_INFRASTRUCTURE_URL")
	token := os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	client := infrastructure.Client(5*time.Second)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if origin == "" {
			respond(w, infrastructure.Snapshot{Enabled:false, Nodes:[]infrastructure.Sample{}})
			return
		}
		u, err := infrastructure.Origin(origin)
		if err != nil || len(token) < 32 {
			http.Error(w, "infrastructure collector configuration invalid", http.StatusServiceUnavailable)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String()+"/nodes", nil)
		if err != nil {
			http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			http.Error(w, "infrastructure collector unavailable", http.StatusBadGateway)
			return
		}
		var snapshot infrastructure.Snapshot
		d := json.NewDecoder(io.LimitReader(res.Body, 1<<20))
		if err := d.Decode(&snapshot); err != nil {
			http.Error(w, "invalid infrastructure response", http.StatusBadGateway)
			return
		}
		respond(w, snapshot)
	}
}
