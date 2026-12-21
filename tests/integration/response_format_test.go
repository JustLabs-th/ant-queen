package integration

import (
	"strings"
	"testing"

	"ant-queen/internal/config"
)

func chatWithFormat(model, format string) string {
	return `{"model":"` + model + `","max_tokens":50,"response_format":` + format + `,"messages":[{"role":"user","content":"Reply as JSON."}]}`
}

// factory-api asks its vision judge for JSON, so the gateway must pass response_format through.
func TestChatForwardsResponseFormat(t *testing.T) {
	f := newFixture(t, nil)
	status, body, _ := f.call("POST", "/v1/chat/completions", f.token, chatWithFormat("fast", `{"type":"json_object"}`), false)
	last, _ := f.lastBody.Load().(string)
	if status != 200 || !strings.Contains(last, `"response_format":{"type":"json_object"}`) {
		t.Fatalf("openai: %d %s; upstream got %s", status, body, last)
	}
}

func TestResponseFormatRefusedWhereItCannotBeHonoured(t *testing.T) {
	f := newFixture(t, nil)
	calls := f.calls.Load()
	// Anthropic has no JSON mode: refuse rather than answer in prose and call it JSON.
	status, body, _ := f.call("POST", "/v1/chat/completions", f.token, chatWithFormat("quality", `{"type":"json_object"}`), false)
	if status != 400 || !strings.Contains(string(body), "unsupported_request") || f.calls.Load() != calls {
		t.Fatalf("anthropic json_object: %d %s", status, body)
	}
	// A malformed format never reaches a provider either.
	status, body, _ = f.call("POST", "/v1/chat/completions", f.token, chatWithFormat("fast", `{"type":"xml"}`), false)
	if status != 400 || !strings.Contains(string(body), "invalid_request") || f.calls.Load() != calls {
		t.Fatalf("bad type: %d %s", status, body)
	}
	// Plain text is the default everywhere, so it is accepted for Anthropic too.
	if status, body, _ = f.call("POST", "/v1/chat/completions", f.token, chatWithFormat("quality", `{"type":"text"}`), false); status != 200 {
		t.Fatalf("anthropic text: %d %s", status, body)
	}
}

// Qwen-style reasoning models spend the caller's whole time budget thinking, so callers can switch it off.
func TestChatForwardsEnableThinking(t *testing.T) {
	f := newFixture(t, nil)
	body := `{"model":"fast","max_tokens":50,"chat_template_kwargs":{"enable_thinking":false},"messages":[{"role":"user","content":"Hi"}]}`
	status, resp, _ := f.call("POST", "/v1/chat/completions", f.token, body, false)
	last, _ := f.lastBody.Load().(string)
	if status != 200 || !strings.Contains(last, `"chat_template_kwargs":{"enable_thinking":false}`) {
		t.Fatalf("openai: %d %s; upstream got %s", status, resp, last)
	}
	calls := f.calls.Load()
	body = strings.Replace(body, `"model":"fast"`, `"model":"quality"`, 1)
	if status, resp, _ = f.call("POST", "/v1/chat/completions", f.token, body, false); status != 400 || !strings.Contains(string(resp), "unsupported_request") || f.calls.Load() != calls {
		t.Fatalf("anthropic: %d %s", status, resp)
	}
}

func TestAliasThatTurnsThinkingOffIsSentTheOption(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		m := c.Models["fast"]
		m.DisableThinking = true
		c.Models["fast"] = m
	})
	body := `{"model":"fast","max_tokens":50,"messages":[{"role":"user","content":"Hi"}]}`
	status, resp, _ := f.call("POST", "/v1/chat/completions", f.token, body, false)
	last, _ := f.lastBody.Load().(string)
	if status != 200 || !strings.Contains(last, `"chat_template_kwargs":{"enable_thinking":false}`) {
		t.Fatalf("%d %s; upstream got %s", status, resp, last)
	}
}
