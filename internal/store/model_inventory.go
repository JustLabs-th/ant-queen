package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"ant-queen/internal/config"
)

// PoolProviderVersion binds the credential and metadata to one provider row.
// It is never serialized to clients.
type PoolProviderVersion struct {
	Provider config.Provider
	UpdatedAt time.Time
}

func (s *Store) PoolProviderCredential(ctx context.Context,name string) (PoolProviderVersion,error) {
	var v PoolProviderVersion
	var sealed []byte
	err:=s.DB.QueryRow(ctx,`SELECT type,base_url,api_key_sealed,updated_at FROM providers WHERE name=$1 AND engine_kind=''`,name).
		Scan(&v.Provider.Type,&v.Provider.BaseURL,&sealed,&v.UpdatedAt)
	if errors.Is(err,pgx.ErrNoRows) {return v,ErrNotFound}
	if err!=nil {return v,err}
	if len(sealed)>0 {
		key,err:=s.Cipher.Open(sealed,"provider:"+name)
		if err!=nil {return v,err}
		v.Provider.APIKey=string(key)
	}
	return v,nil
}

// AddPoolDiscoveredModel is insert-only. For a UI provider, hold its row
// lock until commit, rejecting retargeting, rotation or deletion since the
// route check. A nil version is reserved for immutable operator config.
func (s *Store) AddPoolDiscoveredModel(ctx context.Context,alias string,m config.Model,version *PoolProviderVersion) error {
	b,err:=json.Marshal(m)
	if err!=nil {return err}
	tx,err:=s.DB.Begin(ctx)
	if err!=nil {return err}
	defer tx.Rollback(ctx)
	if version!=nil {
		var typ,base string
		var updated time.Time
		err=tx.QueryRow(ctx,`SELECT type,base_url,updated_at FROM providers WHERE name=$1 AND engine_kind='' FOR UPDATE`,m.Provider).Scan(&typ,&base,&updated)
		if errors.Is(err,pgx.ErrNoRows) {return ErrInUse}
		if err!=nil {return err}
		if !updated.Equal(version.UpdatedAt) || typ!=version.Provider.Type || base!=version.Provider.BaseURL {return ErrInUse}
	}
	tag,err:=tx.Exec(ctx,`INSERT INTO model_aliases(name,config) VALUES($1,$2) ON CONFLICT DO NOTHING`,alias,b)
	if err!=nil {return err}
	if tag.RowsAffected()==0 {return ErrInUse}
	return tx.Commit(ctx)
}
