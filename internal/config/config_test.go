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
