package httptransport

import (
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

// withGatewayEvidence adds what only the gateway knows: engines it calls directly, and
// providers that would keep sending requests to a service after its pool is drained.
func withGatewayEvidence(view infrastructure.CapabilitiesView, registered []store.EngineProvider, providers map[string]config.Provider) infrastructure.CapabilitiesView {
	engines := make([]infrastructure.EngineEvidence, 0, len(registered))
	for _, p := range registered {
		engines = append(engines, infrastructure.EngineEvidence{Name: p.Name, Node: p.Node, Engine: p.Kind})
	}
	direct := func(origin string) string {
		target, err := infrastructure.Origin(origin)
		if err != nil {
			return ""
		}
		return directProvider(target, providers)
	}
	nodes := make([]infrastructure.NodeCapabilities, 0, len(view.Nodes))
	for _, n := range view.Nodes {
		n = n.WithEngines(engines).WithDirectProviders(direct)
		for i := range n.Services {
			n.Services[i].Origin = "" // private address, only needed for the comparison above
		}
		nodes = append(nodes, n)
	}
	view.Nodes = nodes
	return view
}

// directProvider names the first provider, by name, that calls this engine without its
// pool, or "" when there is none.
func directProvider(target *url.URL, providers map[string]config.Provider) string {
	for _, name := range slices.Sorted(maps.Keys(providers)) {
		if u, err := url.Parse(providers[name].BaseURL); err == nil && infrastructure.SameEndpoint(target, u) {
			return name
		}
	}
	return ""
}

func (a *Admin) readCapabilities(w http.ResponseWriter, r *http.Request) (infrastructure.CapabilitiesView, bool) {
	w.Header().Set("Cache-Control", "no-store")
	view := infrastructure.CapabilitiesView{Nodes: []infrastructure.NodeCapabilities{}}
	if os.Getenv("QUEEN_INFRASTRUCTURE_URL") == "" {
		return view, true
	}
	if deploymentRead(r.Context(), "/capabilities", &view) != nil || view.Nodes == nil {
		http.Error(w, "infrastructure controller unavailable, or older than this gateway", http.StatusBadGateway)
		return view, false
	}
	registered, err := a.Store.EngineProviders(r.Context())
	if err != nil {
		http.Error(w, "engine catalog unavailable", http.StatusServiceUnavailable)
		return view, false
	}
	providers, _, err := a.providerMap(r.Context())
	if err != nil {
		http.Error(w, "provider catalog unavailable", http.StatusServiceUnavailable)
		return view, false
	}
	return withGatewayEvidence(view, registered, providers), true
}

func (a *Admin) infrastructureCapabilities(w http.ResponseWriter, r *http.Request) {
	if view, ok := a.readCapabilities(w, r); ok {
		respond(w, view)
	}
}

func (a *Admin) infrastructureNodeCapabilities(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !infrastructureID.MatchString(id) {
		http.Error(w, "invalid node ID", http.StatusBadRequest)
		return
	}
	view, ok := a.readCapabilities(w, r)
	if !ok {
		return
	}
	for _, n := range view.Nodes {
		if n.NodeID == id {
			respond(w, n)
			return
		}
	}
	http.Error(w, "node is not monitored", http.StatusNotFound)
}
