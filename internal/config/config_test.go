package config

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestExampleDefaultsToOptionalSSO(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://gateway@localhost/gateway")
	t.Setenv("REDIS_URL", "redis://localhost:6379")
	t.Setenv("GATEWAY_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	c, e := Load("../../configs/example.yaml")
	if e != nil {
		t.Fatal(e)
	}
	if c.Auth.Mode != "disabled" || c.RequestTimeout != 10*time.Minute {
		t.Fatal("unexpected defaults")
	}
	c.Auth.Mode = "typo"
	if c.Validate() == nil {
		t.Fatal("unknown auth mode accepted")
	}
	c.Auth.Mode = "oidc"
	c.Auth.Issuer = ""
	if c.Validate() == nil {
		t.Fatal("incomplete SSO accepted")
	}
	c.Auth.Mode = "disabled"
	c.EncryptionKey = "short"
	if c.Validate() == nil {
		t.Fatal("invalid encryption key accepted")
	}
}

func TestAllowedCIDRsCannotCoverTheMachineOrMetadata(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://gateway@localhost/gateway")
	t.Setenv("REDIS_URL", "redis://localhost:6379")
	t.Setenv("GATEWAY_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	c, e := Load("../../configs/example.yaml")
	if e != nil {
		t.Fatal(e)
	}
	for _, cidr := range []string{"0.0.0.0/0", "::/0", "127.0.0.0/8", "127.0.0.2/32", "169.254.0.0/16", "169.254.170.0/24",
		"100.64.0.0/10", "fc00::/7", "fe80::/10", "168.63.129.16/32", "::ffff:10.0.0.0/104"} {
		c.Connectors.AllowedCIDRs = []string{cidr}
		if c.Validate() == nil {
			t.Errorf("%s was accepted", cidr)
		}
	}
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "192.168.100.0/24", "100.64.0.0/11", "fd12:3456::/32"} {
		c.Connectors.AllowedCIDRs = []string{cidr}
		if e := c.Validate(); e != nil {
			t.Errorf("%s was refused: %v", cidr, e)
		}
	}
}

// Without sign-in every caller is an Owner, so such a gateway may only listen on and be opened at this machine,
// unless the operator says in so many words that a development container is meant.
func TestDisabledAuthStaysOnLoopback(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://gateway@localhost/gateway")
	t.Setenv("REDIS_URL", "redis://localhost:6379")
	t.Setenv("GATEWAY_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	base, e := Load("../../configs/example.yaml")
	if e != nil {
		t.Fatal(e)
	}
	cases := []struct {
		listen, publicURL string
		allowRemote, ok   bool
	}{
		{"127.0.0.1:8080", "http://localhost:8080", false, true},
		{"[::1]:8080", "http://[::1]:8080", false, true},
		{"localhost:8080", "http://127.0.0.1:8080", false, true},
		{"0.0.0.0:8080", "http://localhost:8080", false, false},
		{":8080", "http://localhost:8080", false, false},
		{"10.0.0.5:8080", "http://localhost:8080", false, false},
		{"127.0.0.1:8080", "https://queen.corp.example", false, false},
		{"0.0.0.0:8080", "http://localhost:8080", true, true},
	}
	for _, c := range cases {
		cfg := base
		cfg.Listen, cfg.PublicURL, cfg.Auth.InsecureAllowRemote = c.listen, c.publicURL, c.allowRemote
		if e := cfg.Validate(); (e == nil) != c.ok {
			t.Errorf("listen %s, public_url %s, insecure_allow_remote %v: ok=%v, got %v", c.listen, c.publicURL, c.allowRemote, c.ok, e)
		}
	}
	// With SSO the gateway may listen anywhere.
	cfg := base
	cfg.Listen, cfg.PublicURL = "0.0.0.0:8080", "https://queen.corp.example"
	cfg.Auth.Mode, cfg.Auth.Issuer, cfg.Auth.ClientID, cfg.Auth.ClientSecret = "oidc", "https://sso.example", "queen", "secret"
	if e := cfg.Validate(); e != nil {
		t.Errorf("oidc on every interface: %v", e)
	}
}
