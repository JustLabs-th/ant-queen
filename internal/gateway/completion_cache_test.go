package gateway

import (
	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/store"
	"github.com/prometheus/client_golang/prometheus"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCompletionCache(t *testing.T) {
	c := newCompletionCache(prometheus.NewRegistry())
	body := []byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"yes"}}]}`)
	key := completionKey{}
	c.put(key, []byte(`{"error":"busy"}`), time.Minute)
	if c.get(key) != nil {
		t.Fatal("cached error")
	}
	c.put(key, body, time.Minute)
	if c.get(key) == nil {
		t.Fatal("miss")
	}
	c.put(key, body, time.Millisecond)
	for deadline := time.Now().Add(time.Second); c.get(key) != nil; {
		if time.Now().After(deadline) {
			t.Fatal("stale answer")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestCacheIsolation(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	r.Header.Set("X-Gateway-Cache", "use")
	temp := 0.0
	req := provider.Request{Temperature: &temp}
	k := store.Key{ID: "user", PolicyName: "one"}
	m := config.Model{CacheTTLSeconds: 60}
	p := config.Provider{APIKey: "old"}
	identity := func() (completionKey, bool) { return cacheIdentity(r, req, k, m, p, nil) }
	original, ok := identity()
	if !ok {
		t.Fatal("not eligible")
	}
	k.PolicyName = "two"
	if v, _ := identity(); v == original {
		t.Fatal("policy reused")
	}
	k.PolicyName = "one"
	p.APIKey = "rotated"
	if v, _ := identity(); v == original {
		t.Fatal("secret rotated")
	}
	req.Stream = true
	if _, ok := identity(); ok {
		t.Fatal("stream cached")
	}
	req.Stream = false
	req.Tools = []provider.Tool{{}}
	if _, ok := identity(); ok {
		t.Fatal("tools cached")
	}
	req.Tools = nil
	r.Header.Set("Cache-Control", "no-store")
	if _, ok := identity(); ok {
		t.Fatal("no-store ignored")
	}
}
