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
	EngineKind string
	EngineNode string
}

func (s *Store) UIProviders(ctx context.Context) ([]UIProvider, error) {
	rows, e := s.DB.Query(ctx, `SELECT name,type,base_url,api_key_sealed IS NOT NULL,engine_kind,engine_node FROM providers ORDER BY name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []UIProvider{}
	for rows.Next() {
		var p UIProvider
		if e = rows.Scan(&p.Name, &p.Type, &p.BaseURL, &p.Configured, &p.EngineKind, &p.EngineNode); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UIProvider returns a UI-managed provider with its decrypted API key; ok is false when none exists.
func (s *Store) UIProvider(ctx context.Context, name string) (p config.Provider, ok bool, err error) {
	var sealed []byte
	var engineKind string
	e := s.DB.QueryRow(ctx, `SELECT type,base_url,api_key_sealed,engine_kind FROM providers WHERE name=$1`, name).
		Scan(&p.Type, &p.BaseURL, &sealed, &engineKind)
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
		p.Unauthenticated = engineKind != "" && p.APIKey == config.UnauthenticatedEngineKey
	}
	return p, true, nil
}

// PutUIProvider creates or updates a provider. A nil apiKey keeps the stored key
// only while type and base URL are unchanged: a stored key never follows a
// provider to a different origin, so the caller must supply a new one.
func (s *Store) PutUIProvider(ctx context.Context, name, typ, baseURL string, apiKey *string) error {
	var sealed []byte
	if apiKey != nil && *apiKey != "" {
		b, e := s.Cipher.Seal([]byte(*apiKey), "provider:"+name)
		if e != nil {
			return e
		}
		sealed = b
	}
	tag, e := s.DB.Exec(ctx, `INSERT INTO providers(name,type,base_url,api_key_sealed) VALUES($1,$2,$3,$4)
ON CONFLICT(name) DO UPDATE SET type=EXCLUDED.type,base_url=EXCLUDED.base_url,
 api_key_sealed=CASE WHEN providers.type=EXCLUDED.type AND providers.base_url=EXCLUDED.base_url
  THEN COALESCE(EXCLUDED.api_key_sealed,providers.api_key_sealed) ELSE EXCLUDED.api_key_sealed END,updated_at=now()
 WHERE providers.engine_kind='' OR (providers.type=EXCLUDED.type AND providers.base_url=EXCLUDED.base_url)`, name, typ, baseURL, sealed)
	if e==nil && tag.RowsAffected()==0 {return ErrInUse}
	return e
}

// DeleteUIProvider removes a provider unless a model alias still references it.
func (s *Store) DeleteUIProvider(ctx context.Context, name string) error {
	tx,e:=s.DB.Begin(ctx)
	if e!=nil {return e}
	defer tx.Rollback(ctx)
	var found string
	e=tx.QueryRow(ctx,`SELECT name FROM providers WHERE name=$1 FOR UPDATE`,name).Scan(&found)
	if e==pgx.ErrNoRows {return ErrNotFound}
	if e!=nil {return e}
	var used bool
	if e:=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM model_aliases WHERE config->>'provider'=$1)`,name).Scan(&used);e!=nil {return e}
	if used {return ErrInUse}
	if _,e=tx.Exec(ctx,`DELETE FROM providers WHERE name=$1`,name);e!=nil {return e}
	return tx.Commit(ctx)
}

// CreatePoolProvider is insert-only, using the same encrypted provider catalog.
func (s *Store) CreatePoolProvider(ctx context.Context,name,baseURL,key string) error {
	sealed,err:=s.Cipher.Seal([]byte(key),"provider:"+name)
	if err!=nil { return err }
	tag,err:=s.DB.Exec(ctx,`INSERT INTO providers(name,type,base_url,api_key_sealed) VALUES($1,'openai',$2,$3) ON CONFLICT DO NOTHING`,name,baseURL,sealed)
	if err==nil && tag.RowsAffected()==0 { return ErrInUse }
	return err
}
