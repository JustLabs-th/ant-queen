package infrastructure

import (
	"net/url"
	"testing"
)

func TestPoolRoute(t *testing.T) {
	controller, _ := url.Parse("http://controller:9000")
	if pool, ok := PoolRoute(controller, "http://Controller:9000/pools/coding/v1/"); !ok || pool != "coding" {
		t.Fatal(pool, ok)
	}
	for _, other := range []string{"http://engine:9000/pools/coding/v1", "https://controller:9000/pools/coding/v1", "http://controller:9000/v1", "http://controller:9000/pools/coding/v1?x=1", "://"} {
		if _, ok := PoolRoute(controller, other); ok {
			t.Fatal(other)
		}
	}
	if _, ok := PoolRoute(nil, "http://controller:9000/pools/coding/v1"); ok {
		t.Fatal("a pool without a controller")
	}
}
