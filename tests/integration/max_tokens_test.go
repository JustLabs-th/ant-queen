package integration

import (
	"fmt"
	"testing"
)

func chatMax(model string, max int) string {
	return fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"stream":false,"max_tokens":%d}`, model, max)
}

func TestMaxTokensAboveModelCapIsClampedNotRejected(t *testing.T) {
	f := newFixture(t, nil) // model "fast" caps output at 1000 tokens

	status, body, h := f.call("POST", "/v1/chat/completions", f.token, chatMax("fast", 8192), false)
	if status != 200 {
		t.Fatalf("oversized max_tokens must be clamped, got %d %s", status, body)
	}
	if got := f.maxTokens.Load(); got != 1000 {
		t.Fatalf("upstream must receive the model cap, got %d", got)
	}
	if got := h.Get("X-Gateway-Max-Tokens-Clamped"); got != "8192->1000" {
		t.Fatalf("clamp header: %q", got)
	}

	status, _, h = f.call("POST", "/v1/chat/completions", f.token, chatMax("fast", 500), false)
	if status != 200 || f.maxTokens.Load() != 500 || h.Get("X-Gateway-Max-Tokens-Clamped") != "" {
		t.Fatalf("within-cap value must pass through unchanged: %d %d %q", status, f.maxTokens.Load(), h.Get("X-Gateway-Max-Tokens-Clamped"))
	}
}
