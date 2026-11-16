-- name: ListConnectors :many
SELECT name, kind, url, enabled, (credential_sealed IS NOT NULL)::boolean AS credential_configured, created_at, updated_at
FROM connectors ORDER BY name;
-- name: GetConnector :one
SELECT name, kind, url, enabled, credential_sealed, created_at, updated_at FROM connectors WHERE name=$1;
-- name: PutConnector :exec
-- A NULL credential keeps the stored one.
INSERT INTO connectors(name, kind, url, enabled, credential_sealed) VALUES($1, $2, $3, $4, $5)
ON CONFLICT(name) DO UPDATE SET kind=EXCLUDED.kind, url=EXCLUDED.url, enabled=EXCLUDED.enabled,
 credential_sealed=COALESCE(EXCLUDED.credential_sealed, connectors.credential_sealed), updated_at=now();
-- name: ClearConnectorCredential :exec
UPDATE connectors SET credential_sealed=NULL, updated_at=now() WHERE name=$1;
-- name: DeleteConnector :execrows
DELETE FROM connectors WHERE name=$1;
-- name: ConnectorInUse :one
SELECT (EXISTS(SELECT 1 FROM policies WHERE @name::text = ANY(allowed_connectors))
 OR EXISTS(SELECT 1 FROM api_keys WHERE revoked_at IS NULL AND @name::text = ANY(allowed_connectors)))::boolean AS in_use;
