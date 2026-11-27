package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"ant-queen/internal/mailer"
)

const (
	emailPasswordScope = "email:smtp_password"
	emailTokenScope    = "email:http_token"
)

// EmailSettings are the mail settings stored from the Admin UI. Config carries the unsealed
// secrets, so it is for the gateway's own use and is never sent to a browser.
type EmailSettings struct {
	Enabled   bool
	Config    mailer.Config
	UpdatedAt time.Time
}

// EmailSettings returns the stored mail settings, or nil when none were saved.
func (s *Store) EmailSettings(ctx context.Context) (*EmailSettings, error) {
	var (
		out                   EmailSettings
		pwSealed, tokenSealed []byte
	)
	c := &out.Config
	e := s.DB.QueryRow(ctx, `SELECT enabled, transport, from_address, allowed_domains, max_recipients, allow_send_as_user, default_sender,
 smtp_host, smtp_port, smtp_tls, smtp_username, smtp_hello_name, smtp_password_sealed,
 http_url, http_token_sealed, updated_at FROM email_settings WHERE id`).Scan(
		&out.Enabled, &c.Transport, &c.From, &c.AllowedDomains, &c.MaxRecipients, &c.AllowSendAsUser, &c.DefaultSender,
		&c.SMTP.Host, &c.SMTP.Port, &c.SMTP.TLS, &c.SMTP.Username, &c.SMTP.HelloName, &pwSealed,
		&c.HTTP.URL, &tokenSealed, &out.UpdatedAt)
	if e == pgx.ErrNoRows {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if len(pwSealed) > 0 {
		b, e := s.Cipher.Open(pwSealed, emailPasswordScope)
		if e != nil {
			return nil, e
		}
		c.SMTP.Password = string(b)
	}
	if len(tokenSealed) > 0 {
		b, e := s.Cipher.Open(tokenSealed, emailTokenScope)
		if e != nil {
			return nil, e
		}
		c.HTTP.Token = string(b)
	}
	return &out, nil
}

// PutEmailSettings saves the mail settings. In c the secrets are the values to keep: the caller
// merges what the person typed with what is stored (see Admin.PutEmail), so an empty one is cleared.
func (s *Store) PutEmailSettings(ctx context.Context, enabled bool, c mailer.Config) error {
	var pw, token []byte
	var e error
	if c.SMTP.Password != "" {
		if pw, e = s.Cipher.Seal([]byte(c.SMTP.Password), emailPasswordScope); e != nil {
			return e
		}
	}
	if c.HTTP.Token != "" {
		if token, e = s.Cipher.Seal([]byte(c.HTTP.Token), emailTokenScope); e != nil {
			return e
		}
	}
	defaultSender := c.DefaultSender
	if defaultSender == "" {
		defaultSender = "system"
	}
	domains := c.AllowedDomains
	if domains == nil {
		domains = []string{}
	}
	_, e = s.DB.Exec(ctx, `INSERT INTO email_settings(id, enabled, transport, from_address, allowed_domains, max_recipients, allow_send_as_user, default_sender,
 smtp_host, smtp_port, smtp_tls, smtp_username, smtp_hello_name, smtp_password_sealed, http_url, http_token_sealed)
VALUES(true, $1, $2, $3, $4, $5, $14, $15, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT(id) DO UPDATE SET enabled=EXCLUDED.enabled, transport=EXCLUDED.transport, from_address=EXCLUDED.from_address,
 allowed_domains=EXCLUDED.allowed_domains, max_recipients=EXCLUDED.max_recipients, allow_send_as_user=EXCLUDED.allow_send_as_user, default_sender=EXCLUDED.default_sender, smtp_host=EXCLUDED.smtp_host,
 smtp_port=EXCLUDED.smtp_port, smtp_tls=EXCLUDED.smtp_tls, smtp_username=EXCLUDED.smtp_username,
 smtp_hello_name=EXCLUDED.smtp_hello_name, smtp_password_sealed=EXCLUDED.smtp_password_sealed,
 http_url=EXCLUDED.http_url, http_token_sealed=EXCLUDED.http_token_sealed, updated_at=now()`,
		enabled, c.Transport, c.From, domains, c.MaxRecipients,
		c.SMTP.Host, c.SMTP.Port, c.SMTP.TLS, c.SMTP.Username, c.SMTP.HelloName, pw, c.HTTP.URL, token, c.AllowSendAsUser, defaultSender)
	return e
}

// DeleteEmailSettings removes the stored mail settings, secrets included.
func (s *Store) DeleteEmailSettings(ctx context.Context) error {
	_, e := s.DB.Exec(ctx, `DELETE FROM email_settings WHERE id`)
	return e
}
