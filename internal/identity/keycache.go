package identity

import (
	"sync"
	"time"

	"ant-queen/internal/store"
)

// keyCacheTTL is how long the accounting key an identity provider's token resolved to is reused. Resolving it
// writes the person and their key; doing that on every model call made each call several database writes. The
// key itself is still read on every call, so revoking it applies at once; a change to someone's roles or policy
// reaches a token already in use within this time.
const keyCacheTTL = time.Minute

// keyCacheLimit bounds the memory the cache takes, whatever the number of tokens presented.
const keyCacheLimit = 10000

// keyCache remembers the ID of the accounting key a bearer token resolved to, until the earlier of keyCacheTTL
// and the token's own expiry. The zero value is ready to use.
type keyCache struct {
	mu      sync.Mutex
	entries map[string]cachedKey
}

type cachedKey struct {
	keyID string
	until time.Time
}

func (c *keyCache) get(token string, now time.Time) (keyID string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[store.Hash(token)]
	if !ok || !now.Before(v.until) {
		return "", false
	}
	return v.keyID, true
}

func (c *keyCache) put(token, keyID string, tokenExpiry, now time.Time) {
	until := now.Add(keyCacheTTL)
	if !tokenExpiry.IsZero() && tokenExpiry.Before(until) {
		until = tokenExpiry
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= keyCacheLimit {
		c.entries = c.withoutExpired(now)
	}
	c.entries[store.Hash(token)] = cachedKey{keyID, until}
}

// withoutExpired keeps the entries still valid, or starts afresh when that is still too many.
func (c *keyCache) withoutExpired(now time.Time) map[string]cachedKey {
	kept := map[string]cachedKey{}
	for h, v := range c.entries {
		if now.Before(v.until) {
			kept[h] = v
		}
	}
	if len(kept) >= keyCacheLimit {
		return map[string]cachedKey{}
	}
	return kept
}
