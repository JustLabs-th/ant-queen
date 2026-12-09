package gateway

import (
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
