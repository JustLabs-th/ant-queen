package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"ant-queen/db"
	"ant-queen/internal/app"
	"ant-queen/internal/capture"
	"ant-queen/internal/config"
	"ant-queen/internal/identity"
	"ant-queen/internal/jobs"
	"ant-queen/internal/store"
	httptransport "ant-queen/internal/transport/http"
)

type fixture struct {
	t      testing.TB
	rt     *app.Runtime
	c      config.Config
	server *httptest.Server
	up     *httptest.Server
	redis  *miniredis.Miniredis
	token  string
	key    store.Key
	calls  atomic.Int32
	// maxTokens is the max_tokens of the last request that reached the OpenAI-style upstream.
	maxTokens atomic.Int64
	// lastBody is the body of the last request that reached the upstream.
	lastBody atomic.Value
	mode     atomic.Value
	// explicitRoles turns off the convenience below, for tests of the role model itself.
	explicitRoles bool
	// jobs runs worker jobs; tests drive the scheduler themselves (jobs.Scheduler.Tick).
	jobs *jobs.Runner
}

func newFixture(t testing.TB, adjust func(*config.Config)) *fixture {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx := context.Background()
	admin, e := pgxpool.New(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	schema := "test_" + strings.ToLower(store.ID())
	persistent := t.Name() == "TestBrowserFixture" && os.Getenv("BROWSER_FIXTURE_STOP") != "" && os.Getenv("BROWSER_FIXTURE_SCHEMA") != ""
	if persistent {
		schema = os.Getenv("BROWSER_FIXTURE_SCHEMA")
		if !regexp.MustCompile(`^preview_[a-z0-9_]{1,48}$`).MatchString(schema) {
			t.Fatal("preview schema must start with preview_ and contain lowercase letters, digits or underscores")
		}
	}
	if _, e = admin.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+schema); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if !persistent {
			_, _ = admin.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		}
		admin.Close()
	})
	u, e := url.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	dsn = u.String()
	if e = db.Migrate(ctx, dsn); e != nil {
		t.Fatal(e)
	}
	f := &fixture{t: t}
	f.mode.Store("normal")
	f.redis = miniredis.RunT(t)
	f.up = httptest.NewServer(http.HandlerFunc(f.upstream))
	t.Cleanup(f.up.Close)
	f.c = config.Config{Listen: "127.0.0.1:0", PublicURL: "http://gateway.test", DatabaseURL: dsn, RedisURL: "redis://" + f.redis.Addr(), EncryptionKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)), Auth: config.Auth{Mode: "disabled"}, SignInPerMinute: 1000, MaxRequestBytes: 2 << 20, RequestTimeout: 3 * time.Second, HeaderTimeout: time.Second, Providers: map[string]config.Provider{"openai": {Type: "openai", BaseURL: f.up.URL + "/v1", APIKey: "upstream-secret"}, "anthropic": {Type: "anthropic", BaseURL: f.up.URL + "/v1", APIKey: "anthropic-secret"}}, Models: map[string]config.Model{"fast": {Provider: "openai", Model: "mock-openai", MaxInputTokens: 10000, MaxOutputTokens: 1000, InputUSDPerMillion: 1, OutputUSDPerMillion: 2}, "quality": {Provider: "anthropic", Model: "mock-claude", MaxInputTokens: 10000, MaxOutputTokens: 1000, InputUSDPerMillion: 1, OutputUSDPerMillion: 2}}, Capture: config.Capture{Storage: "filesystem", Directory: t.TempDir(), RetentionDays: 30, ArchiveAfter: time.Nanosecond}}
	if adjust != nil {
		adjust(&f.c)
	}
	f.rt, e = app.Open(ctx, f.c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(f.rt.Close)
	auth, e := identity.New(ctx, f.c, f.rt.Store)
	if e != nil {
		t.Fatal(e)
	}
	router, runner := httptransport.Router(f.c, f.rt.Store, f.rt.Quota, auth, f.rt.Archive)
	f.jobs = runner
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Tests reach the server by its random 127.0.0.1 port, while a person opens the admin UI at
		// public_url. Without SSO the Host guard only admits public_url's host, so send that one.
		if u, e := url.Parse(f.c.PublicURL); e == nil && f.c.Auth.Mode == "disabled" {
			r.Host = u.Host
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(f.server.Close)
	if f.c.Auth.Mode == "oidc" {
		// Under SSO, unless a test says otherwise, a person with no role of their own may open the console
		// read-only, as every person could before roles decided it.
		if e = f.rt.Store.PutRole(ctx, store.Role{Name: "console-viewer", Console: store.ConsoleViewer, Policies: []string{}}); e != nil {
			t.Fatal(e)
		}
		if e = f.rt.Store.SetSetting(ctx, store.DefaultRoleKey, "console-viewer"); e != nil {
			t.Fatal(e)
		}
	}
	f.key, f.token, e = f.rt.Store.CreateKey(ctx, store.Key{Name: "test", Models: []string{"fast", "quality"}, RPM: 1000, Concurrency: 20})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) upstream(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	var in struct {
		Model     string `json:"model"`
		Stream    bool   `json:"stream"`
		MaxTokens int64  `json:"max_tokens"`
	}
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &in)
	f.maxTokens.Store(in.MaxTokens)
	f.lastBody.Store(string(b))
	if f.mode.Load().(string) == "overload" && r.URL.Path != "/v1/messages" {
		w.WriteHeader(503)
		return
	}
	if f.mode.Load().(string) == "retry" && f.calls.Load() == 1 {
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":"busy"}`))
		return
	}
	if f.mode.Load().(string) == "quiet" {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	if f.mode.Load().(string) == "block" {
		<-r.Context().Done()
		return
	}
	if r.URL.Path == "/v1/messages" {
		if r.Header.Get("x-api-key") != "anthropic-secret" {
			w.WriteHeader(401)
			return
		}
		if in.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_test\",\"usage\":{\"input_tokens\":8}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello Claude\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_test","content":[{"type":"text","text":"Hello Claude"}],"stop_reason":"end_turn","usage":{"input_tokens":8,"output_tokens":3}}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer upstream-secret" {
		w.WriteHeader(401)
		return
	}
	if in.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		if f.mode.Load().(string) == "burst" {
			_, _ = io.WriteString(w, burstStream)
			return
		}
		_, _ = io.WriteString(w, "data: {\"id\":\"chat_test\",\"model\":\"mock-openai\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello OpenAI\"}}]}\n\n")
		w.(http.Flusher).Flush()
		if f.mode.Load().(string) == "cancel" {
			<-r.Context().Done()
			return
		}
		if f.mode.Load().(string) == "incomplete" {
			return
		}
		_, _ = io.WriteString(w, "data: {\"id\":\"chat_test\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"id":"chat_test","object":"chat.completion","model":"mock-openai","choices":[{"index":0,"message":{"role":"assistant","content":"Hello OpenAI"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4}}`)
}
func (f *fixture) call(method, path, token, body string, admin bool) (int, []byte, http.Header) {
	f.t.Helper()
	req, e := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
	if e != nil {
		f.t.Fatal(e)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if admin {
		req.Header.Set("X-Gateway-Admin", "1")
	}
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		f.t.Fatal(e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		f.t.Fatal(e)
	}
	if method == "PUT" && path == "/admin/api/policies" && resp.StatusCode == 200 && !f.explicitRoles {
		f.grantPolicyToItsGroup(body)
	}
	return resp.StatusCode, b, resp.Header
}

// grantPolicyToItsGroup gives the group named like a new policy a role with that policy, the reader tool set
// and read-only console access, which is what naming a policy after a group used to give by itself. Policies for
// service clients are left.
func (f *fixture) grantPolicyToItsGroup(body string) {
	f.t.Helper()
	var p struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(body), &p) != nil || p.Name == "" || strings.HasPrefix(p.Name, "client:") {
		return
	}
	ctx := context.Background()
	if e := f.rt.Store.PutRole(ctx, store.Role{Name: p.Name, ToolSet: "reader", Policies: []string{p.Name}, Console: store.ConsoleViewer}); e != nil {
		f.t.Fatal(e)
	}
	if e := f.rt.Store.SetBindings(ctx, "group", p.Name, []string{p.Name}, ""); e != nil {
		f.t.Fatal(e)
	}
}
func chat(model string, stream bool) string {
	return fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"private prompt"}],"stream":%t,"max_tokens":100,"stream_options":{"include_usage":true}}`, model, stream)
}
func (f *fixture) waitRequest(id, state string) store.Request {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, e := f.rt.Store.Request(context.Background(), id)
		if e == nil && r.State == state && r.FinishedAt != nil {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	r, e := f.rt.Store.Request(context.Background(), id)
	f.t.Fatalf("request did not reach %s: %+v %v", state, r, e)
	return r
}
func TestInferenceCaptureArchiveAndOptionalAuth(t *testing.T) {
	f := newFixture(t, nil)
	for _, model := range []string{"fast", "quality"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", model, stream), func(t *testing.T) {
				status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat(model, stream), false)
				if status != 200 || !bytes.Contains(b, []byte("Hello")) {
					t.Fatalf("%d %s", status, b)
				}
				if stream && !bytes.Contains(b, []byte("[DONE]")) {
					t.Fatal(string(b))
				}
				rid := h.Get("X-Request-ID")
				record := f.waitRequest(rid, "completed")
				if record.UsageStatus != "reported" || record.Cost == 0 {
					t.Fatalf("missing usage %+v", record)
				}
				var payload []byte
				if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT payload FROM capture_events WHERE request_id=$1 ORDER BY id LIMIT 1`, rid).Scan(&payload); e != nil {
					t.Fatal(e)
				}
				if bytes.Contains(payload, []byte("private prompt")) {
					t.Fatal("plaintext stored")
				}
				status, b, _ = f.call("GET", "/admin/api/requests/"+rid+"/payload", "", "", false)
				if status != 200 || !bytes.Contains(b, []byte("private prompt")) || !bytes.Contains(b, []byte("upstream_request")) {
					t.Fatalf("%d %s", status, b)
				}
				worker := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
				if e := worker.Tick(context.Background()); e != nil {
					t.Fatal(e)
				}
				record, e := f.rt.Store.Request(context.Background(), rid)
				if e != nil || record.ArchiveKey == nil {
					t.Fatal("not archived", e)
				}
				status, b, _ = f.call("GET", "/admin/api/requests/"+rid+"/payload", "", "", false)
				if status != 200 || !bytes.Contains(b, []byte("private prompt")) {
					t.Fatalf("archive read %d %s", status, b)
				}
			})
		}
	}
	status, b, _ := f.call("GET", "/admin/api/me", "", "", false)
	if status != 200 || !bytes.Contains(b, []byte(`"id":"anonymous"`)) {
		t.Fatalf("%d %s", status, b)
	}
}
func TestAuthorizationLimitsAndCaptureFailures(t *testing.T) {
	f := newFixture(t, nil)
	status, _, _ := f.call("POST", "/v1/chat/completions", "wrong", chat("fast", false), false)
	if status != 401 {
		t.Fatal(status)
	}
	status, _, _ = f.call("POST", "/admin/api/keys", "", `{}`, false)
	if status != 403 {
		t.Fatal("CSRF bypass", status)
	}
	req, _ := http.NewRequest("POST", f.server.URL+"/admin/api/keys", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.test")
	req.Header.Set("X-Gateway-Admin", "1")
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatal("cross-origin bypass")
	}
	status, _, _ = f.call("POST", "/v1/chat/completions", f.token, chat("unknown", false), false)
	if status != 403 {
		t.Fatal(status)
	}
	status, _, _ = f.call("POST", "/v1/chat/completions", f.token, `{"model":"fast","messages":[{"role":"user","content":"hi"}],"unknown":1}`, false)
	if status != 400 {
		t.Fatal(status)
	}
	status, _, _ = f.call("POST", "/v1/chat/completions", f.token, strings.Repeat("x", int(f.c.MaxRequestBytes)+1), false)
	if status != 413 {
		t.Fatal(status)
	}
	_, e = f.rt.Store.DB.Exec(context.Background(), `UPDATE api_keys SET rpm=1 WHERE id=$1`, f.key.ID)
	if e != nil {
		t.Fatal(e)
	}
	status, _, _ = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 {
		t.Fatal(status)
	}
	status, _, _ = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 429 {
		t.Fatal(status)
	}
	if e = f.rt.Store.Revoke(context.Background(), f.key.ID); e != nil {
		t.Fatal(e)
	}
	status, _, _ = f.call("GET", "/v1/models", f.token, "", false)
	if status != 401 {
		t.Fatal("revoked key allowed")
	}
	// Redis failure is closed, rather than bypassing quotas.
	k, tok, e := f.rt.Store.CreateKey(context.Background(), store.Key{Name: "redis", Models: []string{"fast"}, RPM: 60, Concurrency: 1})
	_ = k
	if e != nil {
		t.Fatal(e)
	}
	f.redis.Close()
	status, _, _ = f.call("POST", "/v1/chat/completions", tok, chat("fast", false), false)
	if status != 503 {
		t.Fatal("Redis fail-open", status)
	}
}
func TestAtomicBudgetAndSettlement(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	_, e := f.rt.Store.DB.Exec(ctx, `UPDATE api_keys SET monthly_budget_microusd=10000 WHERE id=$1`, f.key.ID)
	if e != nil {
		t.Fatal(e)
	}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := store.ID()
			if e := f.rt.Store.Start(ctx, store.Request{ID: id, KeyID: &f.key.ID}, []byte(`{}`), 30); e != nil {
				t.Error(e)
				return
			}
			if e := f.rt.Store.Reserve(ctx, id, f.key.ID, 6000); e == nil {
				admitted.Add(1)
			} else if e != store.ErrBudget {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if admitted.Load() != 1 {
		t.Fatal("budget race", admitted.Load())
	}
}
func TestCrossProviderFallback(t *testing.T) {
	for _, stream := range []bool{false, true} {
		f := newFixture(t, func(c *config.Config) {
			m := c.Models["fast"]
			m.Fallbacks = []config.Fallback{{Alias: "quality", Provider: "anthropic"}}
			c.Models["fast"] = m
			q := c.Models["quality"]
			q.InputUSDPerMillion = 4
			c.Models["quality"] = q
		})
		f.mode.Store("retry")
		status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", stream), false)
		if status != 200 || !strings.Contains(string(b), "Hello Claude") || !strings.Contains(string(b), `"model":"fast"`) {
			t.Fatalf("%d %s", status, b)
		}
		r := f.waitRequest(h.Get("X-Request-ID"), "completed")
		// Primary 503 reserves 10000 + 100*2, then Claude reports 8*4 + 3*2.
		if r.Cost != 10238 {
			t.Fatalf("unexpected fallback cost %d", r.Cost)
		}
		if err := f.rt.Store.DeleteModel(t.Context(), "quality"); err != store.ErrInUse {
			t.Fatalf("expected fallback deletion to be blocked, got %v", err)
		}
		if f.calls.Load() != 2 || r.Provider != "anthropic" || r.UsageStatus != "partially_estimated" {
			t.Fatalf("fallback not recorded %+v", r)
		}
	}
}

func TestRetryIncompleteAndCancellation(t *testing.T) {
	t.Run("retry", func(t *testing.T) {
		f := newFixture(t, func(c *config.Config) { c.MaxRetries = 1 })
		f.mode.Store("retry")
		status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
		if status != 200 {
			t.Fatalf("%d %s", status, b)
		}
		r := f.waitRequest(h.Get("X-Request-ID"), "completed")
		if f.calls.Load() != 2 || r.UsageStatus != "partially_estimated" {
			t.Fatalf("retry not recorded %+v", r)
		}
		var n int
		if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT count(*) FROM request_attempts WHERE request_id=$1`, r.ID).Scan(&n); e != nil || n != 2 {
			t.Fatal(n, e)
		}
	})
	t.Run("incomplete", func(t *testing.T) {
		f := newFixture(t, nil)
		f.mode.Store("incomplete")
		_, _, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
		r := f.waitRequest(h.Get("X-Request-ID"), "incomplete")
		if r.UsageStatus != "estimated_unknown" || r.Cost <= 0 {
			t.Fatal(r)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		f := newFixture(t, nil)
		f.mode.Store("cancel")
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "POST", f.server.URL+"/v1/chat/completions", strings.NewReader(chat("fast", true)))
		req.Header.Set("Authorization", "Bearer "+f.token)
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		rid := resp.Header.Get("X-Request-ID")
		buf := make([]byte, 1)
		_, _ = resp.Body.Read(buf)
		cancel()
		resp.Body.Close()
		r := f.waitRequest(rid, "incomplete")
		if r.Error != "response_interrupted" {
			t.Fatal(r)
		}
	})
}
func TestRotationCatalogAndRetention(t *testing.T) {
	f := newFixture(t, nil)
	status, b, _ := f.call("POST", "/admin/api/keys/"+f.key.ID+"/rotate", "", "", true)
	if status != 200 {
		t.Fatalf("%d %s", status, b)
	}
	var result struct {
		Token string `json:"token"`
	}
	if e := json.Unmarshal(b, &result); e != nil {
		t.Fatal(e)
	}
	status, _, _ = f.call("GET", "/v1/models", f.token, "", false)
	if status != 401 {
		t.Fatal("old credential accepted")
	}
	f.token = result.Token
	status, b, _ = f.call("PUT", "/admin/api/models/fast", "", `{"provider":"openai","model":"updated","max_input_tokens":10000,"max_output_tokens":1000,"input_usd_per_million":1,"output_usd_per_million":2}`, true)
	if status != 200 {
		t.Fatalf("%d %s", status, b)
	}
	_, _, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	id := h.Get("X-Request-ID")
	f.waitRequest(id, "completed")
	worker := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
	if e := worker.Tick(context.Background()); e != nil {
		t.Fatal(e)
	}
	r, e := f.rt.Store.Request(context.Background(), id)
	if e != nil || r.ArchiveKey == nil {
		t.Fatal(e)
	}
	if _, e = f.rt.Store.DB.Exec(context.Background(), `UPDATE requests SET expires_at=now()-interval '1 second' WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	if e = worker.Tick(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = f.rt.Archive.Get(context.Background(), *r.ArchiveKey); e == nil {
		t.Fatal("expired archive exists")
	}
	status, _, _ = f.call("GET", "/admin/api/requests/"+id, "", "", false)
	if status != 404 {
		t.Fatal("expired metadata exists", status)
	}
}
func TestCaptureUnavailableBlocksUpstream(t *testing.T) {
	f := newFixture(t, nil)
	if _, e := f.rt.Store.DB.Exec(context.Background(), `ALTER TABLE capture_events RENAME TO capture_events_unavailable`); e != nil {
		t.Fatal(e)
	}
	status, _, _ := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 503 || f.calls.Load() != 0 {
		t.Fatalf("unlogged request forwarded: %d / %d", status, f.calls.Load())
	}
}
func TestArchiveFailureKeepsJournal(t *testing.T) {
	f := newFixture(t, nil)
	_, _, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	id := h.Get("X-Request-ID")
	f.waitRequest(id, "completed")
	w := app.Worker{Store: f.rt.Store, Config: f.c, Archive: brokenArchive{}}
	if e := w.Tick(context.Background()); e == nil {
		t.Fatal("expected archive error")
	}
	events, e := store.Events(context.Background(), f.rt.Store.DB, id)
	if e != nil || len(events) == 0 {
		t.Fatal("journal lost", e)
	}
}

type brokenArchive struct{}

func (brokenArchive) Put(context.Context, string, []byte) error {
	return fmt.Errorf("storage unavailable")
}
func (brokenArchive) Get(context.Context, string) ([]byte, error) {
	return nil, fmt.Errorf("unavailable")
}
func (brokenArchive) Delete(context.Context, string) error { return fmt.Errorf("unavailable") }
func (brokenArchive) Ready(context.Context) error          { return fmt.Errorf("unavailable") }

var _ capture.Archive = brokenArchive{}

func TestSettlementIsIdempotentAndRecoveryChargesUnknown(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	status, _, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 {
		t.Fatal(status)
	}
	r := f.waitRequest(h.Get("X-Request-ID"), "completed")
	if e := f.rt.Store.Finish(ctx, r); e != nil {
		t.Fatal(e)
	}
	var spent, reserved int64
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT spent_microusd,reserved_microusd FROM budget_periods WHERE key_id=$1`, f.key.ID).Scan(&spent, &reserved); e != nil {
		t.Fatal(e)
	}
	if spent != r.Cost || reserved != 0 {
		t.Fatalf("duplicate settlement spent=%d reserved=%d cost=%d", spent, reserved, r.Cost)
	}
	id := store.ID()
	if e := f.rt.Store.Start(ctx, store.Request{ID: id, KeyID: &f.key.ID}, []byte(`{}`), 30); e != nil {
		t.Fatal(e)
	}
	if e := f.rt.Store.Reserve(ctx, id, f.key.ID, 1000); e != nil {
		t.Fatal(e)
	}
	if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE requests SET last_activity_at=now()-interval '1 hour' WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	w := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
	if e := w.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	recovered := f.waitRequest(id, "interrupted")
	if recovered.Cost != 1000 || recovered.UsageStatus != "estimated_unknown" {
		t.Fatal(recovered)
	}
}

// A caller without a valid key is refused on the record, but what it sent is not kept: no quota applies
// before the key is known, so keeping it would let anyone fill the capture store.
func TestRejectedCallerBodyIsNotCaptured(t *testing.T) {
	f := newFixture(t, nil)
	body := chat("fast", false)
	_, _, h := f.call("POST", "/v1/chat/completions", "bad-key", body, false)
	if sent := f.clientRequest(f.waitRequest(h.Get("X-Request-ID"), "rejected")); len(sent) != 0 {
		t.Fatalf("a rejected caller's body was kept: %q", sent)
	}
	_, _, h = f.call("POST", "/v1/chat/completions", f.token, body, false)
	if sent := f.clientRequest(f.waitRequest(h.Get("X-Request-ID"), "completed")); string(sent) != body {
		t.Fatalf("an authenticated request's body must be kept: %q", sent)
	}
}

// clientRequest is the request body captured for r, opened.
func (f *fixture) clientRequest(r store.Request) []byte {
	f.t.Helper()
	events, e := store.Events(context.Background(), f.rt.Store.DB, r.ID)
	if e != nil {
		f.t.Fatal(e)
	}
	for _, v := range events {
		if v.Stage != "client_request" {
			continue
		}
		b, e := f.rt.Store.OpenCapture(v.Payload, r.ID, r.Encrypted)
		if e != nil {
			f.t.Fatal(e)
		}
		return b
	}
	f.t.Fatal("no client_request captured")
	return nil
}

// One tick archives and then expires a backlog larger than any fixed batch, so retention holds under load.
func TestWorkerTickClearsTheWholeBacklog(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	const backlog = 120
	for i := 0; i < backlog; i++ {
		id := store.ID()
		if e := f.rt.Store.Start(ctx, store.Request{ID: id, KeyID: &f.key.ID}, []byte(`{}`), 30); e != nil {
			t.Fatal(e)
		}
		if e := f.rt.Store.Finish(ctx, store.Request{ID: id, State: "completed", Status: 200, UsageStatus: "reported"}); e != nil {
			t.Fatal(e)
		}
	}
	w := app.Worker{Store: f.rt.Store, Archive: f.rt.Archive, Config: f.c}
	if e := w.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	var waiting int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM requests WHERE finished_at IS NOT NULL AND archive_key IS NULL`).Scan(&waiting); e != nil || waiting != 0 {
		t.Fatalf("%d requests still to archive after one tick (%v)", waiting, e)
	}
	if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE requests SET expires_at=now()-interval '1 second'`); e != nil {
		t.Fatal(e)
	}
	if e := w.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	var kept int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM requests WHERE finished_at IS NOT NULL`).Scan(&kept); e != nil || kept != 0 {
		t.Fatalf("%d requests kept past retention after one tick (%v)", kept, e)
	}
}

// Readiness covers the capture archive too: without it no request can be finished properly.
func TestReadinessNeedsTheArchive(t *testing.T) {
	f := newFixture(t, nil)
	if status, b, _ := f.call("GET", "/readyz", "", "", false); status != 200 {
		t.Fatalf("ready: %d %s", status, b)
	}
	if e := os.RemoveAll(f.c.Capture.Directory); e != nil {
		t.Fatal(e)
	}
	if status, _, _ := f.call("GET", "/readyz", "", "", false); status != 503 {
		t.Fatalf("without the archive directory: %d", status)
	}
}

// A stream keeps each frame and what the client was sent in one round trip: in order, sealed like the rest of
// the request, and refused once the request has finished.
func TestCaptureEventsKeepsOrderAndStopsAtFinish(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	id := store.ID()
	if e := f.rt.Store.Start(ctx, store.Request{ID: id, KeyID: &f.key.ID}, []byte(`{}`), 30); e != nil {
		t.Fatal(e)
	}
	encrypted, e := f.rt.Store.CaptureMode(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	sent := []store.CaptureEvent{{Stage: "upstream_response_event", Payload: []byte("one")}, {Stage: "client_response_event", Payload: []byte("two")}, {Stage: "upstream_response_event", Payload: []byte("three")}}
	if e = f.rt.Store.CaptureEvents(ctx, id, "", encrypted, sent...); e != nil {
		t.Fatal(e)
	}
	events, e := store.Events(ctx, f.rt.Store.DB, id)
	if e != nil || len(events) != 4 {
		t.Fatalf("events: %d, %v", len(events), e)
	}
	for i, want := range sent {
		got := events[i+1]
		opened, e := f.rt.Store.OpenCapture(got.Payload, id, encrypted)
		if e != nil || got.Stage != want.Stage || string(opened) != string(want.Payload) {
			t.Fatalf("event %d: %s %q (%v), want %s %q", i, got.Stage, opened, e, want.Stage, want.Payload)
		}
		if encrypted && string(got.Payload) == string(want.Payload) {
			t.Fatalf("event %d is stored in the clear although capture is encrypted", i)
		}
	}
	if e = f.rt.Store.Finish(ctx, store.Request{ID: id, State: "completed", UsageStatus: "reported"}); e != nil {
		t.Fatal(e)
	}
	if f.rt.Store.CaptureEvents(ctx, id, "", encrypted, sent[0]) == nil {
		t.Fatal("a finished request must not take more events")
	}
}

func TestPausedRoute(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		m := c.Models["fast"]
		m.Fallbacks = []config.Fallback{{Alias: "quality", Provider: "anthropic"}}
		c.Models["fast"] = m
	})
	f.mode.Store("overload")
	for i := 0; i < 4; i++ {
		status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
		if status != 200 || !strings.Contains(string(b), "Hello Claude") {
			t.Fatalf("%d %s", status, b)
		}
		r := f.waitRequest(h.Get("X-Request-ID"), "completed")
		if i == 3 && (r.Provider != "anthropic" || r.Cost != 14) {
			t.Fatalf("skipped route billed %+v", r)
		}
	}
	status, b, _ := f.call("GET", "/admin/api/models", "", "", true)
	if status != 200 || !strings.Contains(string(b), `"state":"paused"`) {
		t.Fatalf("health missing %d %s", status, b)
	}
	_, key, err := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "limited", Models: []string{"fast"}, RPM: 60, Concurrency: 2, Budget: 1})
	if err != nil {
		t.Fatal(err)
	}
	status, b, h := f.call("POST", "/v1/chat/completions", key, chat("fast", false), false)
	if status != 503 || h.Get("Retry-After") == "" || !strings.Contains(string(b), "routes_paused") || f.calls.Load() != 7 {
		t.Fatalf("%d %s calls=%d", status, b, f.calls.Load())
	}
}

