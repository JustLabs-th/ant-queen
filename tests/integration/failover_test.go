package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

// standInEngine answers like an engine with one model. It proves how Queen moves requests, not that a real engine
// behaves this way.
type standInEngine struct {
	server *httptest.Server
	broken atomic.Bool
	// hold keeps the next streamed answer open until it is closed.
	hold atomic.Pointer[chan struct{}]
}

func newStandInEngine(t *testing.T) *standInEngine {
	t.Helper()
	e := &standInEngine{}
	e.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e.broken.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/health":
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"mock-openai"}]}`)
		case "/metrics":
			_, _ = io.WriteString(w, "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n")
		case "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"stream":true`) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
			w.(http.Flusher).Flush()
			if hold := e.hold.Swap(nil); hold != nil {
				<-*hold
			}
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"last\"}}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.server.Close)
	return e
}

// The gateway, a real controller and two engines: requests move to the other replica when one is drained or fails,
// and a provider that skips the pool blocks every command.
func TestRequestsMoveToTheOtherReplica(t *testing.T) {
	management, routing := strings.Repeat("m", 32), strings.Repeat("r", 32)
	first, second := newStandInEngine(t), newStandInEngine(t)
	settings := infrastructure.Config{
		Nodes: []infrastructure.Node{{ID: "one", Kind: "nvidia"}, {ID: "two", Kind: "nvidia"}},
		Replicas: []infrastructure.ReplicaConfig{
			{ID: "first", Node: "one", Pool: "coding", EngineURL: first.server.URL, Start: "/opt/start", Stop: "/opt/stop", MaxInFlight: 4},
			{ID: "second", Node: "two", Pool: "coding", EngineURL: second.server.URL, Start: "/opt/start", Stop: "/opt/stop", MaxInFlight: 4},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fleet, err := infrastructure.NewFleet(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	collector := infrastructure.New(settings)
	if collector.Registry, err = infrastructure.NewNodeRegistry(settings); err != nil {
		t.Fatal(err)
	}
	go fleet.Run(ctx)
	controller := httptest.NewServer(infrastructure.Handler(collector, fleet, management, routing))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", management)
	t.Setenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN", routing)
	f := newFixture(t, func(c *config.Config) {
		c.RequestTimeout = 20 * time.Second
		c.Providers["pool"] = config.Provider{Type: "openai", BaseURL: controller.URL + "/pools/coding/v1", APIKey: routing}
		m := c.Models["fast"]
		m.Provider = "pool"
		c.Models["coder"] = m
	})
	_, key, err := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "lab", Models: []string{"coder"}, RPM: 1000, Concurrency: 5})
	if err != nil {
		t.Fatal(err)
	}

	waitReady := func(id string, want bool) {
		t.Helper()
		for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			for _, v := range fleet.Views() {
				if v.ID == id && v.Ready == want {
					return
				}
			}
		}
		t.Fatalf("%s did not become ready=%v", id, want)
	}
	command := func(id, action, body string, want int) string {
		t.Helper()
		status, b, _ := f.call("POST", "/admin/api/infrastructure/replicas/"+id+"/"+action, "", body, true)
		if status != want {
			t.Fatalf("%s %s: %d %s", action, id, status, b)
		}
		return string(b)
	}
	servedBy := func(requestID string) string {
		t.Helper()
		var raw []byte
		if err := f.rt.Store.DB.QueryRow(t.Context(), `SELECT coalesce(served_by,'{}') FROM request_attempts WHERE request_id=$1`, requestID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var served infrastructure.ServedBy
		if err := json.Unmarshal(raw, &served); err != nil {
			t.Fatal(err)
		}
		return served.Replica
	}
	ask := func() (int, string) {
		t.Helper()
		status, _, h := f.call("POST", "/v1/chat/completions", key, chat("coder", false), false)
		return status, servedBy(h.Get("X-Request-ID"))
	}
	allFrom := func(replica string) {
		t.Helper()
		for range 4 {
			if status, by := ask(); status != 200 || by != replica {
				t.Fatalf("%d from %q, want %s", status, by, replica)
			}
		}
	}

	waitReady("first", true)
	waitReady("second", true)
	command("first", "resume", "", 200)
	allFrom("first")

	// A long answer runs on the first replica while its pool gets a second one and the first is drained.
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish() // a failure must not leave the engine waiting
	first.hold.Store(&release)
	type streamed struct {
		body, by string
	}
	done := make(chan streamed, 1)
	started := make(chan struct{})
	go func() {
		req, _ := http.NewRequest("POST", f.server.URL+"/v1/chat/completions", strings.NewReader(chat("coder", true)))
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			close(started)
			done <- streamed{body: err.Error()}
			return
		}
		defer resp.Body.Close()
		close(started)
		b, _ := io.ReadAll(resp.Body)
		done <- streamed{string(b), resp.Header.Get("X-Request-ID")}
	}()
	<-started
	if body := command("first", "drain", "", 409); !strings.Contains(body, "downtime") {
		t.Fatal("the last replica was not named as such: ", body)
	}
	command("second", "resume", "", 200)
	command("first", "drain", "", 200)
	allFrom("second")
	finish()
	long := <-done
	if !strings.Contains(long.body, "last") || !strings.Contains(long.body, "[DONE]") || servedBy(long.by) != "first" {
		t.Fatalf("the running answer was cut: %+v", long)
	}
	command("second", "drain", "", 409) // now this one is the last

	// Back to the first, then its engine fails: at most the request that meets the failure is lost.
	command("first", "resume", "", 200)
	command("second", "drain", "", 200)
	allFrom("first")
	command("second", "resume", "", 200)
	first.broken.Store(true)
	lost := 0
	for range 8 {
		if status, by := ask(); status != 200 {
			lost++
		} else if by != "second" {
			t.Fatal("a broken engine answered")
		}
	}
	if lost > 1 {
		t.Fatalf("%d requests met the same failure", lost)
	}
	if body := command("second", "drain", "", 409); !strings.Contains(body, "downtime") {
		t.Fatal(body)
	}
	first.broken.Store(false)
	waitReady("first", true)
	command("second", "drain", "", 200)
	allFrom("first")

	// A provider that calls the engine without the pool would not notice a drain.
	key2 := "direct-key"
	if err := f.rt.Store.PutUIProvider(t.Context(), "direct", "openai", second.server.URL+"/v1", &key2); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"start", "stop", "restart"} {
		if body := command("second", action, "", 409); !strings.Contains(body, "direct Queen provider") {
			t.Fatal(action, body)
		}
	}
	plan := `{"acknowledge":true,"plan":{"min_replicas":1,"max_replicas":2,"high_percent":80,"low_percent":30,"cooldown_seconds":30,"window_minutes":5}}`
	if status, b, _ := f.call("POST", "/admin/api/infrastructure/autoscaling/coding/start", "", plan, true); status != 409 || !strings.Contains(string(b), "direct Queen provider") {
		t.Fatalf("%d %s", status, b)
	}
	if sent := fleet.Operations(); len(sent) != 0 {
		t.Fatalf("a refused command was recorded as sent: %+v", sent)
	}
}
