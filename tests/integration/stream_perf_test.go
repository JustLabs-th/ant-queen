package integration

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/store"
)

const burstFrames = 128

var burstStream = strings.Repeat("data: "+`{"id":"chat_test","model":"mock-openai","choices":[{"index":0,"delta":{"content":"word"}}]}`+"\n\n", burstFrames) +
	"data: " + `{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":128}}` + "\n\ndata: [DONE]\n\n"

// End-to-end, including HTTP, real PostgreSQL capture and the first content frame.
// Use a disposable TEST_DATABASE_URL and a fixed iteration count (e.g. -benchtime=15x).
func BenchmarkStreamBurst(b *testing.B) {
	f := newFixture(b, nil)
	f.mode.Store("burst")
	var first time.Duration
	b.ReportAllocs()
	for b.Loop() {
		req, err := http.NewRequest("POST", f.server.URL+"/v1/chat/completions", strings.NewReader(chat("fast", true)))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.token)
		start := time.Now()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		scanner := bufio.NewScanner(res.Body)
		count := 0
		done := false
		for scanner.Scan() {
			line := scanner.Bytes()
			if bytes.Contains(line, []byte(`"content":"word"`)) {
				if count == 0 {
					first += time.Since(start)
				}
				count++
			}
			if bytes.Equal(line, []byte("data: [DONE]")) {
				done = true
			}
		}
		res.Body.Close()
		if res.StatusCode != 200 || scanner.Err() != nil || count != burstFrames || !done {
			b.Fatal(res.StatusCode, scanner.Err(), count, done)
		}
	}
	b.ReportMetric(float64(first.Microseconds())/float64(b.N), "us/first")
}

func TestBurstCaptureOrder(t *testing.T) {
	f := newFixture(t, nil)
	f.mode.Store("burst")
	code, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
	if code != 200 || bytes.Count(b, []byte(`"content":"word"`)) != burstFrames {
		t.Fatal(code, len(b))
	}
	r := f.waitRequest(h.Get("X-Request-ID"), "completed")
	if r.FirstOutputAt == nil || r.Output != 128 || r.Input != 10 {
		t.Fatal(r)
	}
	events, err := store.Events(t.Context(), f.rt.Store.DB, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var upstream, client bytes.Buffer
	n := 0
	for _, event := range events {
		if !strings.HasSuffix(event.Stage, "_response_event") {
			continue
		}
		data, err := f.rt.Store.OpenCapture(event.Payload, r.ID, r.Encrypted)
		if err != nil {
			t.Fatal(err)
		}
		if n%2 == 0 {
			if event.Stage != "upstream_response_event" {
				t.Fatal(n, event.Stage)
			}
			upstream.Write(data)
		} else {
			if event.Stage != "client_response_event" {
				t.Fatal(n, event.Stage)
			}
			client.Write(data)
		}
		n++
	}
	if n != 2*(burstFrames+2) || upstream.String() != burstStream || !bytes.Equal(b, client.Bytes()) {
		t.Fatal("capture order or content mismatch", n)
	}
}

func TestStreamCaptureFailureBeforeOutput(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.rt.Store.DB.Exec(t.Context(), `ALTER TABLE capture_events ADD CONSTRAINT fail_stream CHECK (stage <> 'client_response_event')`)
	if err != nil {
		t.Fatal(err)
	}
	code, b, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", true), false)
	if code != 503 || !bytes.Contains(b, []byte("capture_unavailable")) || bytes.Contains(b, []byte("Hello OpenAI")) {
		t.Fatal(code, string(b))
	}
	r := f.waitRequest(h.Get("X-Request-ID"), "incomplete")
	var done bool
	if err := f.rt.Store.DB.QueryRow(t.Context(), `SELECT finished_at IS NOT NULL FROM request_attempts WHERE request_id=$1`, r.ID).Scan(&done); err != nil || !done {
		t.Fatal(done, err)
	}
}

func TestResponsesInterruptedStream(t *testing.T) {
	f := newFixture(t, nil)
	f.mode.Store("incomplete")
	code, b, h := f.call("POST", "/v1/responses", f.token, `{"model":"fast","input":"hi","stream":true}`, false)
	if code != 200 || !bytes.Contains(b, []byte("Hello OpenAI")) || !bytes.Contains(b, []byte("response.failed")) || bytes.Contains(b, []byte("response.completed")) {
		t.Fatal(code, string(b))
	}
	f.waitRequest(h.Get("X-Request-ID"), "incomplete")
}

func TestParallelBurstIsolation(t *testing.T) {
	f := newFixture(t, nil)
	f.mode.Store("burst")
	const clients = 8
	type result struct {
		id  string
		err error
	}
	ready := make(chan struct{})
	results := make(chan result, clients)
	for range clients {
		go func() {
			<-ready
			req, err := http.NewRequestWithContext(t.Context(), "POST", f.server.URL+"/v1/chat/completions", strings.NewReader(chat("fast", true)))
			if err != nil {
				results <- result{err: err}
				return
			}
			req.Header.Set("Authorization", "Bearer "+f.token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				results <- result{err: err}
				return
			}
			b, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err == nil && (res.StatusCode != 200 || bytes.Count(b, []byte(`"content":"word"`)) != burstFrames || bytes.Count(b, []byte("[DONE]")) != 1) {
				err = fmt.Errorf("invalid burst: HTTP %d, %d bytes", res.StatusCode, len(b))
			}
			results <- result{res.Header.Get("X-Request-ID"), err}
		}()
	}
	close(ready)
	seen := map[string]bool{}
	for range clients {
		r := <-results
		if r.err != nil || r.id == "" || seen[r.id] {
			t.Errorf("request %q: %v", r.id, r.err)
			continue
		}
		seen[r.id] = true
	}
	for id := range seen {
		r := f.waitRequest(id, "completed")
		var count int
		if err := f.rt.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM capture_events WHERE request_id=$1 AND stage='client_response_event'`, id).Scan(&count); err != nil || count != burstFrames+2 || r.Cost != 266 {
			t.Fatal(id, count, r.Cost, err)
		}
	}
}
