package httptransport

import (
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

func (a *Admin) ChangeImpact(w http.ResponseWriter, r *http.Request) {
	kind, name := r.URL.Query().Get("kind"), r.URL.Query().Get("name")
	if kind == "pool" {
		a.poolImpact(w, r, name)
		return
	}
	if name == "" || (kind != "model" && kind != "provider" && kind != "policy") {
		http.Error(w, "Choose a provider, model alias or policy.", 400)
		return
	}
	groups, err := a.Store.ChangeImpact(r.Context(), kind, name)
	if err != nil {
		http.Error(w, "Could not load dependencies.", 503)
		return
	}
	reason := ""
	switch kind {
	case "provider":
		if _, ok := a.Config.Providers[name]; ok {
			reason = "This provider is managed in the operator configuration."
		} else if groups["aliases"].Count > 0 {
			reason = "Move the model aliases to another provider first."
		}
	case "model":
		if _, ok := a.Config.Models[name]; ok {
			reason = "Remove the alias from the operator configuration first."
		} else if groups["policies"].Count+groups["backups"].Count > 0 {
			reason = "Remove this alias from the listed policies and fallback routes first."
		}
	case "policy":
		if groups["keys"].Count > 0 {
			reason = "Replace and revoke the linked keys before deleting this policy."
		}
	}
	respond(w, map[string]any{"groups": groups, "delete_blocker": reason})
}

// poolImpact is what loses a route when a pool stops serving: everything linked to the providers that send
// requests to it.
func (a *Admin) poolImpact(w http.ResponseWriter, r *http.Request, pool string) {
	if !infrastructureID.MatchString(pool) {
		http.Error(w, "Choose a pool.", 400)
		return
	}
	providers, _, err := a.providerMap(r.Context())
	if err != nil {
		http.Error(w, "Could not load dependencies.", 503)
		return
	}
	controller, _ := infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL"))
	names := poolProviders(controller, pool, providers)
	groups, err := a.Store.ChangeImpact(r.Context(), "provider", names...)
	if err != nil {
		http.Error(w, "Could not load dependencies.", 503)
		return
	}
	if len(names) > 0 {
		groups["providers"] = store.ImpactGroup{Count: len(names), Names: names[:min(len(names), 10)]}
	}
	respond(w, map[string]any{"groups": groups, "delete_blocker": ""})
}

// poolProviders names the providers that send requests to a managed pool, in order.
func poolProviders(controller *url.URL, pool string, providers map[string]config.Provider) []string {
	names := []string{}
	for _, name := range slices.Sorted(maps.Keys(providers)) {
		if target, ok := managedPoolRoute(controller, providers[name]); ok && target == pool {
			names = append(names, name)
		}
	}
	return names
}
