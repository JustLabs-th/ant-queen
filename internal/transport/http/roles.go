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

// Roles (docs/worker-roles.md): tool sets, policies and console access bundled into roles, and the groups and
// people who have them. Owners change all of it; Admins can read it.

type groupRow struct {
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
}

type rolesView struct {
	ToolSets []store.ToolSet `json:"tool_sets"`
	Roles    []store.Role    `json:"roles"`
	// Policies are the names a role may list.
	Policies []string `json:"policies"`
	// Groups are the identity-provider groups that are mapped to roles.
	Groups []groupRow `json:"groups"`
	// DefaultRole is the role for a person who has none; empty means they get nothing.
	DefaultRole string `json:"default_role"`
	// Used counts the groups and people holding each role.
	Used map[string]int `json:"used"`
	// ToolSetUsed counts the roles using each tool set.
	ToolSetUsed map[string]int `json:"tool_set_used"`
}

func (a *Admin) rolesView(r *http.Request) (rolesView, error) {
	var v rolesView
	var e error
	if v.ToolSets, e = a.Store.ToolSets(r.Context()); e != nil {
		return v, e
	}
	if v.Roles, e = a.Store.Roles(r.Context()); e != nil {
		return v, e
	}
	pols, e := a.Store.Policies(r.Context())
	if e != nil {
		return v, e
	}
	v.Policies = []string{}
	for _, p := range pols {
		if !strings.HasPrefix(p.Name, "client:") {
			v.Policies = append(v.Policies, p.Name)
		}
	}
	cfg, e := a.Store.Settings(r.Context())
	if e != nil {
		return v, e
	}
	v.DefaultRole = cfg.DefaultRole
	v.Used, v.ToolSetUsed = map[string]int{}, map[string]int{}
	v.Groups = []groupRow{}
	for _, kind := range []string{"group", "user"} {
		b, e := a.Store.RoleBindings(r.Context(), kind)
		if e != nil {
			return v, e
		}
		for subject, rs := range b {
			for _, role := range rs {
				v.Used[role]++
			}
			if kind == "group" {
				v.Groups = append(v.Groups, groupRow{Name: subject, Roles: rs})
			}
		}
	}
	sort.Slice(v.Groups, func(i, j int) bool { return v.Groups[i].Name < v.Groups[j].Name })
	for _, role := range v.Roles {
		if role.ToolSet != "" {
			v.ToolSetUsed[role.ToolSet]++
		}
	}
	return v, nil
}

// Roles lists tool sets, roles, group mappings and the default role.
func (a *Admin) Roles(w http.ResponseWriter, r *http.Request) {
	v, e := a.rolesView(r)
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	respond(w, v)
}

// PutToolSet creates or changes a tool set (Owner).
func (a *Admin) PutToolSet(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var in store.ToolSet
	if !decode(w, r, &in) {
		return
	}
	in.Name = name
	if !store.ValidLabel(name) || len(in.Description) > 500 {
		http.Error(w, "a name is letters, digits, dot, dash and underscore; the description is at most 500 characters", 400)
		return
	}
	in.Spec.Normalize()
	if e := in.Spec.Validate(); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if !a.audit(w, r, "tool_set.put", name) {
		return
	}
	switch e := a.Store.PutToolSet(r.Context(), in); {
	case errors.Is(e, store.ErrBuiltin):
		http.Error(w, e.Error()+"; copy it under another name", 409)
		return
	case e != nil:
		http.Error(w, "tool set update failed", 503)
		return
	}
	a.Roles(w, r)
}

// DeleteToolSet removes a tool set no role uses (Owner).
func (a *Admin) DeleteToolSet(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !a.audit(w, r, "tool_set.delete", name) {
		return
	}
	switch e := a.Store.DeleteToolSet(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(e, store.ErrBuiltin):
		http.Error(w, e.Error(), 409)
		return
	case errors.Is(e, store.ErrInUse):
		http.Error(w, "a role still uses this tool set", 409)
		return
	case e != nil:
		http.Error(w, "tool set update failed", 503)
		return
	}
	a.Roles(w, r)
}

// PutRole creates or changes a role (Owner).
func (a *Admin) PutRole(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var in store.Role
	if !decode(w, r, &in) {
		return
	}
	in.Name = name
	if !store.ValidLabel(name) || len(in.Description) > 500 {
		http.Error(w, "a role name is letters, digits, dot, dash and underscore; the description is at most 500 characters", 400)
		return
	}
	if in.Console == "" {
		in.Console = store.ConsoleNone
	}
	if !store.ValidConsole(in.Console) {
		http.Error(w, "console access is none, viewer, admin or owner", 400)
		return
	}
	if len(in.Policies) > 50 {
		http.Error(w, "at most 50 policies", 400)
		return
	}
	// A role that gives conversations or the console to people who cannot already read them is a decision
	// only an Owner makes; this handler is Owner-only, so it is allowed, and audited with what it gives.
	if !a.audit(w, r, "role.put", name+" console="+in.Console+" tool_set="+in.ToolSet+" policies="+strings.Join(in.Policies, ",")) {
		return
	}
	switch e := a.Store.PutRole(r.Context(), in); {
	case errors.Is(e, store.ErrBuiltin):
		http.Error(w, e.Error()+"; copy it under another name", 409)
		return
	case errors.Is(e, store.ErrNotFound):
		http.Error(w, e.Error(), 400)
		return
	case e != nil:
		http.Error(w, "role update failed", 503)
		return
	}
	a.Roles(w, r)
}

