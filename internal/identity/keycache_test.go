package identity

import (
	"fmt"
	"testing"
	"time"
)

func TestKeyCacheKeepsAKeyUntilTTLOrTokenExpiry(t *testing.T) {
	var c keyCache
	now := time.Unix(1_000_000, 0)
	if _, ok := c.get("tok", now); ok {
		t.Fatal("an empty cache has nothing")
	}
	c.put("tok", "k1", now.Add(time.Hour), now)
	if id, ok := c.get("tok", now.Add(keyCacheTTL-time.Second)); !ok || id != "k1" {
		t.Fatal("a key is reused within the TTL")
	}
	if _, ok := c.get("tok", now.Add(keyCacheTTL)); ok {
		t.Fatal("a key is not reused past the TTL")
	}
	if _, ok := c.get("other", now); ok {
		t.Fatal("another token does not get this key")
	}
	c.put("short", "k1", now.Add(10*time.Second), now)
	if _, ok := c.get("short", now.Add(10*time.Second)); ok {
		t.Fatal("a key is not reused past its token's expiry")
	}
}

func TestKeyCacheStaysBounded(t *testing.T) {
	var c keyCache
	now := time.Unix(1_000_000, 0)
	for i := 0; i < keyCacheLimit*2; i++ {
		c.put(fmt.Sprint(i), "k", time.Time{}, now)
	}
	if n := len(c.entries); n > keyCacheLimit {
		t.Fatalf("%d entries, limit %d", n, keyCacheLimit)
	}
	// Expired entries make room before live ones are dropped.
	later := now.Add(keyCacheTTL)
	c.put("fresh", "f", time.Time{}, later)
	c.put("fresh2", "f2", time.Time{}, later)
	if _, ok := c.get("fresh", later); !ok {
		t.Fatal("a live entry was dropped while expired ones were kept")
	}
}
