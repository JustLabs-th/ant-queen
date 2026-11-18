package integration

import (
	"strings"
	"testing"

	"ant-queen/internal/config"
)

const pngURL = "data:image/png;base64,iVBORw0KGgo="

func chatWithImage(model string) string {
	return `{"model":"` + model + `","max_tokens":50,"messages":[{"role":"user","content":[{"type":"text","text":"What is in this picture?"},{"type":"image_url","image_url":{"url":"` + pngURL + `"}}]}]}`
}

// Ant Code sends content as an array of parts when a person attaches an image.
func TestChatAcceptsContentParts(t *testing.T) {
	f := newFixture(t, nil)
	status, body, _ := f.call("POST", "/v1/chat/completions", f.token, chatWithImage("fast"), false)
	last, _ := f.lastBody.Load().(string)
	if status != 200 || !strings.Contains(last, `{"type":"image_url","image_url":{"url":"`+pngURL+`"}}`) {
		t.Fatalf("openai: %d %s; upstream got %s", status, body, last)
	}
	status, body, _ = f.call("POST", "/v1/chat/completions", f.token, chatWithImage("quality"), false)
	last, _ = f.lastBody.Load().(string)
	if status != 200 || !strings.Contains(last, `"type":"image"`) || !strings.Contains(last, `"media_type":"image/png"`) {
		t.Fatalf("anthropic: %d %s; upstream got %s", status, body, last)
	}
	// A remote image URL is refused before anything reaches the provider.
	calls := f.calls.Load()
	remote := strings.Replace(chatWithImage("fast"), pngURL, "http://169.254.169.254/x.png", 1)
	if status, body, _ = f.call("POST", "/v1/chat/completions", f.token, remote, false); status != 400 || f.calls.Load() != calls {
		t.Fatalf("remote image: %d %s", status, body)
	}
}

func TestImagesRefusedForTextOnlyModel(t *testing.T) {
	no := false
	f := newFixture(t, func(c *config.Config) {
		m := c.Models["fast"]
		m.Images = &no
		c.Models["fast"] = m
	})
	calls := f.calls.Load()
	status, body, _ := f.call("POST", "/v1/chat/completions", f.token, chatWithImage("fast"), false)
	if status != 400 || !strings.Contains(string(body), "images_unsupported") || f.calls.Load() != calls {
		t.Fatalf("text-only model: %d %s", status, body)
	}
	// Parts with text only are still fine.
	textOnly := `{"model":"fast","max_tokens":50,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`
	if status, body, _ = f.call("POST", "/v1/chat/completions", f.token, textOnly, false); status != 200 {
		t.Fatalf("text parts: %d %s", status, body)
	}
}
