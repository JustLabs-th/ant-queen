package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"ant-queen/internal/store/dbgen"
)

// How a connector authenticates its callers upstream.
const (
	// ConnectorShared sends one stored bearer token for everyone who may use the connector.
	ConnectorShared = "shared"
	// ConnectorPerUser sends each person's own OAuth token, obtained when they connect their account.
	ConnectorPerUser = "per_user"
)

// Connector is an external tool server Ant Code reaches through POST /v1/mcp. It never carries
// the credential: only whether one is stored. For a shared connector the credential is the bearer
// token sent upstream; for a per_user connector it is the OAuth client secret.
type Connector struct {
	Name                 string `json:"name"`
	Kind                 string `json:"kind"`
	URL                  string `json:"url"`
	Enabled              bool   `json:"enabled"`
	CredentialConfigured bool   `json:"credential_configured"`
	Auth                 string `json:"auth"`
	OAuthIssuer          string `json:"oauth_issuer"`
	OAuthClientID        string `json:"oauth_client_id"`
	OAuthScopes          string `json:"oauth_scopes"`
	// AuthHeader is the header a shared credential is sent in; empty means Authorization: Bearer.
	AuthHeader     string    `json:"auth_header"`
	ConnectedUsers int64     `json:"connected_users"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ConnectorToken is one person's OAuth tokens for a per_user connector.
type ConnectorToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry"`
	// Account is how the upstream names the person (for example their Gitea user name).
	Account string `json:"-"`
}

// ErrTokenRevoked tells RefreshConnectorToken that the upstream no longer accepts the refresh
// token, so the stored connection is removed and the person must connect again.
var ErrTokenRevoked = errors.New("connector token revoked")

func connectorScope(name string) string { return "connector:" + name }

func tokenScope(connector, user string) string {
	return "connector-token:" + connector + ":" + user
}

func (s *Store) Connectors(ctx context.Context) ([]Connector, error) {
	rows, e := dbgen.New(s.DB).ListConnectors(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]Connector, 0, len(rows))
	for _, r := range rows {
		out = append(out, Connector{Name: r.Name, Kind: r.Kind, URL: r.Url, Enabled: r.Enabled, CredentialConfigured: r.CredentialConfigured,
			Auth: r.Auth, OAuthIssuer: r.OauthIssuer, OAuthClientID: r.OauthClientID, OAuthScopes: r.OauthScopes, AuthHeader: r.AuthHeader, ConnectedUsers: r.ConnectedUsers,
			CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time})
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
	return Connector{Name: r.Name, Kind: r.Kind, URL: r.Url, Enabled: r.Enabled, CredentialConfigured: r.CredentialSealed != nil,
		Auth: r.Auth, OAuthIssuer: r.OauthIssuer, OAuthClientID: r.OauthClientID, OAuthScopes: r.OauthScopes, AuthHeader: r.AuthHeader, ConnectedUsers: r.ConnectedUsers,
		CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}, nil
}

