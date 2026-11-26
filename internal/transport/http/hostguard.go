package httptransport

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"ant-queen/internal/config"
)

// hostGuard protects the admin surface when auth.mode is "disabled".
//
// In that mode every request is an Owner who may read captured prompts and responses, and the
// only protection is that the port is not reachable from elsewhere. DNS rebinding gets round it
// through the user's own browser: a page on evil.example whose name later resolves to 127.0.0.1
// makes the browser send same-origin requests to this server, and the CSRF check, which only
// covers requests that change something, does not stop it from reading. The attacker cannot set
// the Host header, which stays "evil.example", so requests whose Host is not the address the
// admin UI is opened at (public_url, or its loopback aliases) are refused.
//
// With oidc the session cookie belongs to the real host and a rebinding page has none, so the
// guard is off. /v1 and the health probes are left alone: /v1 needs an API key, and clients and
// probes reach them by many names.
func hostGuard(c config.Config) func(http.Handler) http.Handler {
	if c.Auth.Mode != "disabled" {
		return func(next http.Handler) http.Handler { return next }
	}
	allowed, ok := allowedHosts(c.PublicURL)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if guardedPath(r.URL.Path) && (!ok || !allowed.has(r.Host)) {
				http.Error(w, "this Host is not allowed for the admin UI; open it at "+c.PublicURL+" or set public_url to the address you use", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// guardedPath is the part of the server that serves the admin UI and its API, sign-in and metrics.
func guardedPath(p string) bool {
	return p == "/admin" || strings.HasPrefix(p, "/admin/") || strings.HasPrefix(p, "/auth/") || p == "/metrics"
}

type hostSet struct {
	names map[string]bool // lower-case host names without a trailing dot
	port  string          // the port, with the scheme's default filled in
	dflt  string          // the default port of public_url's scheme
}

// allowedHosts lists the hosts the admin UI may be opened at: public_url's, and when that is a
// loopback address also localhost, 127.0.0.1 and ::1 on the same port.
func allowedHosts(publicURL string) (hostSet, bool) {
	u, e := url.Parse(publicURL)
	if e != nil || u.Hostname() == "" {
		return hostSet{}, false
	}
	s := hostSet{names: map[string]bool{}, dflt: "80"}
	if u.Scheme == "https" {
		s.dflt = "443"
	}
	s.port = u.Port()
	if s.port == "" {
		s.port = s.dflt
	}
	host := normalizeHost(u.Hostname())
	s.names[host] = true
	if isLoopbackName(host) {
		for _, h := range []string{"localhost", "127.0.0.1", "::1"} {
			s.names[h] = true
		}
	}
	return s, true
}

func (s hostSet) has(hostHeader string) bool {
	host, port := hostHeader, ""
	if h, p, e := net.SplitHostPort(hostHeader); e == nil {
		host, port = h, p
	}
	// A bare "[::1]" has no port and SplitHostPort refuses it.
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if port == "" {
		port = s.dflt
	}
	return port == s.port && s.names[normalizeHost(host)]
}

func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

func isLoopbackName(h string) bool {
	if h == "localhost" {
		return true
	}
	ip, e := netip.ParseAddr(h)
	return e == nil && ip.IsLoopback()
}
