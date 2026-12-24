package integration

import (
	"ant-queen/internal/config"
	"ant-queen/internal/store"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestExactCompletionCache(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { m := c.Models["fast"]; m.CacheTTLSeconds = 60; c.Models["fast"] = m })
	body := `{"model":"fast","temperature":0,"messages":[{"role":"user","content":"hello"}]}`
	send := func(token, payload, want string) store.Request {
		t.Helper()
		req, _ := http.NewRequest("POST", f.server.URL+"/v1/chat/completions", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Gateway-Cache", "use")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if want == "revoked" {
			if resp.StatusCode != 401 && resp.StatusCode != 403 {
				t.Fatalf("revoked key %d", resp.StatusCode)
			}
			return store.Request{}
		}
		if resp.StatusCode != 200 || resp.Header.Get("X-Gateway-Cache") != want || !strings.Contains(string(data), "Hello OpenAI") {
			t.Fatalf("want %s got %d %s %s", want, resp.StatusCode, resp.Header.Get("X-Gateway-Cache"), data)
		}
		return f.waitRequest(resp.Header.Get("X-Request-ID"), "completed")
	}
	first := send(f.token, body, "MISS")
	hit := send(f.token, body, "HIT")
	if first.ID == hit.ID || first.Cost == 0 || hit.Cost != 0 || hit.UsageStatus != "cache_hit" || hit.Input != 0 || hit.Output != 0 || f.calls.Load() != 1 {
		t.Fatalf("wrong settlement %+v %+v", first, hit)
	}
	_, other, err := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "second", Models: []string{"fast"}, RPM: 60, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	send(other, body, "MISS")
	send(f.token, strings.Replace(body, "hello", "new", 1), "MISS")
	send(f.token, strings.Replace(body, `"temperature":0`, `"temperature":1`, 1), "BYPASS")
	status, _, h := f.call("POST", "/v1/chat/completions", f.token, body, false)
	if status != 200 || h.Get("X-Gateway-Cache") != "" || f.calls.Load() != 5 {
		t.Fatal("implicit reuse", status, f.calls.Load())
	}
	if err := f.rt.Store.Revoke(t.Context(), f.key.ID); err != nil {
		t.Fatal(err)
	}
	send(f.token, body, "revoked")
}
