package store

import (
	"context"
	"slices"
)

// AccessGroup is what an Owner decided about one IdP group on the Access page. Today that is whether the
// group may sign tools in; the user role and the Admin UI role join it later (docs/worker-roles.md).
type AccessGroup struct {
	Name       string `json:"name"`
	ToolAccess bool   `json:"tool_access"`
}

func (s *Store) AccessGroups(ctx context.Context) ([]AccessGroup, error) {
	rows, e := s.DB.Query(ctx, `SELECT name, tool_access FROM access_groups ORDER BY name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []AccessGroup{}
	for rows.Next() {
		var g AccessGroup
		if e = rows.Scan(&g.Name, &g.ToolAccess); e != nil {
			return nil, e
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) PutAccessGroup(ctx context.Context, g AccessGroup) error {
	_, e := s.DB.Exec(ctx, `INSERT INTO access_groups(name, tool_access) VALUES($1,$2)
ON CONFLICT(name) DO UPDATE SET tool_access=EXCLUDED.tool_access, updated_at=now()`, g.Name, g.ToolAccess)
	return e
}

func (s *Store) DeleteAccessGroup(ctx context.Context, name string) error {
	t, e := s.DB.Exec(ctx, `DELETE FROM access_groups WHERE name=$1`, name)
	if e == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return e
}

// ToolAccess says whether any of the person's groups may sign tools in. configured is false while no
// group has been given tool access: nothing has been decided yet, and the caller falls back to the rule
// that was in force before the Access page (the person must match a policy).
func (s *Store) ToolAccess(ctx context.Context, groups []string) (allowed, configured bool, err error) {
	rows, e := s.DB.Query(ctx, `SELECT name FROM access_groups WHERE tool_access`)
	if e != nil {
		return false, false, e
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if e = rows.Scan(&n); e != nil {
			return false, false, e
		}
		configured = true
		if slices.Contains(groups, n) {
			allowed = true
		}
	}
	return allowed, configured, rows.Err()
}
