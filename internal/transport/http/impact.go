package httptransport

import "net/http"

func (a *Admin) ChangeImpact(w http.ResponseWriter, r *http.Request) {
	kind, name := r.URL.Query().Get("kind"), r.URL.Query().Get("name")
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
