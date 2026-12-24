package gateway

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/store"
	"github.com/prometheus/client_golang/prometheus"
)

const maxCachedBody = 256 << 10

type completionKey [32]byte
type cachedAnswer struct {
	key     completionKey
	body    []byte
	expires time.Time
	timer   *time.Timer
}

// Local only. Retain no raw prompts, API keys or bearer tokens in the index.
// Entry timers also evict expired answers when the gateway falls idle.
type completionCache struct {
	mu      sync.Mutex
	size    int
	lru     list.List
	entries map[completionKey]*list.Element
	events  *prometheus.CounterVec
}

func newCompletionCache(reg *prometheus.Registry) *completionCache {
	events := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "gateway_completion_cache_total", Help: "Exact completion cache hits, misses and evictions."}, []string{"result"})
	reg.MustRegister(events)
	return &completionCache{entries: make(map[completionKey]*list.Element), events: events}
}

func forbidsCache(h http.Header) bool {
	v := strings.ToLower(strings.Join(h.Values("Cache-Control"), ","))
	return strings.Contains(v, "no-store") || strings.Contains(v, "no-cache") || strings.Contains(v, "max-age=0")
}

func cacheIdentity(r *http.Request, req provider.Request, k store.Key, m config.Model, p config.Provider, raw []byte) (completionKey, bool) {
	if r.URL.Path != "/v1/chat/completions" || m.CacheTTLSeconds <= 0 || m.Adaptive || req.Stream || req.Temperature == nil || *req.Temperature != 0 || len(req.Tools) > 0 || len(req.ToolChoice) > 0 || provider.HasImages(req) || r.Header.Get("X-Gateway-Cache") != "use" || forbidsCache(r.Header) {
		return completionKey{}, false
	}
	for _, msg := range req.Messages {
		if msg.Role == "tool" || len(msg.ToolCalls) > 0 || msg.ToolCallID != "" {
			return completionKey{}, false
		}
	}
	// Hash the effective policy, resolved deployment and caller credentials as
	// well as the exact request. Rotation and remapping cannot reuse old data.
	scope, err := json.Marshal([]any{r.URL.Path, k, k.Worker, m, p, p.Unauthenticated, sha256.Sum256([]byte(token(r))), sha256.Sum256(raw)})
	if err != nil {
		return completionKey{}, false
	}
	return sha256.Sum256(scope), true
}

func (c *completionCache) remove(e *list.Element) {
	a := e.Value.(*cachedAnswer)
	if c.entries[a.key] != e {
		return
	}
	a.timer.Stop()
	delete(c.entries, a.key)
	c.lru.Remove(e)
	c.size -= len(a.body)
	c.events.WithLabelValues("evicted").Inc()
}

func (c *completionCache) get(key completionKey) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		a := e.Value.(*cachedAnswer)
		if time.Now().Before(a.expires) {
			c.lru.MoveToFront(e)
			c.events.WithLabelValues("hit").Inc()
			return a.body
		}
		c.remove(e)
	}
	c.events.WithLabelValues("miss").Inc()
	return nil
}

func (c *completionCache) put(key completionKey, body []byte, ttl time.Duration) {
	if len(body) > maxCachedBody || ttl <= 0 {
		return
	}
	var response struct {
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Role     string          `json:"role"`
				Content  string          `json:"content"`
				Calls    json.RawMessage `json:"tool_calls"`
				Function json.RawMessage `json:"function_call"`
				Refusal  json.RawMessage `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &response) != nil || response.Error != nil || len(response.Choices) != 1 {
		return
	}
	choice := response.Choices[0]
	msg := choice.Message
	if choice.Finish != "stop" || msg.Role != "assistant" || msg.Content == "" || msg.Calls != nil || msg.Function != nil || msg.Refusal != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev := c.entries[key]; prev != nil {
		c.remove(prev)
	}
	for c.size+len(body) > 16<<20 || c.lru.Len() >= 1024 {
		c.remove(c.lru.Back())
	}
	a := &cachedAnswer{key: key, body: append([]byte(nil), body...), expires: time.Now().Add(ttl)}
	e := c.lru.PushFront(a)
	c.entries[key] = e
	c.size += len(body)
	a.timer = time.AfterFunc(ttl, func() { c.mu.Lock(); defer c.mu.Unlock(); c.remove(e) })
}
