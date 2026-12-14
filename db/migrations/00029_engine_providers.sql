-- +goose Up
-- The provider row remains the sole credential source. These optional fields
-- describe an infrastructure registration, not a second provider protocol.
ALTER TABLE providers ADD COLUMN engine_kind text NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN engine_node text NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN engine_fingerprint text NOT NULL DEFAULT '';
ALTER TABLE providers ADD CONSTRAINT providers_engine_binding CHECK (
  (engine_kind = '' AND engine_node = '' AND engine_fingerprint = '') OR
  (type = 'openai' AND engine_kind IN ('vllm','tensorfold','sglang','llama.cpp','openai') AND engine_node <> '')
);
CREATE UNIQUE INDEX providers_engine_origin ON providers(base_url) WHERE engine_kind <> '';

-- +goose Down
DROP INDEX providers_engine_origin;
ALTER TABLE providers DROP CONSTRAINT providers_engine_binding;
ALTER TABLE providers DROP COLUMN engine_fingerprint;
ALTER TABLE providers DROP COLUMN engine_node;
ALTER TABLE providers DROP COLUMN engine_kind;
