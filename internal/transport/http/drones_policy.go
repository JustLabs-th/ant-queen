package httptransport

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"ant-queen/internal/identity"

	"ant-queen/internal/store"
)

type dronesPolicyPreviewRow struct {
	Role    string                     `json:"role"`
	ToolSet string                     `json:"tool_set"`
	Preview store.CodexPolicyMigration `json:"preview"`
}

func (a *Admin) DronesPolicyPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	settings, err := a.Store.Settings(ctx)
	if err != nil {
		http.Error(w, "settings unavailable", http.StatusServiceUnavailable)
		return
	}
	roles, err := a.Store.Roles(ctx)
	if err != nil {
		http.Error(w, "roles unavailable", http.StatusServiceUnavailable)
		return
	}
	toolSets, err := a.Store.ToolSets(ctx)
	if err != nil {
		http.Error(w, "tool sets unavailable", http.StatusServiceUnavailable)
		return
	}
	specs := make(map[string]store.ToolSpec, len(toolSets))
	for _, toolSet := range toolSets {
		specs[toolSet.Name] = toolSet.Spec
	}
	preview := func(access *store.RoleAccess) store.CodexPolicyMigration {
		return store.PreviewDronesPolicy(settings, access)
	}
	rows := make([]dronesPolicyPreviewRow, 0, len(roles))
	for _, role := range roles {
		spec, found := specs[role.ToolSet]
		rows = append(rows, dronesPolicyPreviewRow{
			Role: role.Name, ToolSet: role.ToolSet,
			Preview: preview(&store.RoleAccess{Tools: found, Spec: spec}),
		})
	}
	drafts, err := a.Store.DronesPolicyDrafts(ctx)
	if err != nil {
		http.Error(w, "Drones policy drafts unavailable", http.StatusServiceUnavailable)
		return
	}
	// Roles that give tools but are not in the published release: their people get no Drones policy until an
	// Owner publishes again.
	unpublished := []string{}
	if settings.DronesPolicy != nil {
		unpublished = settings.DronesPolicy.Unpublished(toolRoleNames(roles, toolSets))
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, struct {
		Company     store.CodexPolicyMigration         `json:"company"`
		Drafts      map[string]store.DronesPolicyDraft `json:"drafts"`
		Active      bool                               `json:"active"`
		Unpublished []string                           `json:"unpublished"`
		Roles       []dronesPolicyPreviewRow           `json:"roles"`
	}{Company: preview(nil), Roles: rows, Drafts: drafts, Active: settings.DronesPolicy != nil, Unpublished: unpublished})
}

// PutDronesPolicyDraft does not change active policy.
func (a *Admin) PutDronesPolicyDraft(w http.ResponseWriter, r *http.Request) {
	a.writeDronesPolicyDraft(w, r, false)
}

func (a *Admin) ConfirmDronesPolicyDraft(w http.ResponseWriter, r *http.Request) {
	a.writeDronesPolicyDraft(w, r, true)
}

func (a *Admin) writeDronesPolicyDraft(w http.ResponseWriter, r *http.Request, confirm bool) {
	var input struct {
		Role   string            `json:"role"`
		Policy store.CodexPolicy `json:"policy"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Policy.WritableRoots == nil {
		input.Policy.WritableRoots = []string{}
	}
	if input.Policy.Commands.Rules == nil {
		input.Policy.Commands.Rules = []store.CodexCommandRule{}
	}
	if err := store.ValidateDronesPolicy(input.Policy); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	scope := "company"
	if input.Role != "" {
		roles, err := a.Store.Roles(r.Context())
		if err != nil {
			http.Error(w, "roles unavailable", http.StatusServiceUnavailable)
			return
		}
		if !slices.ContainsFunc(roles, func(role store.Role) bool { return role.Name == input.Role }) {
			http.Error(w, "role not found", http.StatusNotFound)
			return
		}
		scope = "role:" + input.Role
	}
	if confirm {
		matched, err := a.Store.ConfirmDronesPolicyDraft(r.Context(), scope, input.Policy, identity.From(r.Context()).ID, r.Header.Get("X-Request-ID"))
		if err != nil {
			http.Error(w, "could not confirm the Drones policy draft", http.StatusServiceUnavailable)
			return
		}
		if !matched {
			http.Error(w, "the saved draft changed; reload before confirming", http.StatusConflict)
			return
		}
		respond(w, input.Policy)
		return
	}
	if err := a.Store.SaveDronesPolicyDraft(r.Context(), scope, input.Policy, identity.From(r.Context()).ID, r.Header.Get("X-Request-ID")); err != nil {
		http.Error(w, "could not save the Drones policy draft", http.StatusServiceUnavailable)
		return
	}
	respond(w, input.Policy)
}

// PublishDronesPolicy activates a reviewed company and role snapshot.
func (a *Admin) PublishDronesPolicy(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Policies map[string]store.CodexPolicy `json:"policies"`
		Decision string                       `json:"decision"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Decision = strings.TrimSpace(input.Decision)
	if input.Decision == "" || len(input.Decision) > 2000 {
		http.Error(w, "provide a migration decision of up to 2000 bytes", http.StatusBadRequest)
		return
	}
	for _, policy := range input.Policies {
		if err := store.ValidateDronesPolicy(policy); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	err := a.Store.PublishDronesPolicy(r.Context(), input.Policies, input.Decision, identity.From(r.Context()).ID, r.Header.Get("X-Request-ID"))
	switch {
	case errors.Is(err, store.ErrDronesPolicyReviewChanged):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, "could not activate Drones policy", http.StatusServiceUnavailable)
	default:
		if a.Link != nil {
			// Sessions on workers run under the policy they were opened with; end those the release changed.
			a.Link.RecheckPolicies()
		}
		respond(w, map[string]bool{"active": true})
	}
}
