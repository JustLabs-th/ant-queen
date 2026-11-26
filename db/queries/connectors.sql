-- name: ListConnectors :many
SELECT name, kind, url, enabled, (credential_sealed IS NOT NULL)::boolean AS credential_configured,
 auth, oauth_issuer, oauth_client_id, oauth_scopes, auth_header,
 (SELECT count(*) FROM connector_tokens t WHERE t.connector = connectors.name)::bigint AS connected_users,
 created_at, updated_at
FROM connectors ORDER BY name;
-- name: GetConnector :one
SELECT name, kind, url, enabled, credential_sealed, auth, oauth_issuer, oauth_client_id, oauth_scopes, auth_header,
 (SELECT count(*) FROM connector_tokens t WHERE t.connector = connectors.name)::bigint AS connected_users,
 created_at, updated_at FROM connectors WHERE name=$1;
-- name: PutConnector :exec
-- A NULL credential keeps the stored one.
INSERT INTO connectors(name, kind, url, enabled, credential_sealed, auth, oauth_issuer, oauth_client_id, oauth_scopes, auth_header)
VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT(name) DO UPDATE SET kind=EXCLUDED.kind, url=EXCLUDED.url, enabled=EXCLUDED.enabled,
 credential_sealed=COALESCE(EXCLUDED.credential_sealed, connectors.credential_sealed),
 auth=EXCLUDED.auth, oauth_issuer=EXCLUDED.oauth_issuer, oauth_client_id=EXCLUDED.oauth_client_id,
 oauth_scopes=EXCLUDED.oauth_scopes, auth_header=EXCLUDED.auth_header, updated_at=now();
-- name: ClearConnectorCredential :exec
UPDATE connectors SET credential_sealed=NULL, updated_at=now() WHERE name=$1;
-- name: DeleteConnector :execrows
DELETE FROM connectors WHERE name=$1;
-- name: ConnectorInUse :one
SELECT (EXISTS(SELECT 1 FROM policies WHERE @name::text = ANY(allowed_connectors))
 OR EXISTS(SELECT 1 FROM api_keys WHERE revoked_at IS NULL AND @name::text = ANY(allowed_connectors)))::boolean AS in_use;
-- name: DeleteConnectorTokens :exec
DELETE FROM connector_tokens WHERE connector=$1;
-- name: GetConnectorToken :one
SELECT token_sealed, account, expires_at FROM connector_tokens WHERE connector=$1 AND user_id=$2;
-- name: LockConnectorToken :one
SELECT token_sealed, account, expires_at FROM connector_tokens WHERE connector=$1 AND user_id=$2 FOR UPDATE;
-- name: PutConnectorToken :exec
INSERT INTO connector_tokens(connector, user_id, token_sealed, account, expires_at) VALUES($1, $2, $3, $4, $5)
ON CONFLICT(connector, user_id) DO UPDATE SET token_sealed=EXCLUDED.token_sealed, account=EXCLUDED.account,
 expires_at=EXCLUDED.expires_at, updated_at=now();
-- name: DeleteConnectorToken :execrows
DELETE FROM connector_tokens WHERE connector=$1 AND user_id=$2;
-- name: CreateConnectorOAuthState :exec
INSERT INTO connector_oauth_states(state_hash, connector, user_id, verifier, expires_at) VALUES($1, $2, $3, $4, $5);
-- name: TakeConnectorOAuthState :one
DELETE FROM connector_oauth_states WHERE state_hash=$1 AND expires_at > now() RETURNING connector, user_id, verifier;
-- name: PruneConnectorOAuthStates :exec
DELETE FROM connector_oauth_states WHERE expires_at <= now();
