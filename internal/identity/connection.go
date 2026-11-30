package identity

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
)

// liveConn is a connection to the identity provider built from the settings an Owner saved in the
// Admin UI. fp says which settings it was built from.
type liveConn struct {
	fp       string
	cfg      config.Auth
	provider *oidc.Provider
	oauth    oauth2.Config
}

// Override applies the connection settings saved in the Admin UI over the config file's values.
// The secret is the plain client secret; empty keeps the config's.
func Override(c config.Auth, s store.SSOSettings, secret string) config.Auth {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	// The audience follows the client ID unless it was set on its own (as config loading does).
	followsClient := c.ServiceAudience == c.ClientID
	set(&c.Issuer, strings.TrimRight(s.Issuer, "/"))
	set(&c.ClientID, s.ClientID)
	set(&c.ClientSecret, secret)
	set(&c.GroupsClaim, s.GroupsClaim)
	set(&c.DeviceClientID, s.DeviceClientID)
	if s.ServiceAudience != "" {
		c.ServiceAudience = s.ServiceAudience
	} else if followsClient {
		c.ServiceAudience = c.ClientID
	}
	return c
}

func fingerprint(c config.Auth, redirect string) string {
	return store.Hash(strings.Join([]string{c.Issuer, c.ClientID, c.ClientSecret, c.ServiceAudience, c.GroupsClaim, c.DeviceClientID, redirect}, "\x00"))
}

// conn returns the identity-provider connection that applies now: the one built from the Admin UI
// settings when an Owner saved any, else the one made at start-up from the config file. A change
// made on this or another instance shows within the settings cache time (a few seconds). If the new
// provider cannot be reached, the previous connection keeps serving and the error is logged.
func (a *Auth) conn(ctx context.Context) (config.Auth, *oidc.Provider, oauth2.Config) {
	base := a.Config.Auth
	if a.Store == nil || a.Store.DB == nil || base.Mode != "oidc" {
		return base, a.Provider, a.OAuth
	}
	s, e := a.Store.Settings(ctx)
	if e != nil || s.SSO.Empty() {
		if e != nil {
			slog.Warn("settings unavailable; using the SSO connection already in use", "error", e)
			if lc := a.live.Load(); lc != nil {
				return lc.cfg, lc.provider, lc.oauth
			}
		}
		return base, a.Provider, a.OAuth
	}
	secret, e := a.Store.ClientSecret(s.SSO)
	if e != nil {
		slog.Error("stored SSO client secret cannot be read; using the config connection", "error", e)
		return base, a.Provider, a.OAuth
	}
	cfg := Override(base, s.SSO, secret)
	redirect := strings.TrimRight(a.Config.PublicURL, "/") + "/auth/callback"
	fp := fingerprint(cfg, redirect)
	if lc := a.live.Load(); lc != nil && lc.fp == fp {
		return lc.cfg, lc.provider, lc.oauth
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if lc := a.live.Load(); lc != nil && lc.fp == fp {
		return lc.cfg, lc.provider, lc.oauth
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, e := oidc.NewProvider(dctx, cfg.Issuer)
	if e != nil {
		slog.Error("the saved SSO issuer cannot be reached; the previous connection stays in use", "issuer", cfg.Issuer, "error", e)
		if lc := a.live.Load(); lc != nil {
			return lc.cfg, lc.provider, lc.oauth
		}
		return base, a.Provider, a.OAuth
	}
	lc := &liveConn{fp: fp, cfg: cfg, provider: p, oauth: oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: redirect, Scopes: []string{oidc.ScopeOpenID, "email", "profile"}}}
	a.live.Store(lc)
	return lc.cfg, lc.provider, lc.oauth
}

// Effective is the connection settings in force now (config plus what an Owner saved), without the
// client secret. Discovery and the Admin UI read it.
func (a *Auth) Effective(ctx context.Context) config.Auth {
	c, _, _ := a.conn(ctx)
	c.ClientSecret = ""
	return c
}
