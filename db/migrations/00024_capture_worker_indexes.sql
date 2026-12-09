-- +goose NO TRANSACTION
-- +goose Up
-- The capture worker looks for unfinished requests gone quiet, finished ones still to archive and ones past
-- retention every few seconds. Without these it scans the whole table each time. CONCURRENTLY keeps a live
-- gateway writing while they are built, which is why this migration runs outside a transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS requests_unfinished_idx ON requests(last_activity_at) WHERE finished_at IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS requests_to_archive_idx ON requests(finished_at) WHERE finished_at IS NOT NULL AND archive_key IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS requests_expiry_idx ON requests(expires_at) WHERE finished_at IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS requests_expiry_idx;
DROP INDEX CONCURRENTLY IF EXISTS requests_to_archive_idx;
DROP INDEX CONCURRENTLY IF EXISTS requests_unfinished_idx;
