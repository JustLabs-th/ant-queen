-- +goose Up
-- What the identity provider said about a person at their last browser sign-in, so an Owner can see which
-- claims exist when setting up the role mapping. One snapshot per person, replaced at each sign-in, and
-- shown only to that person.
ALTER TABLE users ADD COLUMN last_claims jsonb;
ALTER TABLE users ADD COLUMN last_claims_at timestamptz;

-- +goose Down
ALTER TABLE users DROP COLUMN last_claims_at;
ALTER TABLE users DROP COLUMN last_claims;
