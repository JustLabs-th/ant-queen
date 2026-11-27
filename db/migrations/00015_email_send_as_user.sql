-- +goose Up
-- Whether a message may go out under the address of the person it is sent for (the email tool's
-- send_as_me). Off for what exists today: the mail server or API may accept registered senders only.
ALTER TABLE email_settings ADD COLUMN allow_send_as_user boolean NOT NULL DEFAULT false;
-- +goose Down
ALTER TABLE email_settings DROP COLUMN allow_send_as_user;
