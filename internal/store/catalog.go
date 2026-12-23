package store

import (
	"context"
	"encoding/json"

	"ant-queen/internal/config"
	"ant-queen/internal/store/dbgen"
)

func (s *Store) SeedModels(ctx context.Context, models map[string]config.Model) error {
	q := dbgen.New(s.DB)
	for n, m := range models {
		b, e := json.Marshal(m)
		if e != nil {
			return e
		}
		if e = q.SeedModel(ctx, dbgen.SeedModelParams{Name: n, Config: b}); e != nil {
			return e
		}
	}
	return nil
}
func (s *Store) Model(ctx context.Context, name string) (config.Model, error) {
	var m config.Model
	b, e := dbgen.New(s.DB).GetModel(ctx, name)
	if e != nil {
		return m, e
	}
	e = json.Unmarshal(b, &m)
	return m, e
}
func (s *Store) Models(ctx context.Context) (map[string]config.Model, error) {
	rows, e := dbgen.New(s.DB).ListModels(ctx)
	if e != nil {
		return nil, e
	}
	out := map[string]config.Model{}
	for _, row := range rows {
		var m config.Model
		if e = json.Unmarshal(row.Config, &m); e != nil {
			return nil, e
		}
		out[row.Name] = m
	}
	return out, nil
}
func (s *Store) SetModel(ctx context.Context, name string, m config.Model) error {
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	return dbgen.New(s.DB).SetModel(ctx, dbgen.SetModelParams{Name: name, Config: b})
}

// DeleteModel removes a model alias unless a policy still lists it, so no one is left holding a name that no longer
// answers.
func (s *Store) DeleteModel(ctx context.Context, name string) error {
	var used bool
	if e := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM policies WHERE $1 = ANY(allowed_models))
		OR EXISTS(SELECT 1 FROM model_aliases, jsonb_array_elements(config->'fallbacks') f WHERE f->>'alias'=$1)`, name).Scan(&used); e != nil {
		return e
	}
	if used {
		return ErrInUse
	}
	t, e := s.DB.Exec(ctx, `DELETE FROM model_aliases WHERE name=$1`, name)
	if e == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return e
}
