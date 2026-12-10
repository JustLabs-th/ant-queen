package httptransport

import (
	"net/http"

	"github.com/go-chi/chi/v5/middleware"
)

// rechecking runs h and, when it changed something, has the worker link check every connected person's access and
// Codex policy again at once. What a person may do on a worker comes from the Drones policy, roles, tool sets,
// their role bindings and their worker access, so a change to any of them ends the sessions it affects now
// rather than at the person's next request.
func (a *Admin) rechecking(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		recorded := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		h(recorded, r)
		if a.Link != nil && recorded.Status() < http.StatusBadRequest {
			a.Link.RecheckPolicies()
		}
	}
}
