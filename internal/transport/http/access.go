package httptransport

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

// The Access page: one row per IdP group, saying what the group gets as a tool user: its tool roles and the
// policies (models and limits) that apply to it. Which groups may use tools at all is chosen under "Roles from
// SSO" on the Single sign-on page, next to the console roles (docs/worker-roles.md).

type accessRow struct {
	Name     string   `json:"name"`
	Policies []string `json:"policies"`
	// Roles are the tool roles this group maps to.
	Roles []string `json:"roles"`
	// Tools is whether the group is allowed to use tools (chosen under Roles from SSO).
	Tools bool `json:"tools"`
	// Listed is true when an Owner mapped the group to roles here; false for a group known only because a
	// policy names it or it is allowed to use tools.
	Listed bool `json:"listed"`
}

type accessView struct {
	Rows []accessRow `json:"rows"`
	// ToolsConfigured is whether any group is allowed to use tools. Until one is, signing a tool in needs a
	// policy match.
	ToolsConfigured bool `json:"tools_configured"`
}

func (a *Admin) accessView(r *http.Request) (accessView, error) {
	policies, e := a.Store.Policies(r.Context())
	if e != nil {
		return accessView{}, e
	}
	bound, e := a.Store.RoleBindings(r.Context(), "group")
	if e != nil {
		return accessView{}, e
	}
	var toolGroups []string
	if a.Auth != nil {
		toolGroups = a.Auth.ToolGroups(r.Context())
	}
	rows := map[string]*accessRow{}
	row := func(name string) *accessRow {
		if rows[name] == nil {
			rows[name] = &accessRow{Name: name, Policies: []string{}, Roles: []string{}}
		}
		return rows[name]
	}
	for g, roles := range bound {
		x := row(g)
		x.Roles, x.Listed = roles, true
	}
	for _, g := range toolGroups {
		row(strings.TrimPrefix(g, "/")).Tools = true
	}
	for _, p := range policies {
		if strings.HasPrefix(p.Name, "client:") {
			continue // service clients are not groups
		}
		applies := p.Groups
		if len(applies) == 0 {
			applies = []string{p.Name} // a policy with no list applies to the group named like it
		}
		for _, g := range applies {
			x := row(g)
			if !slices.Contains(x.Policies, p.Name) {
				x.Policies = append(x.Policies, p.Name)
			}
		}
	}
	view := accessView{ToolsConfigured: len(toolGroups) > 0, Rows: make([]accessRow, 0, len(rows))}
	for _, x := range rows {
		sort.Strings(x.Policies)
		view.Rows = append(view.Rows, *x)
	}
	sort.Slice(view.Rows, func(i, j int) bool { return view.Rows[i].Name < view.Rows[j].Name })
	return view, nil
}

// Access lists the groups and what each gets.
func (a *Admin) Access(w http.ResponseWriter, r *http.Request) {
	v, e := a.accessView(r)
	if e != nil {
		http.Error(w, "access unavailable", 503)
		return
	}
	respond(w, v)
}

// PutAccess sets the tool roles a group maps to (Owner). An empty list removes the mapping.
func (a *Admin) PutAccess(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string   `json:"name"`
		Roles []string `json:"roles"`
	}
	if !decode(w, r, &in) {
		return
	}
	names, e := cleanNames("name", []string{in.Name})
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if len(in.Roles) > 20 {
		http.Error(w, "at most 20 roles", 400)
		return
	}
	if !a.audit(w, r, "access.put", names[0]+" roles="+strings.Join(in.Roles, ",")) {
		return
	}
	switch e := a.Store.SetBindings(r.Context(), "group", names[0], in.Roles, identity.From(r.Context()).ID); {
	case errors.Is(e, store.ErrNotFound):
		http.Error(w, e.Error(), 400)
		return
	case e != nil:
		http.Error(w, "access update failed", 503)
		return
	}
	a.Access(w, r)
}
