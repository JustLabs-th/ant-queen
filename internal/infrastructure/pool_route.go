package infrastructure

import (
	"net/url"
	"strings"
)

// SameEndpoint compares host and port. A different scheme on the same port is the same endpoint.
func SameEndpoint(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	host := func(u *url.URL) string { return strings.TrimSuffix(u.Hostname(), ".") }
	return strings.EqualFold(host(a), host(b)) && port(a) == port(b)
}

// PoolRoute names the pool behind a provider's base URL when that URL is exactly a pool of this
// controller. Anything else, including a missing controller, is not a pool.
func PoolRoute(controller *url.URL, baseURL string) (string, bool) {
	u, err := url.Parse(baseURL)
	if controller == nil || err != nil || u.Hostname() == "" || !SameEndpoint(controller, u) ||
		u.Scheme != controller.Scheme || u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", false
	}
	parts := strings.Split(strings.TrimSuffix(u.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "pools" || parts[3] != "v1" || !nodeID.MatchString(parts[2]) {
		return "", false
	}
	return parts[2], true
}
