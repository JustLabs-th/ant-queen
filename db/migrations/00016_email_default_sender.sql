-- +goose Up
-- Who a message goes out as when the agent does not say: the company address ("system") or the person
-- it is sent for ("user"). See email_settings.allow_send_as_user.
ALTER TABLE email_settings ADD COLUMN default_sender text NOT NULL DEFAULT 'system' CHECK (default_sender IN ('system', 'user'));
-- +goose Down
ALTER TABLE email_settings DROP COLUMN default_sender;