func TestIncompleteStreamPausesFutureRequests(t *testing.T) {
	f := newFixture(t, nil)
	f.mode.Store("incomplete")
	for i := 0; i < 3; i++ {
		status, body, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
		if status != 200 || len(body) == 0 || strings.Contains(string(body), "[DONE]") {
			t.Fatalf("expected partial stream, got %d %s", status, body)
		}
		f.waitRequest(h.Get("X-Request-ID"), "incomplete")
	}
	status, body, _ := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
	if status != 503 || f.calls.Load() != 3 || !strings.Contains(string(body), "routes_paused") {
		t.Fatalf("unexpected replay or missing pause, got %d %s calls=%d", status, body, f.calls.Load())
	}
}

func TestAdaptivePool(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		m := c.Models["fast"]
		m.Adaptive = true
		m.Fallbacks = []config.Fallback{{Alias: "quality", Provider: "anthropic"}}
		c.Models["fast"] = m
		q := c.Models["quality"]
		q.InputUSDPerMillion = 4
		c.Models["quality"] = q
	})
	_, limited, err := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "restricted", Models: []string{"fast"}, RPM: 60, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{f.token, limited, f.token} {
		status, body, h := f.call("POST", "/v1/chat/completions", key, chat("fast", true), false)
		if status != 200 || !strings.Contains(string(body), `"model":"fast"`) {
			t.Fatalf("%d %s", status, body)
		}
		r := f.waitRequest(h.Get("X-Request-ID"), "completed")
		if i < 2 && r.Provider != "openai" || i == 2 && (r.Provider != "anthropic" || r.Cost != 38) || f.calls.Load() != int32(i+1) {
			t.Fatalf("unexpected routing %d %+v", i, r)
		}
	}
}

