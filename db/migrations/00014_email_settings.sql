-- +goose Up
-- The mail settings an Owner enters in the Admin UI (Settings > Email), used by the built-in email
-- connector when the configuration file has no email section; the file wins when it has one. One row.
-- The SMTP password and the mail API token are sealed with the gateway encryption key
-- ("email:smtp_password" and "email:http_token" as associated data) and never leave the gateway.
CREATE TABLE email_settings (
 id boolean PRIMARY KEY DEFAULT true CHECK (id),
 enabled boolean NOT NULL DEFAULT true,
 transport text NOT NULL CHECK (transport IN ('smtp', 'http')),
 from_address text NOT NULL,
 allowed_domains text[] NOT NULL DEFAULT '{}',
 max_recipients integer NOT NULL DEFAULT 5,
 smtp_host text NOT NULL DEFAULT '',
 smtp_port integer NOT NULL DEFAULT 0,
 smtp_tls text NOT NULL DEFAULT 'starttls',
 smtp_username text NOT NULL DEFAULT '',
 smtp_hello_name text NOT NULL DEFAULT '',
 smtp_password_sealed bytea,
 http_url text NOT NULL DEFAULT '',
 http_token_sealed bytea,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- +goose Down
DROP TABLE email_settings;
