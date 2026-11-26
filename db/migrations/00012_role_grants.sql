-- +goose Up
-- The role and payload permission the operator's config (subjects, groups) granted a person at their last
-- sign-in. A role that still equals it has not been changed on the Users page, so it keeps following the
-- config: removing a subject from the config lowers their role at the next sign-in. A role that differs was
-- set by hand and is left alone. Existing rows are NULL: nothing is known about where their role came from,
-- so it is treated as set by hand until the person signs in again.
ALTER TABLE users
  ADD COLUMN granted_role text CHECK (granted_role IN ('owner','admin','viewer')),
  ADD COLUMN granted_payload boolean;
-- +goose Down
ALTER TABLE users DROP COLUMN granted_payload, DROP COLUMN granted_role;
