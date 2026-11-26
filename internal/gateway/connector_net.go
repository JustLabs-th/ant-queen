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
		// Config.Validate refuses these at load; dropping them here too means a range that
		// slips in another way still cannot open this machine or the metadata services.
		if p, e := netip.ParsePrefix(cidr); e == nil && config.ForbiddenCIDR(p) == "" {
			n.allowed = append(n.allowed, p.Masked())
		}
	}
	return n
}

// blockedRanges are special-purpose ranges a connector has no business reaching, beyond what
// netip classifies as loopback, private, link-local, multicast or unspecified.
var blockedRanges = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"100.64.0.0/10",    // shared address space (RFC 6598)
		"fd00:ec2::/32",    // AWS IPv6 metadata
		"0.0.0.0/8",        // "this network"
		"192.0.0.0/24",     // IETF protocol assignments
		"192.0.2.0/24",     // documentation (TEST-NET-1)
		"192.88.99.0/24",   // 6to4 relay anycast (deprecated)
		"198.18.0.0/15",    // benchmarking, often used inside networks
		"198.51.100.0/24",  // documentation (TEST-NET-2)
		"203.0.113.0/24",   // documentation (TEST-NET-3)
		"240.0.0.0/4",      // reserved, including the broadcast address
		"168.63.129.16/32", // Azure WireServer / metadata, a "public" address inside Azure
		"2001::/32",        // Teredo: carries an IPv4 address in an obfuscated form
		"2001:db8::/32",    // documentation
		"100::/64",         // discard-only
		"64:ff9b:1::/48",   // local-use NAT64: the embedded IPv4 address sits at a varying offset
		"::/96",            // deprecated IPv4-compatible addresses
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96") // RFC 6052 well-known NAT64 prefix
	sixToFour = netip.MustParsePrefix("2002::/16")    // 6to4
)

const internalFmt = "address %s is internal; list its range in connectors.allowed_cidrs to allow it"

// embeddedIPv4 returns the IPv4 address a translation-mechanism IPv6 address carries (NAT64,
// 6to4): a gateway on such a network would send the traffic to that IPv4 address, so the
// address is judged as if that were the destination.
func embeddedIPv4(ip netip.Addr) (netip.Addr, bool) {
	b := ip.As16()
	switch {
	case nat64.Contains(ip):
		return netip.AddrFrom4([4]byte(b[12:16])), true
	case sixToFour.Contains(ip):
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	return netip.Addr{}, false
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
	ip = ip.Unmap().WithZone("") // a zone would keep an address from matching any range
	if ip.IsLoopback() && n.insecureLocal {
		return nil
	}
	for _, p := range n.allowed {
		if p.Contains(ip) {
			return nil
		}
	}
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsPrivate() {
		return fmt.Errorf(internalFmt, ip)
	}
	for _, p := range blockedRanges {
		if p.Contains(ip) {
			return fmt.Errorf(internalFmt, ip)
		}
	}
	// An address that only wraps an IPv4 one (NAT64, 6to4) is as internal as that address.
	if v4, ok := embeddedIPv4(ip); ok {
		if e := n.CheckAddr(v4); e != nil {
			return fmt.Errorf("address %s carries %s: %w", ip, v4, e)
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
