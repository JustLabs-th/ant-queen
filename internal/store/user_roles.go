package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// User roles (docs/worker-roles.md): what a person may make an agent do. A role is a named document; a
// person has a set of them and their permissions combine. How a person gets roles is in ResolveRoles.

// RoleSpec is the document a role holds. Empty fields say nothing.
type RoleSpec struct {
	Tools struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	} `json:"tools"`
	Rules struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	} `json:"rules"`
	Paths   []string `json:"paths"`
	Network struct {
		Hosts []string `json:"hosts"`
	} `json:"network"`
	Skills struct {
		Allow  []string `json:"allow"`
		Create bool     `json:"create"`
	} `json:"skills"`
	Mode struct {
		Default string `json:"default"`
		Max     string `json:"max"`
	} `json:"mode"`
	Approval struct {
		AlwaysAsk []string `json:"always_ask"`
	} `json:"approval"`
	Limits struct {
		MaxSteps            int `json:"max_steps"`
		ShellTimeoutSeconds int `json:"shell_timeout_seconds"`
		MaxFileKB           int `json:"max_file_kb"`
	} `json:"limits"`
	Instructions string `json:"instructions"`
}

// UserRole is a named role.
type UserRole struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Builtin     bool     `json:"builtin"`
	Spec        RoleSpec `json:"spec"`
}

// Permission modes from the most to the least restrictive, as Ant Code names them.
var roleModes = []string{"plan", "default", "accept-edits", "auto"}

var roleRule = regexp.MustCompile(`^(shell|read|write|fetch|mcp)\(.+\)$`)

// Normalize turns missing lists into empty ones, so clients never see null.
func (s *RoleSpec) Normalize() {
	for _, l := range []*[]string{&s.Tools.Allow, &s.Tools.Deny, &s.Rules.Allow, &s.Rules.Deny, &s.Paths, &s.Network.Hosts, &s.Skills.Allow, &s.Approval.AlwaysAsk} {
		if *l == nil {
			*l = []string{}
		}
	}
}

// Validate checks a spec an administrator wrote.
func (s *RoleSpec) Validate() error {
	lists := map[string][]string{"tools.allow": s.Tools.Allow, "tools.deny": s.Tools.Deny, "rules.allow": s.Rules.Allow, "rules.deny": s.Rules.Deny, "paths": s.Paths, "network.hosts": s.Network.Hosts, "skills.allow": s.Skills.Allow, "approval.always_ask": s.Approval.AlwaysAsk}
	for name, l := range lists {
		if len(l) > 200 {
			return fmt.Errorf("%s: at most 200 entries", name)
		}
		for _, v := range l {
			if v = strings.TrimSpace(v); v == "" || len(v) > 300 || strings.ContainsAny(v, "\r\n") {
				return fmt.Errorf("%s: entries are one line, at most 300 characters", name)
			}
		}
	}
	for _, r := range append(slices.Clone(s.Rules.Allow), s.Rules.Deny...) {
		if !roleRule.MatchString(r) {
			return fmt.Errorf("rules: %q is not a rule such as shell(cargo test*) or write(**/.env)", r)
		}
	}
	for _, m := range []string{s.Mode.Default, s.Mode.Max} {
		if m != "" && !slices.Contains(roleModes, m) {
			return fmt.Errorf("mode: %q is not one of %s", m, strings.Join(roleModes, ", "))
		}
	}
	if s.Mode.Default != "" && s.Mode.Max != "" && slices.Index(roleModes, s.Mode.Default) > slices.Index(roleModes, s.Mode.Max) {
		return errors.New("mode: the starting mode cannot be less restrictive than the most permissive one")
	}
	if s.Limits.MaxSteps < 0 || s.Limits.MaxSteps > 10000 || s.Limits.ShellTimeoutSeconds < 0 || s.Limits.ShellTimeoutSeconds > 86400 || s.Limits.MaxFileKB < 0 {
		return errors.New("limits: out of range")
	}
	if len(s.Instructions) > 4000 {
		return errors.New("instructions: at most 4000 characters")
	}
	return nil
}

// MergeSpecs combines a person's roles: allow lists add up, a deny in any role stays (the caller applies
// deny over allow), numbers take the smaller, modes the more restrictive.
func MergeSpecs(specs []RoleSpec) RoleSpec {
	var out RoleSpec
	add := func(dst *[]string, src []string) {
		for _, v := range src {
			if !slices.Contains(*dst, v) {
				*dst = append(*dst, v)
			}
		}
	}
	strict := func(cur, v string) string {
		if v == "" {
			return cur
		}
		if cur == "" || slices.Index(roleModes, v) < slices.Index(roleModes, cur) {
			return v
		}
		return cur
	}
	small := func(cur, v int) int {
		if v > 0 && (cur == 0 || v < cur) {
			return v
		}
		return cur
	}
	for _, s := range specs {
		add(&out.Tools.Allow, s.Tools.Allow)
		add(&out.Tools.Deny, s.Tools.Deny)
		add(&out.Rules.Allow, s.Rules.Allow)
		add(&out.Rules.Deny, s.Rules.Deny)
		add(&out.Paths, s.Paths)
		add(&out.Network.Hosts, s.Network.Hosts)
		add(&out.Skills.Allow, s.Skills.Allow)
		add(&out.Approval.AlwaysAsk, s.Approval.AlwaysAsk)
		out.Skills.Create = out.Skills.Create || s.Skills.Create
		out.Mode.Default = strict(out.Mode.Default, s.Mode.Default)
		out.Mode.Max = strict(out.Mode.Max, s.Mode.Max)
		out.Limits.MaxSteps = small(out.Limits.MaxSteps, s.Limits.MaxSteps)
		out.Limits.ShellTimeoutSeconds = small(out.Limits.ShellTimeoutSeconds, s.Limits.ShellTimeoutSeconds)
		out.Limits.MaxFileKB = small(out.Limits.MaxFileKB, s.Limits.MaxFileKB)
		if s.Instructions != "" && !strings.Contains(out.Instructions, s.Instructions) {
			if out.Instructions != "" {
				out.Instructions += "\n"
			}
			out.Instructions += s.Instructions
		}
	}
	out.Normalize()
	return out
}

