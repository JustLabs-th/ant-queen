package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/config"
)

func TestConnectorURLPolicy(t *testing.T) {
	strict := NewConnectorNet(config.Connectors{})
	lan := NewConnectorNet(config.Connectors{AllowedCIDRs: []string{"192.168.100.0/24"}})
	dev := NewConnectorNet(config.Connectors{AllowInsecureLocalhost: true})
	cases := []struct {
		net  ConnectorNet
		url  string
		okay bool
	}{
		{strict, "https://tools.example.com/mcp", true},
		{strict, "http://tools.example.com/mcp", false},
		{strict, "https://user:pw@tools.example.com/mcp", false},
		{strict, "https://tools.example.com/mcp#x", false},
		{strict, "ftp://tools.example.com", false},
		{strict, "/mcp", false},
		{strict, "https://169.254.169.254/latest/meta-data", false},
		{strict, "https://127.0.0.1/mcp", false},
		{strict, "https://[::1]/mcp", false},
		{strict, "https://10.0.0.5/mcp", false},
		{strict, "https://192.168.100.25/mcp", false},
		{strict, "https://[fd00:ec2::254]/", false},
		{strict, "https://100.64.1.1/", false},
		{lan, "https://192.168.100.25/mcp", true},
		{lan, "https://192.168.101.25/mcp", false},
		{lan, "https://169.254.169.254/", false},
		{strict, "http://localhost:9000/mcp", false},
		{dev, "http://localhost:9000/mcp", true},
		{dev, "http://127.0.0.1:9000/mcp", true},
		{dev, "http://10.0.0.5/mcp", false},
	}
	for _, c := range cases {
		if e := c.net.CheckURL(c.url); (e == nil) != c.okay {
			t.Errorf("%s: got %v, want allowed=%v", c.url, e, c.okay)
		}
	}
	if strict.CheckAddr(netip.MustParseAddr("::ffff:127.0.0.1")) == nil {
		t.Error("IPv4-mapped loopback must be refused")
	}
}

// A refused address is stopped when connecting, not only when the URL is saved, so a name that
// later resolves there (DNS rebinding) is caught too.
func TestConnectorClientRefusesInternalAtConnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
	if _, e := NewConnectorNet(config.Connectors{}).Client(2 * time.Second).Do(req); e == nil || !strings.Contains(e.Error(), "internal") {
		t.Fatalf("a loopback connection was allowed: %v", e)
	}
	ok, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
	resp, e := NewConnectorNet(config.Connectors{AllowInsecureLocalhost: true}).Client(2 * time.Second).Do(ok)
	if e != nil {
		t.Fatalf("dev mode should reach localhost: %v", e)
	}
	resp.Body.Close()
}
