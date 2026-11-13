package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"ant-queen/internal/config"
)

// UIProvider is a provider managed from the Admin UI (stored in PostgreSQL).
type UIProvider struct {
	Name       string
	Type       string
	BaseURL    string
	Configured bool
}

func (s *Store) UIProviders(ctx context.Context) ([]UIProvider, error) {
	rows, e := s.DB.Query(ctx, `SELECT name,type,base_url,api_key_sealed IS NOT NULL FROM providers ORDER BY name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []UIProvider{}
	for rows.Next() {
		var p UIProvider
		if e = rows.Scan(&p.Name, &p.Type, &p.BaseURL, &p.Configured); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UIProvider returns a UI-managed provider with its decrypted API key; ok is false when none exists.
func (s *Store) UIProvider(ctx context.Context, name string) (p config.Provider, ok bool, err error) {
	var sealed []byte
	e := s.DB.QueryRow(ctx, `SELECT type,base_url,api_key_sealed FROM providers WHERE name=$1`, name).Scan(&p.Type, &p.BaseURL, &sealed)
	if e == pgx.ErrNoRows {
		return p, false, nil
	}
	if e != nil {
		return p, false, e
	}
	if len(sealed) > 0 {
		b, e := s.Cipher.Open(sealed, "provider:"+name)
		if e != nil {
			return p, false, e
		}
		p.APIKey = string(b)
	}
	return p, true, nil
}

// PutUIProvider creates or updates a provider. A nil apiKey keeps the stored key.
func (s *Store) PutUIProvider(ctx context.Context, name, typ, baseURL string, apiKey *string) error {
	var sealed []byte
	if apiKey != nil && *apiKey != "" {
		b, e := s.Cipher.Seal([]byte(*apiKey), "provider:"+name)
		if e != nil {
			return e
		}
		sealed = b
	}
	_, e := s.DB.Exec(ctx, `INSERT INTO providers(name,type,base_url,api_key_sealed) VALUES($1,$2,$3,$4)
ON CONFLICT(name) DO UPDATE SET type=EXCLUDED.type,base_url=EXCLUDED.base_url,
 api_key_sealed=COALESCE(EXCLUDED.api_key_sealed,providers.api_key_sealed),updated_at=now()`, name, typ, baseURL, sealed)
	return e
}

// DeleteUIProvider removes a provider unless a model alias still references it.
func (s *Store) DeleteUIProvider(ctx context.Context, name string) error {
	var used bool
	if e := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM model_aliases WHERE config->>'provider'=$1)`, name).Scan(&used); e != nil {
		return e
	}
	if used {
		return ErrInUse
	}
	t, e := s.DB.Exec(ctx, `DELETE FROM providers WHERE name=$1`, name)
	if e == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return e
}
