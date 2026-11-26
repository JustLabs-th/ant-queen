-- +goose Up
-- The header a shared connector's credential is sent in. Empty means Authorization: Bearer
-- <credential>; otherwise <auth_header>: <credential> as is (for example Homarr's ApiKey or an
-- X-API-Key).
ALTER TABLE connectors ADD COLUMN auth_header text NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE connectors DROP COLUMN auth_header;
