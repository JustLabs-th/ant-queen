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

func TestSpecialPurposeAddressesAreRefused(t *testing.T) {
	strict := NewConnectorNet(config.Connectors{})
	for _, a := range []string{
		"168.63.129.16",                    // Azure WireServer
		"169.254.169.254", "169.254.170.2", // cloud metadata, ECS task credentials
		"100.100.100.200",                                         // Alibaba Cloud metadata
		"192.0.0.192", "192.0.2.1", "198.51.100.7", "203.0.113.9", // protocol assignments, documentation
		"198.18.0.1", "198.19.255.254", // benchmarking
		"240.0.0.1", "255.255.255.255", // reserved, broadcast
		"0.1.2.3",                                                 // "this network"
		"64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b::a00:1", // NAT64 carrying metadata, loopback, private
		"64:ff9b:1::1",                        // local-use NAT64
		"2002:a9fe:a9fe::1", "2002:7f00:1::1", // 6to4 carrying metadata, loopback
		"2001:0:4136:e378:8000:63bf:3fff:fdd2", // Teredo
		"2001:db8::1", "100::1", "::8.8.8.8",   // documentation, discard, IPv4-compatible
		"fe80::1%eth0", "fd00:ec2::254%eth0", // a zone must not hide the range
	} {
		if strict.CheckAddr(netip.MustParseAddr(a)) == nil {
			t.Errorf("%s was allowed", a)
		}
	}
	// Ordinary public addresses, and ones that only wrap a public IPv4 address, still work.
	for _, a := range []string{"93.184.216.34", "8.8.8.8", "2606:4700:4700::1111", "64:ff9b::808:808", "2002:808:808::1"} {
		if e := strict.CheckAddr(netip.MustParseAddr(a)); e != nil {
			t.Errorf("%s was refused: %v", a, e)
		}
	}
}

func TestAllowedRangesApplyToWrappedAddresses(t *testing.T) {
	lan := NewConnectorNet(config.Connectors{AllowedCIDRs: []string{"192.168.100.0/24", "198.18.0.0/15"}})
	for _, a := range []string{"192.168.100.5", "64:ff9b::c0a8:6405", "198.18.4.4"} {
		if e := lan.CheckAddr(netip.MustParseAddr(a)); e != nil {
			t.Errorf("%s was refused: %v", a, e)
		}
	}
	for _, a := range []string{"192.168.101.5", "64:ff9b::a00:1", "169.254.169.254", "64:ff9b::a9fe:a9fe"} {
		if lan.CheckAddr(netip.MustParseAddr(a)) == nil {
			t.Errorf("%s was allowed", a)
		}
	}
}

// A range that would switch the policy off is ignored even when it reaches the gateway by a
// path other than config.Validate.
func TestForbiddenRangesNeverOpenTheMachineOrMetadata(t *testing.T) {
	broad := NewConnectorNet(config.Connectors{AllowedCIDRs: []string{"0.0.0.0/0", "::/0", "127.0.0.0/8", "169.254.0.0/16", "10.0.0.0/8"}})
	for _, a := range []string{"127.0.0.1", "127.0.0.2", "169.254.169.254", "0.0.0.0", "::1", "fd00:ec2::254", "8.8.8.8"} {
		if broad.CheckAddr(netip.MustParseAddr(a)) == nil && a != "8.8.8.8" {
			t.Errorf("%s was allowed by a forbidden range", a)
		}
	}
	if e := broad.CheckAddr(netip.MustParseAddr("10.1.2.3")); e != nil {
		t.Errorf("the legitimate 10.0.0.0/8 entry must still work: %v", e)
	}
}