func TestInferenceCapacity(t *testing.T) {
	for _, scope := range []string{"global", "provider"} {
		t.Run(scope, func(t *testing.T) {
			f := newFixture(t, func(c *config.Config) {
				c.MaxInflight = 1
				if scope == "provider" {
					c.MaxInflight = 2
					c.ProviderInflight = map[string]int{"openai": 1}
					m := c.Models["fast"]
					m.Fallbacks = []config.Fallback{{Alias: "quality", Provider: "anthropic"}}
					c.Models["fast"] = m
				}
			})
			_, key, err := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "other", Models: []string{"fast"}, RPM: 60, Concurrency: 2})
			if err != nil {
				t.Fatal(err)
			}
			f.mode.Store("cancel")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "POST", f.server.URL+"/v1/chat/completions", strings.NewReader(chat("fast", true)))
			req.Header.Set("Authorization", "Bearer "+f.token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatal(resp.StatusCode)
			}
			code := "gateway_busy"
			if scope == "provider" {
				code = "providers_busy"
			}
			status, b, h := f.call("POST", "/v1/responses", key, `{"model":"fast","input":"hi"}`, false)
			if status != 503 || h.Get("Retry-After") != "1" || !strings.Contains(string(b), code) || f.calls.Load() != 1 {
				t.Fatalf("expected %s, got %d %s calls=%d", code, status, b, f.calls.Load())
			}
			if scope == "provider" {
				status, b, h = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
				if status != 200 || !strings.Contains(string(b), "Hello Claude") {
					t.Fatalf("fallback %d %s", status, b)
				}
				if r := f.waitRequest(h.Get("X-Request-ID"), "completed"); r.Cost != 14 {
					t.Fatalf("unexpected charge %d", r.Cost)
				}
			}
			cancel()
			resp.Body.Close()
			f.waitRequest(resp.Header.Get("X-Request-ID"), "incomplete")
			f.mode.Store("normal")
			for deadline := time.Now().Add(time.Second); ; {
				status, b, _ = f.call("POST", "/v1/responses", key, `{"model":"fast","input":"hi"}`, false)
				if status == 200 {
					break
				}
				if status != 503 || !strings.Contains(string(b), code) || time.Now().After(deadline) {
					t.Fatalf("slot not released %d %s", status, b)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestUpstreamTimeout(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.HeaderTimeout = 500 * time.Millisecond
		c.ProviderIdleTimeout = map[string]time.Duration{"openai": 150 * time.Millisecond}
		c.MaxInflight = 1
	})
	for _, mode := range []string{"block", "quiet", "cancel"} {
		f.mode.Store(mode)
		status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
		if mode == "cancel" {
			if status != 200 || !strings.Contains(string(b), "Hello OpenAI") || strings.Contains(string(b), "[DONE]") {
				t.Fatalf("unexpected partial stream %d %s", status, b)
			}
			r := f.waitRequest(h.Get("X-Request-ID"), "incomplete")
			if r.Error != "upstream_timeout" {
				t.Fatalf("unexpected error %s", r.Error)
			}
		} else if status != 504 || !strings.Contains(string(b), "upstream_timeout") {
			t.Fatalf("%s: %d %s", mode, status, b)
		}
	}
	if f.calls.Load() != 3 {
		t.Fatal("unexpected replay", f.calls.Load())
	}
}

func TestDeadlineBeforeProviderHeaders(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.RequestTimeout = time.Second
		c.HeaderTimeout = 2 * time.Second
	})
	f.mode.Store("block")
	status, b, _ := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 504 || !strings.Contains(string(b), "request_timeout") {
		t.Fatalf("deadline masked: %d %s", status, b)
	}
}

