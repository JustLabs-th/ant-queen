-- +goose Up
-- Access policy for SSO identities. name is an IdP group ("org-admins") or
-- "client:<azp>" for a service client. A caller's effective policy merges
-- every policy it matches; with no match the request is refused.
CREATE TABLE policies (
 name text PRIMARY KEY,
 allowed_models text[] NOT NULL,
 rpm integer NOT NULL CHECK (rpm>0),
 concurrency integer NOT NULL CHECK (concurrency>0),
 monthly_budget_microusd bigint NOT NULL DEFAULT 0 CHECK (monthly_budget_microusd>=0),
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- +goose Down
DROP TABLE policies;
