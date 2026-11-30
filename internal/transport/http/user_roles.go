package httptransport

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

// User roles: what a person may make an agent do. Owners create them, map identity-provider groups to
// them, choose the defaults and assign them by hand; Admins can read it all (docs/worker-roles.md).

type userRolesView struct {
	Roles    []store.UserRole `json:"roles"`
	Defaults struct {
		Member string `json:"member"`
		Admin  string `json:"admin"`
	} `json:"defaults"`
	// Used maps a role name to how many groups and people hold it.
	Used map[string]int `json:"used"`
}

func (a *Admin) userRolesView(r *http.Request) (userRolesView, error) {
	var v userRolesView
	roles, e := a.Store.UserRoles(r.Context())
	if e != nil {
		return v, e
	}
	v.Roles = roles
	cfg, e := a.Store.Settings(r.Context())
	if e != nil {
		return v, e
	}
	v.Defaults.Member, v.Defaults.Admin = cfg.DefaultRole(false), cfg.DefaultRole(true)
	v.Used = map[string]int{}
	for _, kind := range []string{"group", "user"} {
		b, e := a.Store.RoleBindings(r.Context(), kind)
		if e != nil {
			return v, e
		}
		for _, rs := range b {
			for _, role := range rs {
				v.Used[role]++
			}
		}
	}
	return v, nil
}

// UserRoles lists the roles, the defaults and how much each role is used.
func (a *Admin) UserRoles(w http.ResponseWriter, r *http.Request) {
	v, e := a.userRolesView(r)
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	respond(w, v)
}

// PutUserRole creates or changes a role (Owner).
func (a *Admin) PutUserRole(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var in store.UserRole
	if !decode(w, r, &in) {
		return
	}
	in.Name = name
	if !store.ValidLabel(name) || len(in.Description) > 500 {
		http.Error(w, "a role name is letters, digits, dot, dash and underscore; the description is at most 500 characters", 400)
		return
	}
	in.Spec.Normalize()
	if e := in.Spec.Validate(); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if !a.audit(w, r, "user_role.put", name) {
		return
	}
	switch e := a.Store.PutUserRole(r.Context(), in); {
	case errors.Is(e, store.ErrBuiltinRole):
		http.Error(w, e.Error()+"; copy it under another name", 409)
		return
	case e != nil:
		http.Error(w, "role update failed", 503)
		return
	}
	a.UserRoles(w, r)
}

// DeleteUserRole removes a role of the Owner's own (Owner). A role that is a default cannot go.
func (a *Admin) DeleteUserRole(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	cfg, e := a.Store.Settings(r.Context())
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	if cfg.DefaultRole(false) == name || cfg.DefaultRole(true) == name {
		http.Error(w, "this role is a default; choose another default first", 409)
		return
	}
	if !a.audit(w, r, "user_role.delete", name) {
		return
	}
	switch e := a.Store.DeleteUserRole(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(e, store.ErrBuiltinRole):
		http.Error(w, e.Error(), 409)
		return
	case e != nil:
		http.Error(w, "role update failed", 503)
		return
	}
	a.UserRoles(w, r)
}

// PutRoleDefaults chooses the role for a person who has none (Owner): one for members, one for admins.
func (a *Admin) PutRoleDefaults(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Member *string `json:"member"`
		Admin  *string `json:"admin"`
	}
	if !decode(w, r, &in) {
		return
	}
	type change struct{ key, role string }
	var changes []change
	for key, v := range map[string]*string{store.DefaultRoleMemberKey: in.Member, store.DefaultRoleAdminKey: in.Admin} {
		if v == nil {
			continue
		}
		role := strings.TrimSpace(*v)
		if role != "" {
			if _, e := a.Store.UserRole(r.Context(), role); e != nil {
				http.Error(w, "no such role: "+role, 400)
				return
			}
		}
		changes = append(changes, change{key, role})
	}
	if len(changes) == 0 {
		http.Error(w, "give member, admin or both", 400)
		return
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].key < changes[j].key })
	for _, c := range changes {
		if !a.audit(w, r, "user_role.default", c.key+"="+c.role) {
			return
		}
		var v any = c.role
		if c.role == "" {
			v = nil
		}
		if a.Store.SetSetting(r.Context(), c.key, v) != nil {
			http.Error(w, "roles unavailable", 503)
			return
		}
	}
	a.UserRoles(w, r)
}

// PreviewUserRoles says what a person in the given groups would get (Admin). It changes nothing.
func (a *Admin) PreviewUserRoles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Groups []string `json:"groups"`
		Admin  bool     `json:"admin"`
	}
	if !decode(w, r, &in) {
		return
	}
	groups, e := cleanNames("groups", in.Groups)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	out, e := a.Store.ResolveRoles(r.Context(), "", groups, in.Admin)
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	respond(w, out)
}

// PutPersonRoles assigns roles to one person by hand (Owner). An empty list returns them to what their
// groups and the defaults give.
func (a *Admin) PutPersonRoles(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Roles []string `json:"roles"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Roles) > 20 {
		http.Error(w, "at most 20 roles", 400)
		return
	}
	var one int
	if e := a.Store.DB.QueryRow(r.Context(), `SELECT 1 FROM users WHERE id=$1`, id).Scan(&one); e != nil {
		http.NotFound(w, r)
		return
	}
	if !a.audit(w, r, "user_role.assign", "user:"+id+" roles:"+strings.Join(in.Roles, ",")) {
		return
	}
	switch e := a.Store.SetBindings(r.Context(), "user", id, in.Roles, identity.From(r.Context()).ID); {
	case errors.Is(e, store.ErrNotFound):
		http.Error(w, e.Error(), 400)
		return
	case e != nil:
		http.Error(w, "role update failed", 503)
		return
	}
	a.PersonRoles(w, r)
}

// PersonRoles reports one person's roles and where each came from (Admin).
func (a *Admin) PersonRoles(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var role string
	if e := a.Store.DB.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1`, id).Scan(&role); e != nil {
		http.NotFound(w, r)
		return
	}
	var groups []string
	if raw, _, e := a.Store.LastClaims(r.Context(), id); e == nil && len(raw) > 0 {
		var snap struct {
			Groups []string `json:"groups"`
		}
		if json.Unmarshal(raw, &snap) == nil {
			groups = snap.Groups
		}
	}
	out, e := a.Store.ResolveRoles(r.Context(), id, groups, role == identity.RoleOwner || role == identity.RoleAdmin)
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	respond(w, out)
}
