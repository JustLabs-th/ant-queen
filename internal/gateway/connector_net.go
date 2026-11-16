package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"ant-queen/internal/config"
)

// ConnectorNet decides which connector URLs and addresses the gateway may reach. Connectors are
// called with server-side credentials on behalf of users, so a connector URL must not become a
// way into the gateway's own network (SSRF): https only, and no loopback, link-local (cloud
// metadata), multicast, unspecified or private addresses unless a private range is listed in
// connectors.allowed_cidrs. The check runs on the resolved address at connect time too, so a
// name that later resolves elsewhere (DNS rebinding) is still refused.
type ConnectorNet struct {
	allowed       []netip.Prefix
	insecureLocal bool
}

func NewConnectorNet(c config.Connectors) ConnectorNet {
	n := ConnectorNet{insecureLocal: c.AllowInsecureLocalhost}
	for _, cidr := range c.AllowedCIDRs {
		if p, e := netip.ParsePrefix(cidr); e == nil {
			n.allowed = append(n.allowed, p.Masked())
		}
	}
	return n
}

func isLocalhost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// CheckURL validates a connector URL as an Owner saves it.
func (n ConnectorNet) CheckURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.Hostname() == "" {
		return errors.New("the URL must be absolute, like https://tools.example/mcp")
	}
	if u.User != nil || u.Fragment != "" {
		return errors.New("the URL must not contain credentials or a fragment; put the credential in its own field")
	}
	local := isLocalhost(u.Hostname())
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && local && n.insecureLocal:
	default:
		return errors.New("the URL must use https (plain http only to localhost, with connectors.allow_insecure_localhost)")
	}
	if local && n.insecureLocal {
		return nil
	}
	if ip, e := netip.ParseAddr(u.Hostname()); e == nil {
		return n.CheckAddr(ip)
	}
	return nil
}

// CheckAddr refuses addresses outside the policy above.
func (n ConnectorNet) CheckAddr(ip netip.Addr) error {
	ip = ip.Unmap()
	if ip.IsLoopback() && n.insecureLocal {
		return nil
	}
	for _, p := range n.allowed {
		if p.Contains(ip) {
			return nil
		}
	}
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsPrivate() {
		return fmt.Errorf("address %s is internal; list its range in connectors.allowed_cidrs to allow it", ip)
	}
	// Shared address space (RFC 6598) and the IPv6 equivalents of metadata endpoints.
	for _, p := range []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd00:ec2::/32")} {
		if p.Contains(ip) {
			return fmt.Errorf("address %s is internal; list its range in connectors.allowed_cidrs to allow it", ip)
		}
	}
	return nil
}

// Client returns an HTTP client for connector calls: every connection is checked after DNS
// resolution, redirects are not followed, and each request is bounded by timeout.
func (n ConnectorNet) Client(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, e := net.SplitHostPort(address)
			if e != nil {
				return e
			}
			ip, e := netip.ParseAddr(host)
			if e != nil {
				return e
			}
			return n.CheckAddr(ip)
		},
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // a proxy would hide the real destination from the check above
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, addr)
	}
	return &http.Client{
		Transport: t,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("connector redirects are not followed")
		},
	}
}
