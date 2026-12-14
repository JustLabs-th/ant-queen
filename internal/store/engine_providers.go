package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"ant-queen/internal/config"
)

// EngineProvider is safe metadata: never serialize the decrypted provider.
type EngineProvider struct {
	Name        string `json:"name"`
	Kind        string `json:"engine"`
	Node        string `json:"node"`
	Fingerprint string `json:"-"`
	BaseURL     string `json:"base_url"`
	Configured  bool   `json:"configured"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (s *Store) EngineProviders(ctx context.Context) ([]EngineProvider,error) {
	rows,err:=s.DB.Query(ctx,`SELECT name,engine_kind,engine_node,engine_fingerprint,base_url,api_key_sealed IS NOT NULL,updated_at
		FROM providers WHERE engine_kind <> '' ORDER BY name`)
	if err!=nil {return nil,err}
	defer rows.Close()
	out:=[]EngineProvider{}
	for rows.Next() {
		var p EngineProvider
		if err:=rows.Scan(&p.Name,&p.Kind,&p.Node,&p.Fingerprint,&p.BaseURL,&p.Configured,&p.UpdatedAt);err!=nil {return nil,err}
		out=append(out,p)
	}
	return out,rows.Err()
}

// EngineProviderCredential reads metadata and its key from one row version.
func (s *Store) EngineProviderCredential(ctx context.Context,name string) (EngineProvider,string,error) {
	var p EngineProvider
	var sealed []byte
	err:=s.DB.QueryRow(ctx,`SELECT name,engine_kind,engine_node,engine_fingerprint,base_url,api_key_sealed,updated_at
		FROM providers WHERE name=$1 AND engine_kind <> ''`,name).
		Scan(&p.Name,&p.Kind,&p.Node,&p.Fingerprint,&p.BaseURL,&sealed,&p.UpdatedAt)
	if errors.Is(err,pgx.ErrNoRows) {return p,"",ErrNotFound}
	if err!=nil {return p,"",err}
	if len(sealed)==0 {return p,"",nil}
	plain,err:=s.Cipher.Open(sealed,"provider:"+name)
	if err!=nil {return p,"",err}
	p.Configured=true
	return p,string(plain),nil
}

// CreateEngineProvider is insert-only, including on an origin conflict. It
// cannot replace an existing provider or change where its aliases route.
func (s *Store) CreateEngineProvider(ctx context.Context,p EngineProvider,key string) error {
	sealed,err:=s.Cipher.Seal([]byte(key),"provider:"+p.Name)
	if err!=nil {return err}
	tag,err:=s.DB.Exec(ctx,`INSERT INTO providers(name,type,base_url,api_key_sealed,engine_kind,engine_node,engine_fingerprint)
		VALUES($1,'openai',$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,p.Name,p.BaseURL,sealed,p.Kind,p.Node,p.Fingerprint)
	if err==nil && tag.RowsAffected()==0 {return ErrInUse}
	return err
}

// AddDiscoveredModel locks the exact provider version used for discovery;
// import must neither overwrite an existing alias nor race provider deletion.
func (s *Store) AddDiscoveredModel(ctx context.Context,name string,m config.Model,p EngineProvider) error {
	b,err:=json.Marshal(m)
	if err!=nil {return err}
	tx,err:=s.DB.Begin(ctx)
	if err!=nil {return err}
	defer tx.Rollback(ctx)
	var updated time.Time
	err=tx.QueryRow(ctx,`SELECT updated_at FROM providers WHERE name=$1 AND engine_kind <> '' FOR UPDATE`,p.Name).Scan(&updated)
	if errors.Is(err,pgx.ErrNoRows) {return ErrInUse}
	if err!=nil {return err}
	if !updated.Equal(p.UpdatedAt) {return ErrInUse}
	tag,err:=tx.Exec(ctx,`INSERT INTO model_aliases(name,config) VALUES($1,$2) ON CONFLICT DO NOTHING`,name,b)
	if err!=nil {return err}
	if tag.RowsAffected()==0 {return ErrInUse}
	return tx.Commit(ctx)
}