func TestRetryBudget(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.RetryBudgetPerMinute = 1
		m := c.Models["fast"]
		m.Fallbacks = []config.Fallback{{Alias: "quality", Provider: "anthropic"}}
		c.Models["fast"] = m
	})
	f.mode.Store("overload")
	status, b, _ := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 || f.calls.Load() != 2 {
		t.Fatalf("first fallback %d %s", status, b)
	}
	status, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 502 || !strings.Contains(string(b), "retry_budget_exhausted") || f.calls.Load() != 3 {
		t.Fatalf("unexpected retry %d %s", status, b)
	}
	r := f.waitRequest(h.Get("X-Request-ID"), "failed")
	if r.Cost != 10200 || r.UsageStatus != "estimated_unknown" {
		t.Fatalf("wrong settlement %+v", r)
	}
	f.mode.Store("normal")
	status, b, _ = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 || f.calls.Load() != 4 {
		t.Fatalf("first attempt blocked %d %s", status, b)
	}
}

func TestSharedGatewayRouting(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.RoutingGroup = "test"
		c.RetryBudgetPerMinute = 1
		m := c.Models["fast"]
		m.Fallbacks = []config.Fallback{{Alias: "quality", Provider: "anthropic"}}
		c.Models["fast"] = m
	})
	auth, err := identity.New(t.Context(), f.c, f.rt.Store)
	if err != nil {
		t.Fatal(err)
	}
	router, _ := httptransport.Router(f.c, f.rt.Store, f.rt.Quota, auth, f.rt.Archive)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "gateway.test"
		router.ServeHTTP(w, r)
	}))
	defer server.Close()
	other := &fixture{t: t, server: server}
	f.mode.Store("overload")
	for i, node := range []*fixture{f, other, f, other} {
		status, body, _ := node.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
		if i == 0 || i == 3 {
			if status != 200 || !strings.Contains(string(body), "Hello Claude") {
				t.Fatalf("step %d: %d %s", i, status, body)
			}
		} else if status != 502 || !strings.Contains(string(body), "retry_budget_exhausted") {
			t.Fatalf("step %d: %d %s", i, status, body)
		}
	}
	if f.calls.Load() != 5 {
		t.Fatal(f.calls.Load())
	}
	status, body, _ := other.call("GET", "/admin/api/models", "", "", true)
	if status != 200 || !strings.Contains(string(body), `"state":"paused"`) {
		t.Fatalf("%d %s", status, body)
	}
}
