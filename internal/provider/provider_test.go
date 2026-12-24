package provider

import (
	"encoding/json"
	"strings"
	"testing"

	"ant-queen/internal/config"
)

func TestAnthropicToolRoundTrip(t *testing.T) {
	raw := []byte(`{"model":"alias","messages":[{"role":"system","content":"Be helpful"},{"role":"user","content":"Weather?"},{"role":"assistant","content":null,"tool_calls":[{"id":"tool_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Bangkok\"}"}}]},{"role":"tool","tool_call_id":"tool_1","content":"Sunny"}],"tools":[{"type":"function","function":{"name":"weather","parameters":{"type":"object"}}}],"max_tokens":100}`)
	r, e := Decode(raw)
	if e != nil {
		t.Fatal(e)
	}
	body, e := Build(r, config.Model{Model: "upstream"}, config.Provider{Type: "anthropic"})
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{`"tool_result"`, `"tool_use"`, `"system":"Be helpful"`, `"model":"upstream"`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	response := []byte(`{"id":"msg_1","content":[{"type":"tool_use","id":"tool_2","name":"weather","input":{"city":"Bangkok"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5}}`)
	b, e := ConvertResponse(response, "alias")
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(b), `"finish_reason":"tool_calls"`) {
		t.Fatal(string(b))
	}
}
func TestRejectUnsupportedAndTrailingJSON(t *testing.T) {
	for _, raw := range []string{`{"model":"a","messages":[{"role":"user","content":"Hi"}],"n":2}`, `{"model":"a","messages":[{"role":"user","content":"Hi"}]} {}`, `{"model":"a","messages":[{"role":"user","content":[{"type":"image_url"}]}]}`} {
		if _, e := Decode([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
func TestStreamConvertsToolIndexesAndUsage(t *testing.T) {
	s := AnthropicStream{Model: "alias", IncludeUsage: true}
	frames := []string{
		`{"type":"message_start","message":{"id":"msg","usage":{"input_tokens":12,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"lookup"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"id\":1}"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	}
	out := ""
	for _, v := range frames {
		b, e := s.Convert([]byte("data: " + v + "\n\n"))
		if e != nil {
			t.Fatal(e)
		}
		out += string(b)
	}
	for _, want := range []string{`"index":0`, `"arguments":"{\"id\":1}"`, `"finish_reason":"tool_calls"`, `"total_tokens":16`, `[DONE]`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in %s", want, out)
		}
	}
	if !s.Done || !s.Known {
		t.Fatal("terminal state missing")
	}
}
func TestSSEMultilineAndLimit(t *testing.T) {
	var frames [][]byte
	e := ReadSSE(strings.NewReader(": ping\r\n\r\ndata: first\ndata: second\n\n"), func(b []byte) error { frames = append(frames, b); return nil })
	if e != nil || len(frames) != 2 {
		t.Fatal(e, len(frames))
	}
	if string(SSEData(frames[1])) != "first\nsecond" {
		t.Fatal(string(frames[1]))
	}
	if e := ReadSSE(strings.NewReader(strings.Repeat("x", 5<<20)), func([]byte) error { return nil }); e == nil {
		t.Fatal("unbounded event accepted")
	}
}
func TestUsageNullNotKnown(t *testing.T) {
	if ParseUsage([]byte(`{"usage":null}`), "openai").Known {
		t.Fatal("null usage treated as known")
	}
	var r Request
	_ = json.Unmarshal([]byte(`{}`), &r)
}

func TestToolWithNoArgumentsEmitsJSONObject(t *testing.T) {
	s := AnthropicStream{Model: "alias"}
	for _, v := range []string{`{"type":"message_start","message":{"id":"msg","usage":{"input_tokens":1}}}`, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"now","input":{}}}`} {
		if _, e := s.Convert([]byte("data: " + v + "\n\n")); e != nil {
			t.Fatal(e)
		}
	}
	b, e := s.Convert([]byte("data: {\"type\":\"content_block_stop\",\"index\":0}\n\n"))
	if e != nil || !strings.Contains(string(b), `"arguments":"{}"`) {
		t.Fatalf("empty tool arguments %s %v", b, e)
	}
}
func TestCacheUsageAndNegativeTokens(t *testing.T) {
	u := ParseUsage([]byte(`{"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":20,"cache_creation_input_tokens":30}}`), "anthropic")
	if !u.Known || u.Input != 60 {
		t.Fatal(u)
	}
	if ParseUsage([]byte(`{"usage":{"prompt_tokens":-10,"completion_tokens":5}}`), "openai").Known {
		t.Fatal("negative usage accepted")
	}
}

func TestRejectToolMessagesWithInvalidContent(t *testing.T) {
	for _, raw := range []string{`{"model":"a","messages":[{"role":"tool","content":null,"tool_call_id":"t","tool_calls":[{"id":"t","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`, `{"model":"a","messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"t","type":"function","function":{"name":"f","arguments":"null"}}]}]}`} {
		if _, e := Decode([]byte(raw)); e == nil {
			t.Fatalf("accepted invalid tool input %s", raw)
		}
	}
}

func TestFirstOutputIgnoresRoleAndUsageChunks(t *testing.T) {
	for _, b := range []string{`{"choices":[{"delta":{"role":"assistant","content":""}}]}`, `{"choices":[],"usage":{"prompt_tokens":1}}`, `[DONE]`} {
		if HasOutput([]byte(b)) {
			t.Fatal("non-output chunk counted", b)
		}
	}
	for _, b := range []string{`{"choices":[{"delta":{"content":"hi"}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`,
		`{"choices":[{"delta":{"reasoning":"The user"}}]}`, `{"choices":[{"delta":{"reasoning_content":"The user"}}]}`} {
		if !HasOutput([]byte(b)) {
			t.Fatal("output ignored", b)
		}
	}
}

func TestEstimateInputTokens(t *testing.T) {
	text := Text
	r := Request{Messages: []Message{{Role: "user", Content: text(strings.Repeat("abc", 1000))}}}
	if got := EstimateInputTokens(r); got != 4+1000 {
		t.Fatalf("ascii: got %d", got)
	}
	r.Messages[0].Content = text(strings.Repeat("สวัสดี", 100)) // 6 characters, 18 bytes each
	if got := EstimateInputTokens(r); got != 4+600 {
		t.Fatalf("thai: got %d", got)
	}
	r.Messages[0].Content = text(strings.Repeat("\"\n", 300)) // escapes in JSON count once
	if got := EstimateInputTokens(r); got != 4+200 {
		t.Fatalf("escaped: got %d", got)
	}
	r.Tools = []Tool{{Type: "function", Function: Function{Name: "read", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	if got := EstimateInputTokens(r); got != 4+8+(600+4+11+17+2)/3 {
		t.Fatalf("tools: got %d", got)
	}
}

func TestContentPartsAndImages(t *testing.T) {
	img := "data:image/png;base64,iVBORw0KGgo="
	raw := `{"model":"a","max_tokens":10,"messages":[{"role":"system","content":[{"type":"text","text":"Be brief"}]},` +
		`{"role":"user","content":[{"type":"text","text":"What is this?"},{"type":"image_url","image_url":{"url":"` + img + `"}}]},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"shot","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"c1","content":"done"},{"role":"user","content":"plain"}]}`
	r, e := Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	if !HasImages(r) || r.Messages[1].Content.String() != "What is this?" || r.Messages[4].Content.String() != "plain" {
		t.Fatalf("decoded: %+v", r.Messages)
	}
	// OpenAI-compatible providers get the parts back unchanged, and strings stay strings.
	body, e := Build(r, config.Model{Model: "up"}, config.Provider{Type: "openai"})
	if e != nil || !strings.Contains(string(body), `"content":[{"type":"text","text":"What is this?"},{"type":"image_url","image_url":{"url":"`+img+`"}}]`) || !strings.Contains(string(body), `"content":"plain"`) {
		t.Fatalf("openai body: %s %v", body, e)
	}
	// Anthropic gets base64 image blocks and a string system prompt.
	body, e = Build(r, config.Model{Model: "up"}, config.Provider{Type: "anthropic"})
	if e != nil || !strings.Contains(string(body), `{"source":{"data":"iVBORw0KGgo=","media_type":"image/png","type":"base64"},"type":"image"}`) || !strings.Contains(string(body), `"system":"Be brief"`) {
		t.Fatalf("anthropic body: %s %v", body, e)
	}
	if got := EstimateInputTokens(r); got < imageTokens {
		t.Fatalf("estimate ignores the image: %d", got)
	}
	for _, bad := range []string{
		`[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]`,
		`[{"type":"image_url","image_url":{"url":"data:text/html;base64,PGI+"}}]`,
		`[{"type":"input_audio","input_audio":{}}]`,
		`[]`,
		`{"type":"text","text":"x"}`,
	} {
		if _, e := Decode([]byte(`{"model":"a","messages":[{"role":"user","content":` + bad + `}]}`)); e == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, e := Decode([]byte(`{"model":"a","messages":[{"role":"system","content":[{"type":"image_url","image_url":{"url":"` + img + `"}}]},{"role":"user","content":"x"}]}`)); e == nil {
		t.Error("accepted an image in a system message")
	}
}

func TestResponseFormatIsForwardedToOpenAICompatibleProviders(t *testing.T) {
	for _, format := range []string{
		`{"type":"json_object"}`,
		`{"type":"text"}`,
		`{"type":"json_schema","json_schema":{"name":"verdict","schema":{"type":"object"}}}`,
	} {
		raw := `{"model":"a","response_format":` + format + `,"messages":[{"role":"user","content":"Hi"}]}`
		r, e := Decode([]byte(raw))
		if e != nil {
			t.Fatalf("rejected %s: %v", format, e)
		}
		body, e := Build(r, config.Model{Model: "up"}, config.Provider{Type: "openai"})
		if e != nil || !strings.Contains(string(body), `"response_format":`+format) {
			t.Fatalf("openai body lost %s: %s %v", format, body, e)
		}
	}
}

func TestNullResponseFormatIsAbsent(t *testing.T) {
	r, e := Decode([]byte(`{"model":"a","response_format":null,"messages":[{"role":"user","content":"Hi"}]}`))
	if e != nil || len(r.ResponseFormat) != 0 {
		t.Fatalf("null response_format: %v %q", e, r.ResponseFormat)
	}
	body, e := Build(r, config.Model{Model: "up"}, config.Provider{Type: "openai"})
	if e != nil || strings.Contains(string(body), "response_format") {
		t.Fatalf("null response_format leaked: %s %v", body, e)
	}
}

func TestRejectInvalidResponseFormat(t *testing.T) {
	for _, format := range []string{
		`"json_object"`,
		`{"type":"xml"}`,
		`{}`,
		`{"type":"json_schema"}`,
		`{"type":"json_schema","json_schema":"x"}`,
	} {
		raw := `{"model":"a","response_format":` + format + `,"messages":[{"role":"user","content":"Hi"}]}`
		if _, e := Decode([]byte(raw)); e == nil {
			t.Fatalf("accepted response_format %s", format)
		}
	}
}

func TestAnthropicRefusesStructuredResponseFormatButAllowsText(t *testing.T) {
	anthropic := config.Provider{Type: "anthropic"}
	decode := func(format string) Request {
		r, e := Decode([]byte(`{"model":"a","max_tokens":5,"response_format":` + format + `,"messages":[{"role":"user","content":"Hi"}]}`))
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	for _, format := range []string{`{"type":"json_object"}`, `{"type":"json_schema","json_schema":{"name":"x"}}`} {
		if _, e := Build(decode(format), config.Model{Model: "up"}, anthropic); e == nil || !strings.Contains(e.Error(), "not supported by Anthropic") {
			t.Fatalf("anthropic accepted %s: %v", format, e)
		}
	}
	body, e := Build(decode(`{"type":"text"}`), config.Model{Model: "up"}, anthropic)
	if e != nil || strings.Contains(string(body), "response_format") {
		t.Fatalf("text format should be a no-op for Anthropic: %s %v", body, e)
	}
}

func TestEnableThinkingIsForwardedToOpenAICompatibleProvidersOnly(t *testing.T) {
	r, e := Decode([]byte(`{"model":"a","max_tokens":5,"chat_template_kwargs":{"enable_thinking":false},"messages":[{"role":"user","content":"Hi"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	body, e := Build(r, config.Model{Model: "up"}, config.Provider{Type: "openai"})
	if e != nil || !strings.Contains(string(body), `"chat_template_kwargs":{"enable_thinking":false}`) {
		t.Fatalf("openai body lost enable_thinking: %s %v", body, e)
	}
	if _, e = Build(r, config.Model{Model: "up"}, config.Provider{Type: "anthropic"}); e == nil || !strings.Contains(e.Error(), "not supported by Anthropic") {
		t.Fatalf("anthropic accepted chat_template_kwargs: %v", e)
	}
}

func TestOtherTemplateOptionsAreRejected(t *testing.T) {
	for _, raw := range []string{
		`{"model":"a","chat_template_kwargs":{"system_prompt":"x"},"messages":[{"role":"user","content":"Hi"}]}`,
		`{"model":"a","chat_template_kwargs":{"enable_thinking":"no"},"messages":[{"role":"user","content":"Hi"}]}`,
	} {
		if _, e := Decode([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestAliasCanTurnThinkingOffForEveryRequest(t *testing.T) {
	alias := config.Model{Model: "up", DisableThinking: true}
	openai := config.Provider{Type: "openai"}
	plain, e := Decode([]byte(`{"model":"a","messages":[{"role":"user","content":"Hi"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	body, e := Build(plain, alias, openai)
	if e != nil || !strings.Contains(string(body), `"chat_template_kwargs":{"enable_thinking":false}`) {
		t.Fatalf("alias setting not applied: %s %v", body, e)
	}
	// A caller that states its own choice keeps it.
	asked, e := Decode([]byte(`{"model":"a","chat_template_kwargs":{"enable_thinking":true},"messages":[{"role":"user","content":"Hi"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	if body, e = Build(asked, alias, openai); e != nil || !strings.Contains(string(body), `"enable_thinking":true`) {
		t.Fatalf("caller choice overridden: %s %v", body, e)
	}
	// Without the setting nothing is added, and Anthropic aliases are never sent the option.
	if body, e = Build(plain, config.Model{Model: "up"}, openai); e != nil || strings.Contains(string(body), "chat_template_kwargs") {
		t.Fatalf("unset alias changed the request: %s %v", body, e)
	}
	if body, e = Build(plain, alias, config.Provider{Type: "anthropic"}); e != nil || strings.Contains(string(body), "chat_template_kwargs") {
		t.Fatalf("anthropic got the option: %s %v", body, e)
	}
}
