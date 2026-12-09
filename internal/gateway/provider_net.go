package gateway

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"ant-queen/internal/config"
)

// Providers may live on private networks or this machine (Ollama, vLLM and other local servers), but never at a
// cloud metadata service: a provider URL an Owner saved, or a name that later resolves there, must not turn the
// gateway's request into one for the machine's own cloud credentials.
//
// providerDialer checks the resolved address as a direct connection opens. Through an egress proxy
// (HTTPS_PROXY) the connection goes to the proxy, so metadataGuard also checks a request's host when it is an
// address; a name the proxy resolves is then the proxy's to police.
func providerDialer() *net.Dialer {
	return &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, e := net.SplitHostPort(address)
			if e != nil {
				return e
			}
			ip, e := netip.ParseAddr(host)
			if e != nil {
				return e
			}
			return checkProviderAddr(ip)
		},
	}
}

func checkProviderAddr(ip netip.Addr) error {
	if ip.IsUnspecified() || config.IsMetadataAddress(ip) {
		return fmt.Errorf("address %s is link-local or a cloud metadata service; a provider cannot live there", ip)
	}
	return nil
}

// metadataGuard refuses a provider request whose host is a metadata address before it is sent anywhere.
type metadataGuard struct{ next http.RoundTripper }

func (g metadataGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if ip, e := netip.ParseAddr(r.URL.Hostname()); e == nil {
		if e = checkProviderAddr(ip); e != nil {
			return nil, e
		}
	}
	return g.next.RoundTrip(r)
}
