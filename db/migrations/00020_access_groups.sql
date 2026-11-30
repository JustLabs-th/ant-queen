-- +goose Up
-- One page per group (docs/worker-roles.md, "Two gates, then a role"). A policy may now list the IdP groups it
-- applies to, so it no longer has to be named like the group; a policy with no list still matches the group of
-- the same name, as before. access_groups says which groups may sign tools in (the "tool access" gate).
ALTER TABLE policies ADD COLUMN groups text[] NOT NULL DEFAULT '{}';

CREATE TABLE access_groups (
 name text PRIMARY KEY,
 tool_access boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE access_groups;
ALTER TABLE policies DROP COLUMN groups;
