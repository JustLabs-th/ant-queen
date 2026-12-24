package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"ant-queen/internal/responses"
	"ant-queen/internal/store"
)

// Responses serves POST /v1/responses for clients that speak OpenAI's Responses API (Codex). The request is
// translated to chat completions and handed to Chat, so the key, the person's policy, rate limits, budget and
// capture apply exactly as they do to /v1/chat/completions; the answer is translated back on the way out
// (docs/responses-api.md).
func (g *Gateway) Responses(w http.ResponseWriter, r *http.Request) {
	if !g.admit(w) {
		return
	}
	defer func() { <-g.inflight }()
	raw, e := io.ReadAll(io.LimitReader(r.Body, g.Config.MaxRequestBytes+1))
	if e != nil || int64(len(raw)) > g.Config.MaxRequestBytes {
		writeError(w, 413, "request_too_large", "The request body is too large")
		return
	}
	t, e := responses.ToChat(raw)
	if e != nil {
		writeError(w, 400, "invalid_request", e.Error())
		return
	}
	chat, e := json.Marshal(t.Chat)
	if e != nil {
		writeError(w, 400, "invalid_request", "The request could not be translated")
		return
	}
	inner := r.Clone(r.Context())
	inner.Body = io.NopCloser(bytes.NewReader(chat))
	inner.ContentLength = int64(len(chat))
	inner.Header.Set("Content-Length", strconv.Itoa(len(chat)))
	id := "resp_" + store.ID()
	if t.Stream {
		out := &streamWriter{w: w, s: responses.NewStream(t, id)}
		g.chat(out, inner)
		out.end()
		return
	}
	out := &bufferWriter{header: http.Header{}}
	g.chat(out, inner)
	for k, v := range out.header {
		w.Header()[k] = v
	}
	if out.status != 0 && out.status != 200 {
		w.WriteHeader(out.status)
		_, _ = w.Write(out.body.Bytes())
		return
	}
	b, e := responses.FromCompletion(out.body.Bytes(), t, id)
	if e != nil {
		writeError(w, 502, "bad_upstream", "The provider's answer could not be translated")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Del("Content-Length")
	_, _ = w.Write(b)
}

// bufferWriter keeps a whole answer from Chat to translate it afterwards.
type bufferWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferWriter) Header() http.Header         { return b.header }
func (b *bufferWriter) WriteHeader(status int)      { b.status = status }
func (b *bufferWriter) Write(p []byte) (int, error) { return b.body.Write(p) }

// streamWriter sits between Chat and the client: it reads the chat stream's `data:` lines as Chat writes them and
// writes the Responses API events in their place. An answer that is not a 200 stream (an error) passes through.
type streamWriter struct {
	w       http.ResponseWriter
	s       *responses.Stream
	pending []byte
	status  int
	through bool
}

func (s *streamWriter) Header() http.Header { return s.w.Header() }

func (s *streamWriter) WriteHeader(status int) {
	s.status = status
	s.through = status != http.StatusOK || s.w.Header().Get("Content-Type") == "application/json"
	if !s.through {
		s.w.Header().Del("Content-Length")
		s.w.Header().Set("Content-Type", "text/event-stream")
	}
	s.w.WriteHeader(status)
}

// Unwrap lets Chat set deadlines on the real connection.
func (s *streamWriter) Unwrap() http.ResponseWriter { return s.w }

func (s *streamWriter) Flush() {
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *streamWriter) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.WriteHeader(http.StatusOK)
	}
	if s.through {
		return s.w.Write(p)
	}
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			break
		}
		line := bytes.TrimRight(s.pending[:i], "\r")
		s.pending = s.pending[i+1:]
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if e := s.emit(s.s.Chunk(bytes.TrimSpace(data))); e != nil {
				return 0, e
			}
		}
	}
	return len(p), nil
}

func (s *streamWriter) emit(events []responses.Event) error {
	for _, ev := range events {
		if _, e := s.w.Write([]byte("event: " + ev.Type + "\ndata: " + string(ev.Data) + "\n\n")); e != nil {
			return e
		}
	}
	s.Flush()
	return nil
}

// end reports a missing terminal marker without promoting partial output to success.
func (s *streamWriter) end() {
	if s.through || s.status == 0 {
		return
	}
	_ = s.emit(s.s.Interrupt())
}
