-- +goose Up
-- Which groups may use tools is now chosen under "Roles from SSO" (settings key tool_groups), next to the other
-- group lists, so the per-group flag on the Access page goes away. Nothing had been recorded in it yet.
DROP TABLE access_groups;

-- +goose Down
CREATE TABLE access_groups (
 name text PRIMARY KEY,
 tool_access boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
