package httptransport

import (
	"net/http"
	"slices"
	"sort"
	"strings"

	"ant-queen/internal/store"
)

// The Access page: one row per IdP group, saying what the group gets. Today that is tool access (may
// sign tools in) and the policies that apply to it; user roles and Admin UI roles join the row later
// (docs/worker-roles.md, "One page for a group: Access").

type accessRow struct {
	Name       string   `json:"name"`
	ToolAccess bool     `json:"tool_access"`
	Policies   []string `json:"policies"`
	// Listed is true when an Owner added the group to this page; false for a group known only because a
	// policy names it.
	Listed bool `json:"listed"`
}

type accessView struct {
	Rows []accessRow `json:"rows"`
	// Configured is whether any group has tool access. Until one has, signing a tool in needs a policy
	// match, as before the page existed.
	Configured bool `json:"configured"`
}

func (a *Admin) accessView(r *http.Request) (accessView, error) {
	groups, e := a.Store.AccessGroups(r.Context())
	if e != nil {
		return accessView{}, e
	}
	policies, e := a.Store.Policies(r.Context())
	if e != nil {
		return accessView{}, e
	}
	rows := map[string]*accessRow{}
	row := func(name string) *accessRow {
		if rows[name] == nil {
			rows[name] = &accessRow{Name: name, Policies: []string{}}
		}
		return rows[name]
	}
	view := accessView{}
	for _, g := range groups {
		x := row(g.Name)
		x.ToolAccess, x.Listed = g.ToolAccess, true
		view.Configured = view.Configured || g.ToolAccess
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
	view.Rows = make([]accessRow, 0, len(rows))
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

// PutAccess sets what a group gets (Owner). It adds the group to the page if it is not there.
func (a *Admin) PutAccess(w http.ResponseWriter, r *http.Request) {
	var in store.AccessGroup
	if !decode(w, r, &in) {
		return
	}
	names, e := cleanNames("name", []string{in.Name})
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	in.Name = names[0]
	target := in.Name
	if in.ToolAccess {
		target += " tool_access=on"
	} else {
		target += " tool_access=off"
	}
	if !a.audit(w, r, "access.put", target) {
		return
	}
	if a.Store.PutAccessGroup(r.Context(), in) != nil {
		http.Error(w, "access update failed", 503)
		return
	}
	a.Access(w, r)
}

// DeleteAccess removes a group from the page (Owner). Policies that name it are not touched.
func (a *Admin) DeleteAccess(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("name")), "/")
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}
	if !a.audit(w, r, "access.delete", name) {
		return
	}
	switch e := a.Store.DeleteAccessGroup(r.Context(), name); e {
	case nil:
		a.Access(w, r)
	case store.ErrNotFound:
		http.NotFound(w, r)
	default:
		http.Error(w, "access update failed", 503)
	}
}
