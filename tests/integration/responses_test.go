package integration

import (
	"encoding/json"
	"strings"
	"testing"
)

// A Responses API client (Codex) through the real gateway: the request reaches the provider as chat
// completions, the answer comes back as Responses events, and the request is recorded like any other.
func TestTheResponsesAPIGoesThroughTheGatewayAsChat(t *testing.T) {
	f := newFixture(t, nil)
	body := `{"model":"fast","instructions":"Be brief.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"stream":true,"store":false}`
	status, b, h := f.call("POST", "/v1/responses", f.token, body, false)
	if status != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%d %s %s", status, h.Get("Content-Type"), b)
	}
	got := string(b)
	for _, want := range []string{"event: response.created", "event: response.output_text.delta", `"delta":"Hello OpenAI"`, "event: response.completed", `"input_tokens":10`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
	if last := f.lastBody.Load().(string); !strings.Contains(last, `"messages"`) || !strings.Contains(last, "Be brief.") {
		t.Errorf("the provider got chat completions: %s", last)
	}
	f.waitRequest(h.Get("X-Request-ID"), "completed")

	status, b, _ = f.call("POST", "/v1/responses", f.token, strings.Replace(body, `"stream":true`, `"stream":false`, 1), false)
	if status != 200 || !strings.Contains(string(b), `"output_text"`) || !strings.Contains(string(b), `"total_tokens":14`) {
		t.Fatalf("not streamed: %d %s", status, b)
	}

	if status, b, _ = f.call("POST", "/v1/responses", "wrong-key", body, false); status != 401 {
		t.Fatalf("the key is checked as for chat: %d %s", status, b)
	}
	if status, _, _ = f.call("POST", "/v1/responses", f.token, `{"input":"hi"}`, false); status != 400 {
		t.Fatalf("a request without a model: %d", status)
	}
}

func TestResponsesLiteToolsReachTheProvider(t *testing.T) {
	f := newFixture(t, nil)
	body := `{
		"model":"fast",
		"input":[
			{"type":"additional_tools","role":"developer","tools":[
				{"type":"namespace","name":"functions","tools":[
					{"type":"custom","name":"apply_patch","description":"Apply a patch"}
				]}
			]},
			{"type":"message","role":"user","content":"fix arithmetic.py"}
		],
		"stream":true
	}`
	status, response, _ := f.call("POST", "/v1/responses", f.token, body, false)
	if status != 200 || !strings.Contains(string(response), "response.completed") {
		t.Fatalf("status %d: %s", status, response)
	}
	raw, _ := f.lastBody.Load().(string)
	var upstream struct {
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name       string `json:"name"`
				Parameters struct {
					Required []string `json:"required"`
				} `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(raw), &upstream); err != nil {
		t.Fatal(err)
	}
	if len(upstream.Tools) != 1 || upstream.Tools[0].Type != "function" || upstream.Tools[0].Function.Name != "apply_patch" || strings.Join(upstream.Tools[0].Function.Parameters.Required, ",") != "input" {
		t.Fatalf("upstream tools: %+v", upstream.Tools)
	}
}
