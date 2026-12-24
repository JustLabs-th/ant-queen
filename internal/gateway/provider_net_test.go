package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"ant-queen/internal/config"
)

func TestProviderClientRefusesMetadataButReachesLocalServers(t *testing.T) {
	g := New(config.Config{HeaderTimeout: time.Second}, nil, nil, prometheus.NewRegistry())
	for _, target := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fe80::1]/", "http://168.63.129.16/", "http://[::ffff:169.254.169.254]/"} {
		resp, e := g.Client.Get(target)
		if e == nil {
			resp.Body.Close()
			t.Fatalf("%s was reached", target)
		}
		if !strings.Contains(e.Error(), "metadata") {
			t.Fatalf("%s: refused for the wrong reason: %v", target, e)
		}
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer local.Close()
	resp, e := g.Client.Get(local.URL)
	if e != nil {
		t.Fatalf("a provider on this machine (a local model server) must stay reachable: %v", e)
	}
	resp.Body.Close()
}

func TestProviderPoolReuse(t *testing.T) {
	addresses := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addresses <- r.RemoteAddr
		io.WriteString(w, "ok")
	}))
	defer server.Close()
	transport := providerTransport(config.Config{}, 3)
	defer transport.CloseIdleConnections()
	if transport.MaxConnsPerHost != 3 || transport.MaxIdleConnsPerHost != 3 || transport.MaxIdleConns != 3 {
		t.Fatal("unexpected pool limits")
	}
	client := http.Client{Transport: transport}
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		body := &idleBody{ReadCloser: resp.Body, timeout: time.Second, cancel: cancel}
		data, err := io.ReadAll(body)
		body.Close()
		cancel()
		if err != nil || string(data) != "ok" {
			t.Fatal(err)
		}
	}
	if <-addresses != <-addresses {
		t.Fatal("connection was not reused")
	}
}

func TestIdleOnlyDuringRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &idleBody{ReadCloser: io.NopCloser(strings.NewReader("ab")), timeout: 20 * time.Millisecond, cancel: cancel}
	for i := 0; i < 2; i++ {
		if n, err := b.Read(make([]byte, 1)); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		time.Sleep(40 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatal("local processing triggered timeout")
		}
	}
}
