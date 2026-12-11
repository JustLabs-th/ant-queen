package httptransport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"ant-queen/internal/config"
)

func status(h http.Handler, host, path string) int {
	req := httptest.NewRequest(http.MethodGet, "http://placeholder"+path, nil)
	req.Host = host // what the browser put in the Host header
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func guarded(mode, publicURL string) http.Handler {
	c := config.Config{PublicURL: publicURL}
	c.Auth.Mode = mode
	return hostGuard(c)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
}

func TestHostGuardRefusesRebindingHostsOnTheAdminSurface(t *testing.T) {
	local := guarded("disabled", "http://localhost:8080")
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080", "LOCALHOST:8080", "localhost.:8080"} {
		if got := status(local, host, "/admin/api/requests"); got != http.StatusNoContent {
			t.Errorf("Host %q was refused: %d", host, got)
		}
	}
	for _, host := range []string{
		"evil.example:8080", // a rebinding page
		"evil.example",      // and without a port
		"localhost.evil.example:8080",
		"localhost:9999", // another port on the same machine
		"localhost",      // port 80
		"127.0.0.1.evil.example:8080",
		"192.168.1.20:8080", // another address of this machine
		"",
	} {
		if got := status(local, host, "/admin/api/requests"); got != http.StatusForbidden {
			t.Errorf("Host %q was allowed: %d", host, got)
		}
	}
}

func TestHostGuardCoversTheWholeAdminSurface(t *testing.T) {
	h := guarded("disabled", "http://localhost:8080")
	for _, path := range []string{"/admin", "/admin/", "/admin/api/requests/r1/payload", "/admin/_next/static/x.js", "/auth/login", "/auth/callback", "/metrics"} {
		if got := status(h, "evil.example:8080", path); got != http.StatusForbidden {
			t.Errorf("%s was reachable through a foreign Host: %d", path, got)
		}
		if got := status(h, "localhost:8080", path); got != http.StatusNoContent {
			t.Errorf("%s was refused for the right Host: %d", path, got)
		}
	}
	// Clients and probes use many names and are not browser-borne: /v1 needs a key anyway.
	for _, path := range []string{"/v1/chat/completions", "/v1/models", "/healthz", "/readyz", "/.well-known/ant-queen", "/administrator"} {
		if got := status(h, "gateway.internal:8080", path); got != http.StatusNoContent {
			t.Errorf("%s was refused for a foreign Host: %d", path, got)
		}
	}
}

func TestHostGuardFollowsPublicURL(t *testing.T) {
	h := guarded("disabled", "https://gw.corp.example")
	for _, host := range []string{"gw.corp.example", "gw.corp.example:443", "GW.Corp.Example"} {
		if got := status(h, host, "/admin"); got != http.StatusNoContent {
			t.Errorf("Host %q was refused: %d", host, got)
		}
	}
	// A public name does not make the loopback aliases valid.
	for _, host := range []string{"localhost", "127.0.0.1", "gw.corp.example:8443", "other.corp.example", "gw.corp.example.evil.example"} {
		if got := status(h, host, "/admin"); got != http.StatusForbidden {
			t.Errorf("Host %q was allowed: %d", host, got)
		}
	}
	ip := guarded("disabled", "http://127.0.0.1:3000")
	if status(ip, "localhost:3000", "/admin") != http.StatusNoContent || status(ip, "localhost:8080", "/admin") != http.StatusForbidden {
		t.Error("a loopback public_url allows the loopback names on its own port only")
	}
}

func TestHostGuardIsOffWithSSOAndRefusesWhenPublicURLIsUnusable(t *testing.T) {
	if got := status(guarded("oidc", "http://localhost:8080"), "evil.example", "/admin/api/me"); got != http.StatusNoContent {
		t.Errorf("with SSO the guard must not interfere: %d", got)
	}
	// If public_url cannot be read there is nothing to compare with: fail closed.
	if got := status(guarded("disabled", "://bad"), "localhost:8080", "/admin"); got != http.StatusForbidden {
		t.Errorf("an unusable public_url must not open the admin UI: %d", got)
	}
}

// The guard is wired into the real router, ahead of every route.
func TestRouterAppliesTheHostGuard(t *testing.T) {
	c := config.Config{PublicURL: "http://localhost:8080"}
	c.Auth.Mode = "disabled"
	h, _ := Router(c, nil, nil, nil, nil)
	for _, path := range []string{"/admin", "/admin/api/requests", "/auth/login", "/metrics"} {
		if got := status(h, "evil.example:8080", path); got != http.StatusForbidden {
			t.Errorf("%s through a foreign Host: %d", path, got)
		}
	}
	// A matching Host gets past the guard (there is no web UI configured here, so /admin is 404).
	if got := status(h, "localhost:8080", "/admin"); got != http.StatusNotFound {
		t.Errorf("/admin for the right Host: %d", got)
	}
	if got := status(h, "gateway.internal:8080", "/healthz"); got != http.StatusOK {
		t.Errorf("/healthz for any Host: %d", got)
	}
}
