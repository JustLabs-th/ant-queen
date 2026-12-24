package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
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

func providerTransport(c config.Config, limit int) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = providerDialer().DialContext
	t.ResponseHeaderTimeout = c.HeaderTimeout
	// Admission bounds demand. Keep a bounded warm pool even if the operator
	// configures a very high concurrency limit for HTTP/2 workloads.
	t.ReadBufferSize = 16 << 10
	t.MaxConnsPerHost = limit
	t.MaxIdleConns = min(limit, 512)
	t.MaxIdleConnsPerHost = min(limit, 200)
	return t
}

func idleTimeout(c config.Config, name string) time.Duration {
	if d := c.ProviderIdleTimeout[name]; d > 0 {
		return d
	}
	if c.UpstreamIdleTimeout > 0 {
		return c.UpstreamIdleTimeout
	}
	return 2 * time.Minute
}

var errUpstreamIdle = errors.New("upstream body read timed out")

// One timer per response, armed only during a blocking read. Cancel the
// request stream, never the shared HTTP/2 connection or the audit context.
type idleBody struct {
	io.ReadCloser
	timeout time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
	expired bool
}

func (b *idleBody) Read(p []byte) (int, error) {
	if b.expired {
		return 0, errUpstreamIdle
	}
	if b.timer == nil {
		b.timer = time.AfterFunc(b.timeout, b.cancel)
	} else {
		b.timer.Reset(b.timeout)
	}
	n, err := b.ReadCloser.Read(p)
	if !b.timer.Stop() {
		b.expired = true
		return n, errUpstreamIdle
	}
	return n, err
}
