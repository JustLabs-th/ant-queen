package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// Roles (docs/worker-roles.md, "One Role for tools, models and the console"). A role is a Tool set (what an
// agent may do), a list of policies (which models, and how much) and the access to queen's own console. A
// person has the roles an administrator gave them, those their identity-provider groups map to, or the default.

// Console access a role gives, from least to most.
const (
	ConsoleNone   = "none"
	ConsoleViewer = "viewer"
	ConsoleAdmin  = "admin"
	ConsoleOwner  = "owner"
)

var consoleLevels = []string{ConsoleNone, ConsoleViewer, ConsoleAdmin, ConsoleOwner}

// ValidConsole says whether s is a console access level.
func ValidConsole(s string) bool { return slices.Contains(consoleLevels, s) }

// MaxConsole is the higher of two console access levels.
func MaxConsole(a, b string) string {
	if slices.Index(consoleLevels, b) > slices.Index(consoleLevels, a) {
		return b
	}
	if !ValidConsole(a) {
		return ConsoleNone
	}
	return a
}

// Role is a named bundle: one tool set, any number of policies and a console access.
type Role struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Builtin     bool   `json:"builtin"`
	// ToolSet is the tool set the role gives; empty means none, and a person with no tool set in any role
	// may not use tools.
	ToolSet string `json:"tool_set"`
	// Policies are the names of the policies (models and limits) the role gives.
	Policies []string `json:"policies"`
	// Console is the access to queen's admin console: none, viewer, admin or owner.
	Console string `json:"console"`
	// ReadConversations lets the person read the stored conversations of other people.
	ReadConversations bool `json:"read_conversations"`
}

const roleColumns = `name, description, builtin, COALESCE(tool_set,''), policies, console, read_conversations`

func scanRole(row pgx.Row) (Role, error) {
	var r Role
	e := row.Scan(&r.Name, &r.Description, &r.Builtin, &r.ToolSet, &r.Policies, &r.Console, &r.ReadConversations)
	if r.Policies == nil {
		r.Policies = []string{}
	}
	return r, e
}

