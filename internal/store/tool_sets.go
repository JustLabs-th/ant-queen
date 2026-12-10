package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// A tool set marks that a role gives people tools: a person with such a role may use ant-drones and drive workers.
// What Codex may then do is the role's Drones policy (docs/codex-policy.md), not the tool set.

// ToolSet is a named marker roles point to.
type ToolSet struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Builtin     bool   `json:"builtin"`
}

// ErrBuiltin means a ready-made tool set or role cannot be changed.
var ErrBuiltin = errors.New("a ready-made tool set or role cannot be changed")

func (s *Store) ToolSets(ctx context.Context) ([]ToolSet, error) {
	rows, e := s.DB.Query(ctx, `SELECT name, description, builtin FROM tool_sets ORDER BY builtin DESC, name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []ToolSet{}
	for rows.Next() {
		var t ToolSet
		if e = rows.Scan(&t.Name, &t.Description, &t.Builtin); e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ToolSet returns one tool set; ErrNotFound when there is none.
func (s *Store) ToolSet(ctx context.Context, name string) (ToolSet, error) {
	var t ToolSet
	e := s.DB.QueryRow(ctx, `SELECT name, description, builtin FROM tool_sets WHERE name=$1`, name).Scan(&t.Name, &t.Description, &t.Builtin)
	if errors.Is(e, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, e
}

// PutToolSet creates or changes a tool set of the administrator's own.
func (s *Store) PutToolSet(ctx context.Context, t ToolSet) error {
	if old, e := s.ToolSet(ctx, t.Name); e == nil && old.Builtin {
		return ErrBuiltin
	}
	_, e := s.DB.Exec(ctx, `INSERT INTO tool_sets(name, description) VALUES($1,$2)
ON CONFLICT(name) DO UPDATE SET description=EXCLUDED.description, updated_at=now()`, t.Name, t.Description)
	return e
}

// DeleteToolSet removes a tool set, ready-made or not, unless a role still uses it.
func (s *Store) DeleteToolSet(ctx context.Context, name string) error {
	if _, e := s.ToolSet(ctx, name); e != nil {
		return e
	}
	var used int
	if e := s.DB.QueryRow(ctx, `SELECT count(*) FROM roles WHERE tool_set=$1`, name).Scan(&used); e != nil {
		return e
	}
	if used > 0 {
		return ErrInUse
	}
	_, e := s.DB.Exec(ctx, `DELETE FROM tool_sets WHERE name=$1`, name)
	return e
}
