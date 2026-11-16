package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"ant-queen/internal/store/dbgen"
)

// Connector is an external tool server Ant Code reaches through POST /v1/mcp. It never carries
// the credential: only whether one is stored. Use ConnectorCredential to unseal it for a call.
type Connector struct {
	Name                 string    `json:"name"`
	Kind                 string    `json:"kind"`
	URL                  string    `json:"url"`
	Enabled              bool      `json:"enabled"`
	CredentialConfigured bool      `json:"credential_configured"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

func connectorScope(name string) string { return "connector:" + name }

func (s *Store) Connectors(ctx context.Context) ([]Connector, error) {
	rows, e := dbgen.New(s.DB).ListConnectors(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]Connector, 0, len(rows))
	for _, r := range rows {
		out = append(out, Connector{Name: r.Name, Kind: r.Kind, URL: r.Url, Enabled: r.Enabled, CredentialConfigured: r.CredentialConfigured, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}

// Connector returns one connector; ErrNotFound when it does not exist.
func (s *Store) Connector(ctx context.Context, name string) (Connector, error) {
	r, e := dbgen.New(s.DB).GetConnector(ctx, name)
	if errors.Is(e, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	if e != nil {
		return Connector{}, e
	}
	return Connector{Name: r.Name, Kind: r.Kind, URL: r.Url, Enabled: r.Enabled, CredentialConfigured: r.CredentialSealed != nil, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}, nil
}

// ConnectorCredential unseals a connector's credential for an upstream call; "" when none is stored.
func (s *Store) ConnectorCredential(ctx context.Context, name string) (string, error) {
	r, e := dbgen.New(s.DB).GetConnector(ctx, name)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if e != nil || r.CredentialSealed == nil {
		return "", e
	}
	b, e := s.Cipher.Open(r.CredentialSealed, connectorScope(name))
	return string(b), e
}

// PutConnector creates or replaces a connector. A nil credential keeps the stored one; an empty
// one removes it.
func (s *Store) PutConnector(ctx context.Context, c Connector, credential *string) error {
	q := dbgen.New(s.DB)
	var sealed []byte
	if credential != nil && *credential != "" {
		var e error
		if sealed, e = s.Cipher.Seal([]byte(*credential), connectorScope(c.Name)); e != nil {
			return e
		}
	}
	if e := q.PutConnector(ctx, dbgen.PutConnectorParams{Name: c.Name, Kind: c.Kind, Url: c.URL, Enabled: c.Enabled, CredentialSealed: sealed}); e != nil {
		return e
	}
	if credential != nil && *credential == "" {
		return q.ClearConnectorCredential(ctx, c.Name)
	}
	return nil
}

// DeleteConnector removes a connector; ErrInUse while a policy or a live API key still grants it.
func (s *Store) DeleteConnector(ctx context.Context, name string) error {
	q := dbgen.New(s.DB)
	used, e := q.ConnectorInUse(ctx, name)
	if e != nil {
		return e
	}
	if used {
		return ErrInUse
	}
	n, e := q.DeleteConnector(ctx, name)
	if e == nil && n == 0 {
		return ErrNotFound
	}
	return e
}