func (s *Store) Roles(ctx context.Context) ([]Role, error) {
	rows, e := s.DB.Query(ctx, `SELECT `+roleColumns+` FROM roles ORDER BY builtin DESC, name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Role{}
	for rows.Next() {
		r, e := scanRole(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Role returns one role; ErrNotFound when there is none.
func (s *Store) Role(ctx context.Context, name string) (Role, error) {
	r, e := scanRole(s.DB.QueryRow(ctx, `SELECT `+roleColumns+` FROM roles WHERE name=$1`, name))
	if errors.Is(e, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, e
}

// PutRole creates or changes a role of the administrator's own. The tool set and every policy must exist.
func (s *Store) PutRole(ctx context.Context, r Role) error {
	if old, e := s.Role(ctx, r.Name); e == nil && old.Builtin {
		return ErrBuiltin
	}
	if !ValidConsole(r.Console) {
		return fmt.Errorf("console access is one of %v", consoleLevels)
	}
	if r.ToolSet != "" {
		if _, e := s.ToolSet(ctx, r.ToolSet); e != nil {
			return fmt.Errorf("%w: tool set %q", ErrNotFound, r.ToolSet)
		}
	}
	r.Policies = uniq(r.Policies)
	if len(r.Policies) > 0 {
		var n int
		if e := s.DB.QueryRow(ctx, `SELECT count(*) FROM policies WHERE name = ANY($1)`, r.Policies).Scan(&n); e != nil {
			return e
		}
		if n != len(r.Policies) {
			var have []string
			rows, e := s.DB.Query(ctx, `SELECT name FROM policies WHERE name = ANY($1)`, r.Policies)
			if e != nil {
				return e
			}
			for rows.Next() {
				var name string
				_ = rows.Scan(&name)
				have = append(have, name)
			}
			rows.Close()
			for _, p := range r.Policies {
				if !slices.Contains(have, p) {
					return fmt.Errorf("%w: policy %q", ErrNotFound, p)
				}
			}
		}
	}
	_, e := s.DB.Exec(ctx, `INSERT INTO roles(name, description, tool_set, policies, console, read_conversations) VALUES($1,$2,NULLIF($3,''),$4,$5,$6)
ON CONFLICT(name) DO UPDATE SET description=EXCLUDED.description, tool_set=EXCLUDED.tool_set, policies=EXCLUDED.policies, console=EXCLUDED.console, read_conversations=EXCLUDED.read_conversations, updated_at=now()`,
		r.Name, r.Description, r.ToolSet, r.Policies, r.Console, r.ReadConversations)
	return e
}

// DeleteRole removes a role, ready-made or not, with every binding to it.
func (s *Store) DeleteRole(ctx context.Context, name string) error {
	if _, e := s.Role(ctx, name); e != nil {
		return e
	}
	_, e := s.DB.Exec(ctx, `DELETE FROM roles WHERE name=$1`, name)
	return e
}

func uniq(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// RoleBindings returns kind's subjects with their roles, for example every group and its roles.
func (s *Store) RoleBindings(ctx context.Context, kind string) (map[string][]string, error) {
	rows, e := s.DB.Query(ctx, `SELECT subject, role FROM role_bindings WHERE kind=$1 ORDER BY subject, role`, kind)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var sub, role string
		if e = rows.Scan(&sub, &role); e != nil {
			return nil, e
		}
		out[sub] = append(out[sub], role)
	}
	return out, rows.Err()
}

// SetBindings replaces the roles of one subject (a group name or a user id). Every role must exist.
func (s *Store) SetBindings(ctx context.Context, kind, subject string, roles []string, by string) error {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `DELETE FROM role_bindings WHERE kind=$1 AND subject=$2`, kind, subject); e != nil {
		return e
	}
	for _, r := range roles {
		tag, e := tx.Exec(ctx, `INSERT INTO role_bindings(kind, subject, role, created_by) SELECT $1,$2,name,(SELECT id FROM users WHERE id=$4) FROM roles WHERE name=$3 ON CONFLICT DO NOTHING`, kind, subject, r, by)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: role %q", ErrNotFound, r)
		}
	}
	return tx.Commit(ctx)
}

// Where a person's role came from.
type RoleSource struct {
	Role string `json:"role"`
	From string `json:"from"` // "person", "group:<name>", "default" or "worker access"
}

// RoleAccess is what a person's roles add up to.
type RoleAccess struct {
	Roles   []string     `json:"roles"`
	Sources []RoleSource `json:"sources"`
	// Console is the highest console access any role gives.
	Console string `json:"console"`
	// ReadConversations is true when any role says so.
	ReadConversations bool `json:"read_conversations"`
	// Tools is true when at least one role has a tool set: the person may use ant-drones and other tools.
	Tools bool `json:"tools"`
	// ToolRoles are the roles that give a tool set now, in the order of Roles. A published Drones policy is
	// resolved from these, so a role whose tool set was removed after publishing grants nothing.
	ToolRoles []string `json:"tool_roles"`
	// Spec is the tool sets of the roles, merged.
	Spec ToolSpec `json:"spec"`
	// Policies are the policy names the roles give, sorted.
	Policies []string `json:"policies"`
}

// ResolveAccess works out what a person gets: the roles an administrator gave them by hand, plus those the
// groups they sign in with map to. With none of either, the default role applies, if one is chosen. userID
// may be empty to ask "what would a person in these groups get".
func (s *Store) ResolveAccess(ctx context.Context, userID string, groups []string) (RoleAccess, error) {
	out := RoleAccess{Roles: []string{}, Sources: []RoleSource{}, Console: ConsoleNone, Policies: []string{}, ToolRoles: []string{}}
	seen := map[string]bool{}
	add := func(role, from string) {
		out.Sources = append(out.Sources, RoleSource{role, from})
		if !seen[role] {
			seen[role] = true
			out.Roles = append(out.Roles, role)
		}
	}
	if userID != "" {
		mine, e := s.RoleBindings(ctx, "user")
		if e != nil {
			return out, e
		}
		for _, r := range mine[userID] {
			add(r, "person")
		}
	}
	byGroup, e := s.RoleBindings(ctx, "group")
	if e != nil {
		return out, e
	}
	for _, g := range groups {
		for _, r := range byGroup[g] {
			add(r, "group:"+g)
		}
	}
	if len(out.Roles) == 0 {
		cfg, e := s.Settings(ctx)
		if e != nil {
			return out, e
		}
		if cfg.DefaultRole != "" {
			add(cfg.DefaultRole, "default")
		}
	}
	return s.addRoleAccess(ctx, out)
}

// AccessOfRole is what one role gives, whoever it is bound to: a worker access grant that names a role uses it on
// that worker instead of the person's own roles.
func (s *Store) AccessOfRole(ctx context.Context, role string) (RoleAccess, error) {
	out := RoleAccess{Roles: []string{role}, Sources: []RoleSource{{role, "worker access"}}, Console: ConsoleNone, Policies: []string{}, ToolRoles: []string{}}
	return s.addRoleAccess(ctx, out)
}

// addRoleAccess fills in what out.Roles give: console, policies and tool sets.
func (s *Store) addRoleAccess(ctx context.Context, out RoleAccess) (RoleAccess, error) {
	if len(out.Roles) == 0 {
		out.Spec = MergeSpecs(nil)
		return out, nil
	}
	sets, e := s.ToolSets(ctx)
	if e != nil {
		return out, e
	}
	var specs []ToolSpec
	for _, name := range out.Roles {
		r, e := s.Role(ctx, name)
		if errors.Is(e, ErrNotFound) {
			continue // a default that names a role that was removed: nothing to add
		}
		if e != nil {
			return out, e
		}
		out.Console = MaxConsole(out.Console, r.Console)
		out.ReadConversations = out.ReadConversations || r.ReadConversations
		for _, p := range r.Policies {
			if !slices.Contains(out.Policies, p) {
				out.Policies = append(out.Policies, p)
			}
		}
		if r.ToolSet == "" {
			continue
		}
		for _, t := range sets {
			if t.Name == r.ToolSet {
				out.Tools = true
				out.ToolRoles = append(out.ToolRoles, name)
				specs = append(specs, t.Spec)
			}
		}
	}
	slices.Sort(out.Policies)
	out.Spec = MergeSpecs(specs)
	return out, nil
}

// HasConsoleGroupRoles reports whether any group is mapped to a role that gives console access. It is what
// makes the identity provider authoritative for people's console role.
func (s *Store) HasConsoleGroupRoles(ctx context.Context) (bool, error) {
	var any bool
	e := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM role_bindings b JOIN roles r ON r.name=b.role WHERE b.kind='group' AND r.console<>'none')`).Scan(&any)
	return any, e
}

// UserIDBySubject returns the person with this identity-provider subject, or "" when they have not signed in.
func (s *Store) UserIDBySubject(ctx context.Context, issuer, subject string) (string, error) {
	var id string
	e := s.DB.QueryRow(ctx, `SELECT id FROM users WHERE issuer=$1 AND subject=$2`, issuer, subject).Scan(&id)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", nil
	}
	return id, e
}

// AccessOf is what a known person's roles add up to, using the groups from their last browser sign-in.
func (s *Store) AccessOf(ctx context.Context, userID string) (RoleAccess, error) {
	var groups []string
	if raw, _, e := s.LastClaims(ctx, userID); e == nil && len(raw) > 0 {
		var snap struct {
			Groups []string `json:"groups"`
		}
		if json.Unmarshal(raw, &snap) == nil {
			groups = snap.Groups
		}
	}
	return s.ResolveAccess(ctx, userID, groups)
}