func (s *Store) UserRoles(ctx context.Context) ([]UserRole, error) {
	rows, e := s.DB.Query(ctx, `SELECT name, description, builtin, spec FROM user_roles ORDER BY builtin DESC, name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []UserRole{}
	for rows.Next() {
		var r UserRole
		var spec []byte
		if e = rows.Scan(&r.Name, &r.Description, &r.Builtin, &spec); e != nil {
			return nil, e
		}
		_ = json.Unmarshal(spec, &r.Spec)
		r.Spec.Normalize()
		out = append(out, r)
	}
	return out, rows.Err()
}

// UserRole returns one role; ErrNotFound when there is none.
func (s *Store) UserRole(ctx context.Context, name string) (UserRole, error) {
	var r UserRole
	var spec []byte
	e := s.DB.QueryRow(ctx, `SELECT name, description, builtin, spec FROM user_roles WHERE name=$1`, name).Scan(&r.Name, &r.Description, &r.Builtin, &spec)
	if errors.Is(e, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	_ = json.Unmarshal(spec, &r.Spec)
	r.Spec.Normalize()
	return r, e
}

// ErrBuiltinRole means a ready-made role cannot be changed.
var ErrBuiltinRole = errors.New("a ready-made role cannot be changed")

// PutUserRole creates or changes a role of the administrator's own.
func (s *Store) PutUserRole(ctx context.Context, r UserRole) error {
	if old, e := s.UserRole(ctx, r.Name); e == nil && old.Builtin {
		return ErrBuiltinRole
	}
	r.Spec.Normalize()
	spec, e := json.Marshal(r.Spec)
	if e != nil {
		return e
	}
	_, e = s.DB.Exec(ctx, `INSERT INTO user_roles(name, description, spec) VALUES($1,$2,$3)
ON CONFLICT(name) DO UPDATE SET description=EXCLUDED.description, spec=EXCLUDED.spec, updated_at=now()`, r.Name, r.Description, spec)
	return e
}

// DeleteUserRole removes a role of the administrator's own, with every binding to it.
func (s *Store) DeleteUserRole(ctx context.Context, name string) error {
	old, e := s.UserRole(ctx, name)
	if e != nil {
		return e
	}
	if old.Builtin {
		return ErrBuiltinRole
	}
	_, e = s.DB.Exec(ctx, `DELETE FROM user_roles WHERE name=$1`, name)
	return e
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
		tag, e := tx.Exec(ctx, `INSERT INTO role_bindings(kind, subject, role, created_by) SELECT $1,$2,name,(SELECT id FROM users WHERE id=$4) FROM user_roles WHERE name=$3 ON CONFLICT DO NOTHING`, kind, subject, r, by)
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
	From string `json:"from"` // "person", "group:<name>" or "default"
}

// ResolvedRoles is a person's roles and what they add up to.
type ResolvedRoles struct {
	Roles   []string     `json:"roles"`
	Sources []RoleSource `json:"sources"`
	Spec    RoleSpec     `json:"spec"`
}

// DefaultRole is the role for a person who has none, by class: administrators of queen and everyone else.
func (s Settings) DefaultRole(admin bool) string {
	if admin && s.DefaultRoleAdmin != "" {
		return s.DefaultRoleAdmin
	}
	if !admin && s.DefaultRoleMember != "" {
		return s.DefaultRoleMember
	}
	return "reader"
}

// ResolveRoles works out a person's roles: the ones an administrator gave them by hand, plus those the
// groups they sign in with map to. With none of either, the default for their class applies. userID may be
// empty to ask "what would a person in these groups get".
func (s *Store) ResolveRoles(ctx context.Context, userID string, groups []string, admin bool) (ResolvedRoles, error) {
	out := ResolvedRoles{Roles: []string{}, Sources: []RoleSource{}}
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
		add(cfg.DefaultRole(admin), "default")
	}
	specs := make([]RoleSpec, 0, len(out.Roles))
	for _, name := range out.Roles {
		r, e := s.UserRole(ctx, name)
		if errors.Is(e, ErrNotFound) {
			continue // a default that names a role that was removed: nothing to add
		}
		if e != nil {
			return out, e
		}
		specs = append(specs, r.Spec)
	}
	out.Spec = MergeSpecs(specs)
	return out, nil
}
