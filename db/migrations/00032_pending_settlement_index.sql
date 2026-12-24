-- +goose NO TRANSACTION
-- +goose Up
-- Settlement looks up the reservations of one key that have not been moved to its balance yet (see
-- internal/store/settlement.go). Without this it scans every reservation ever made.
CREATE INDEX CONCURRENTLY IF NOT EXISTS budget_reservations_unsettled_idx ON budget_reservations(key_id) WHERE settled_at IS NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS budget_reservations_unsettled_idx;
