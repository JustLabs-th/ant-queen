package integration

import (
	"strings"
	"testing"
)

// Desktop clients find where to sign in from /.well-known/ant-queen, or from /v1/discovery where
// the proxies in front forward only /v1/*. Both answer the same, without authentication.
func TestDiscoveryUnderWellKnownAndV1(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	status, wellKnown, _ := f.call("GET", "/.well-known/ant-queen", "", "", false)
	if status != 200 || !strings.Contains(string(wellKnown), `"issuer":"`+m.server.URL+`"`) || !strings.Contains(string(wellKnown), `"audience":"gateway-test"`) {
		t.Fatalf("well-known: %d %s", status, wellKnown)
	}
	status, v1, _ := f.call("GET", "/v1/discovery", "", "", false)
	if status != 200 || string(v1) != string(wellKnown) {
		t.Fatalf("/v1/discovery differs: %d %s", status, v1)
	}

	// Without SSO there is nothing to discover.
	plain := newFixture(t, nil)
	for _, p := range []string{"/.well-known/ant-queen", "/v1/discovery"} {
		if status, b, _ := plain.call("GET", p, "", "", false); status != 404 {
			t.Fatalf("%s without SSO: %d %s", p, status, b)
		}
	}
}