// DeleteRole removes a role of the Owner's own (Owner). The default role cannot go.
func (a *Admin) DeleteRole(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	cfg, e := a.Store.Settings(r.Context())
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	if cfg.DefaultRole == name {
		http.Error(w, "this role is the default; choose another default first", 409)
		return
	}
	if !a.audit(w, r, "role.delete", name) {
		return
	}
	switch e := a.Store.DeleteRole(r.Context(), name); {
	case errors.Is(e, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(e, store.ErrBuiltin):
		http.Error(w, e.Error(), 409)
		return
	case e != nil:
		http.Error(w, "role update failed", 503)
		return
	}
	a.Roles(w, r)
}

// PutRoleDefault chooses the role for a person who has none (Owner). Empty means such a person gets nothing.
func (a *Admin) PutRoleDefault(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Role string `json:"role"`
	}
	if !decode(w, r, &in) {
		return
	}
	role := strings.TrimSpace(in.Role)
	if role != "" {
		if _, e := a.Store.Role(r.Context(), role); e != nil {
			http.Error(w, "no such role: "+role, 400)
			return
		}
	}
	if !a.audit(w, r, "role.default", role) {
		return
	}
	var v any = role
	if role == "" {
		v = nil
	}
	if a.Store.SetSetting(r.Context(), store.DefaultRoleKey, v) != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	a.Roles(w, r)
}

// PutRoleGroup sets the roles an identity-provider group maps to (Owner). An empty list removes the mapping.
func (a *Admin) PutRoleGroup(w http.ResponseWriter, r *http.Request) {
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
	if !a.audit(w, r, "role.group", names[0]+" roles="+strings.Join(in.Roles, ",")) {
		return
	}
	switch e := a.Store.SetBindings(r.Context(), "group", names[0], in.Roles, identity.From(r.Context()).ID); {
	case errors.Is(e, store.ErrNotFound):
		http.Error(w, e.Error(), 400)
		return
	case e != nil:
		http.Error(w, "role update failed", 503)
		return
	}
	a.Roles(w, r)
}

// PreviewRoles says what a person in the given groups would get (Admin). Without groups it uses the caller's
// own groups from their last sign-in. It changes nothing.
func (a *Admin) PreviewRoles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Groups []string `json:"groups"`
	}
	if !decode(w, r, &in) {
		return
	}
	if a.Auth == nil || a.Config.Auth.Mode != "oidc" {
		http.Error(w, "SSO is off, so there is no role mapping to preview", 400)
		return
	}
	groups, e := cleanNames("groups", in.Groups)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	userID, subject, issuer := "", "", a.Auth.Effective(r.Context()).Issuer
	if len(in.Groups) == 0 {
		// The caller's own sign-in: their groups, their subject and their hand-given roles.
		p := identity.From(r.Context())
		groups = groupsFromSnapshot(a.Store, r, p.ID)
		userID = p.ID
		_ = a.Store.DB.QueryRow(r.Context(), `SELECT subject FROM users WHERE id=$1`, p.ID).Scan(&subject)
	}
	out, e := a.Auth.Preview(r.Context(), issuer, subject, userID, groups)
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	respond(w, map[string]any{"groups": groups, "result": out})
}

func groupsFromSnapshot(s *store.Store, r *http.Request, userID string) []string {
	raw, _, e := s.LastClaims(r.Context(), userID)
	if e != nil || len(raw) == 0 {
		return []string{}
	}
	var snap struct {
		Groups []string `json:"groups"`
	}
	_ = json.Unmarshal(raw, &snap)
	if snap.Groups == nil {
		return []string{}
	}
	return snap.Groups
}

// PutPersonRoles assigns roles to one person by hand (Owner). An empty list returns them to what their groups
// and the default give.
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
	if !a.audit(w, r, "role.assign", "user:"+id+" roles:"+strings.Join(in.Roles, ",")) {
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

// PersonRoles reports one person's roles, what they add up to and where each role came from (Admin).
func (a *Admin) PersonRoles(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var one int
	if e := a.Store.DB.QueryRow(r.Context(), `SELECT 1 FROM users WHERE id=$1`, id).Scan(&one); e != nil {
		http.NotFound(w, r)
		return
	}
	out, e := a.Store.ResolveAccess(r.Context(), id, groupsFromSnapshot(a.Store, r, id))
	if e != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	respond(w, out)
}
