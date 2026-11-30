package store

import (
	"context"
	"encoding/base64"
	"errors"
)

// SSOSettings is the identity-provider connection set in the Admin UI. An empty field means "use the
// config file's value". The client secret is stored sealed with the gateway's encryption key and is
// never returned to the browser.
type SSOSettings struct {
	Issuer           string `json:"issuer,omitempty"`
	ClientID         string `json:"client_id,omitempty"`
	ClientSecretSeal string `json:"client_secret_sealed,omitempty"`
	ServiceAudience  string `json:"service_audience,omitempty"`
	DeviceClientID   string `json:"device_client_id,omitempty"`
	GroupsClaim      string `json:"groups_claim,omitempty"`
}

// Empty reports whether nothing is overridden.
func (s SSOSettings) Empty() bool { return s == SSOSettings{} }

const ssoSecretScope = "sso-client-secret"

// ClientSecret opens the stored client secret; empty when none is stored.
func (s *Store) ClientSecret(v SSOSettings) (string, error) {
	if v.ClientSecretSeal == "" {
		return "", nil
	}
	raw, e := base64.StdEncoding.DecodeString(v.ClientSecretSeal)
	if e != nil {
		return "", e
	}
	b, e := s.Cipher.Open(raw, ssoSecretScope)
	return string(b), e
}

// SaveSSO stores the connection. secret is the new client secret in plain text; empty keeps the
// one already stored. Passing an empty SSOSettings and no secret removes every override.
func (s *Store) SaveSSO(ctx context.Context, v SSOSettings, secret string) error {
	if s.Cipher == nil {
		return errors.New("no encryption key")
	}
	if secret != "" {
		sealed, e := s.Cipher.Seal([]byte(secret), ssoSecretScope)
		if e != nil {
			return e
		}
		v.ClientSecretSeal = base64.StdEncoding.EncodeToString(sealed)
	}
	if v.Empty() {
		return s.SetSetting(ctx, SSOKey, nil)
	}
	return s.SetSetting(ctx, SSOKey, v)
}
