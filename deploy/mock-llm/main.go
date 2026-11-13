// Command mock-llm is a tiny OpenAI-compatible upstream for local runs and tests of ant-queen.
// "weather" in the last user message triggers a tool call, a tool result is echoed back,
// and "think" adds reasoning_content deltas like llama.cpp reasoning models do.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
)

type msg struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func text(c any) string {
	if s, ok := c.(string); ok {
		return s
	}
	return ""
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]any{{"id": "mock-chat", "object": "model"}}})
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model         string           `json:"model"`
			Messages      []msg            `json:"messages"`
			Stream        bool             `json:"stream"`
			Tools         []map[string]any `json:"tools"`
			StreamOptions map[string]any   `json:"stream_options"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) == 0 {
			http.Error(w, `{"error":{"message":"bad request"}}`, 400)
			return
		}
		last := in.Messages[len(in.Messages)-1]
		user := strings.ToLower(text(last.Content))
		var content string
		var call map[string]any
		switch {
		case last.Role == "tool":
			content = "Tool said: " + text(last.Content)
		case len(in.Tools) > 0 && strings.Contains(user, "weather"):
			call = map[string]any{"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "get_weather", "arguments": `{"city":"Bangkok"}`}}
		default:
			content = "mock: you said " + text(last.Content)
		}
		think := strings.Contains(user, "think")
		usage := map[string]any{"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20}
		log.Printf("chat model=%s stream=%v tools=%d msgs=%d", in.Model, in.Stream, len(in.Tools), len(in.Messages))
		if !in.Stream {
			m := map[string]any{"role": "assistant", "content": content}
			finish := "stop"
			if call != nil {
				delete(call, "index")
				m["content"], m["tool_calls"], finish = nil, []any{call}, "tool_calls"
			}
			if think {
				m["reasoning_content"] = "thinking..."
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "mock-1", "object": "chat.completion", "model": in.Model, "choices": []any{map[string]any{"index": 0, "message": m, "finish_reason": finish}}, "usage": usage})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		send := func(delta map[string]any, finish any) {
			b, _ := json.Marshal(map[string]any{"id": "mock-1", "object": "chat.completion.chunk", "model": in.Model, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
		send(map[string]any{"role": "assistant"}, nil)
		if think {
			send(map[string]any{"reasoning_content": "thinking..."}, nil)
		}
		finish := "stop"
		if call != nil {
			send(map[string]any{"tool_calls": []any{call}}, nil)
			finish = "tool_calls"
		} else {
			for _, w := range strings.SplitAfter(content, " ") {
				send(map[string]any{"content": w}, nil)
			}
		}
		send(map[string]any{}, finish)
		if in.StreamOptions["include_usage"] == true {
			b, _ := json.Marshal(map[string]any{"id": "mock-1", "object": "chat.completion.chunk", "model": in.Model, "choices": []any{}, "usage": usage})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		fl.Flush()
	})
	addr := os.Getenv("MOCK_LISTEN")
	if addr == "" {
		addr = "0.0.0.0:9000"
	}
	log.Fatal(http.ListenAndServe(addr, mux))
}