// ConnectorCredential unseals a connector's credential; "" when none is stored.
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
// one removes it. Changing how it authenticates (mode, issuer or OAuth client) disconnects
// everyone, since their tokens belong to the old setup.
func (s *Store) PutConnector(ctx context.Context, c Connector, credential *string) error {
	if c.Auth == "" {
		c.Auth = ConnectorShared
	}
	var sealed []byte
	if credential != nil && *credential != "" {
		var e error
		if sealed, e = s.Cipher.Seal([]byte(*credential), connectorScope(c.Name)); e != nil {
			return e
		}
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	q := dbgen.New(tx)
	old, e := q.GetConnector(ctx, c.Name)
	exists := e == nil
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	if e = q.PutConnector(ctx, dbgen.PutConnectorParams{Name: c.Name, Kind: c.Kind, Url: c.URL, Enabled: c.Enabled, CredentialSealed: sealed,
		Auth: c.Auth, OauthIssuer: c.OAuthIssuer, OauthClientID: c.OAuthClientID, OauthScopes: c.OAuthScopes, AuthHeader: c.AuthHeader}); e != nil {
		return e
	}
	if credential != nil && *credential == "" {
		if e = q.ClearConnectorCredential(ctx, c.Name); e != nil {
			return e
		}
	}
	if exists && (old.Auth != c.Auth || old.OauthIssuer != c.OAuthIssuer || old.OauthClientID != c.OAuthClientID) {
		if e = q.DeleteConnectorTokens(ctx, c.Name); e != nil {
			return e
		}
	}
	return tx.Commit(ctx)
}

// DeleteConnector removes a connector and every connection to it; ErrInUse while a policy or a
// live API key still grants it.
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

func (s *Store) openToken(connector, user string, sealed []byte, account string) (ConnectorToken, error) {
	b, e := s.Cipher.Open(sealed, tokenScope(connector, user))
	if e != nil {
		return ConnectorToken{}, e
	}
	var t ConnectorToken
	if e = json.Unmarshal(b, &t); e != nil {
		return ConnectorToken{}, e
	}
	t.Account = account
	return t, nil
}

func (s *Store) putToken(ctx context.Context, q *dbgen.Queries, connector, user string, t ConnectorToken) error {
	b, _ := json.Marshal(t)
	sealed, e := s.Cipher.Seal(b, tokenScope(connector, user))
	if e != nil {
		return e
	}
	exp := pgtype.Timestamptz{Time: t.Expiry, Valid: !t.Expiry.IsZero()}
	return q.PutConnectorToken(ctx, dbgen.PutConnectorTokenParams{Connector: connector, UserID: user, TokenSealed: sealed, Account: t.Account, ExpiresAt: exp})
}

// ConnectorToken returns a person's tokens for a connector; ErrNotFound when they have not connected.
func (s *Store) ConnectorToken(ctx context.Context, connector, user string) (ConnectorToken, error) {
	r, e := dbgen.New(s.DB).GetConnectorToken(ctx, dbgen.GetConnectorTokenParams{Connector: connector, UserID: user})
	if errors.Is(e, pgx.ErrNoRows) {
		return ConnectorToken{}, ErrNotFound
	}
	if e != nil {
		return ConnectorToken{}, e
	}
	return s.openToken(connector, user, r.TokenSealed, r.Account)
}

// SaveConnectorToken stores a person's tokens, replacing any earlier connection.
func (s *Store) SaveConnectorToken(ctx context.Context, connector, user string, t ConnectorToken) error {
	return s.putToken(ctx, dbgen.New(s.DB), connector, user, t)
}

// RefreshConnectorToken renews a person's tokens under a row lock, so concurrent calls refresh
// once even when the upstream rotates refresh tokens. refresh runs only while the stored token is
// still due (due reports that); if it returns ErrTokenRevoked the connection is removed and
// ErrNotFound returned.
func (s *Store) RefreshConnectorToken(ctx context.Context, connector, user string, due func(ConnectorToken) bool, refresh func(ConnectorToken) (ConnectorToken, error)) (ConnectorToken, error) {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return ConnectorToken{}, e
	}
	defer tx.Rollback(ctx)
	q := dbgen.New(tx)
	r, e := q.LockConnectorToken(ctx, dbgen.LockConnectorTokenParams{Connector: connector, UserID: user})
	if errors.Is(e, pgx.ErrNoRows) {
		return ConnectorToken{}, ErrNotFound
	}
	if e != nil {
		return ConnectorToken{}, e
	}
	t, e := s.openToken(connector, user, r.TokenSealed, r.Account)
	if e != nil {
		return ConnectorToken{}, e
	}
	if !due(t) { // another call refreshed it while this one waited for the lock
		return t, nil
	}
	next, e := refresh(t)
	if errors.Is(e, ErrTokenRevoked) {
		if _, e = q.DeleteConnectorToken(ctx, dbgen.DeleteConnectorTokenParams{Connector: connector, UserID: user}); e != nil {
			return ConnectorToken{}, e
		}
		if e = tx.Commit(ctx); e != nil {
			return ConnectorToken{}, e
		}
		return ConnectorToken{}, ErrNotFound
	}
	if e != nil {
		return ConnectorToken{}, e
	}
	if next.RefreshToken == "" { // the upstream kept the old refresh token
		next.RefreshToken = t.RefreshToken
	}
	if next.Account == "" {
		next.Account = t.Account
	}
	if e = s.putToken(ctx, q, connector, user, next); e != nil {
		return ConnectorToken{}, e
	}
	return next, tx.Commit(ctx)
}

// DeleteConnectorToken disconnects a person from a connector; ErrNotFound when they were not connected.
func (s *Store) DeleteConnectorToken(ctx context.Context, connector, user string) error {
	n, e := dbgen.New(s.DB).DeleteConnectorToken(ctx, dbgen.DeleteConnectorTokenParams{Connector: connector, UserID: user})
	if e == nil && n == 0 {
		return ErrNotFound
	}
	return e
}

// CreateConnectorOAuthState records an authorization in progress. Only the state's hash is kept.
func (s *Store) CreateConnectorOAuthState(ctx context.Context, state, connector, user, verifier string, ttl time.Duration) error {
	q := dbgen.New(s.DB)
	_ = q.PruneConnectorOAuthStates(ctx)
	return q.CreateConnectorOAuthState(ctx, dbgen.CreateConnectorOAuthStateParams{StateHash: Hash(state), Connector: connector, UserID: user, Verifier: verifier,
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(ttl), Valid: true}})
}

// TakeConnectorOAuthState consumes an authorization in progress; ErrNotFound when it is unknown,
// already used or expired.
func (s *Store) TakeConnectorOAuthState(ctx context.Context, state string) (connector, user, verifier string, err error) {
	r, e := dbgen.New(s.DB).TakeConnectorOAuthState(ctx, Hash(state))
	if errors.Is(e, pgx.ErrNoRows) {
		return "", "", "", ErrNotFound
	}
	return r.Connector, r.UserID, r.Verifier, e
}
