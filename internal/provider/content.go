package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// Content is a message's content as OpenAI accepts it: a string, or an array of parts. The
// gateway accepts text parts and images given inline as data URLs (what Ant Code sends when a
// person attaches a picture or a tool returns one). Remote image URLs are refused, so a provider
// is never asked to fetch an address chosen by a caller.
type Content struct {
	Text  string
	Parts []Part // nil when the content was a string
}

type Part struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

// Text returns content as a string (handy in tests and for system prompts).
func Text(s string) *Content { return &Content{Text: s} }

func (c *Content) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &c.Text)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var parts []Part
	if e := d.Decode(&parts); e != nil {
		return errors.New("content must be a string or an array of text and image_url parts")
	}
	if len(parts) == 0 {
		return errors.New("content array is empty")
	}
	for _, p := range parts {
		switch p.Type {
		case "text":
			if p.ImageURL != nil {
				return errors.New("a text part has no image_url")
			}
		case "image_url":
			if p.ImageURL == nil || p.Text != "" {
				return errors.New("an image_url part needs image_url.url")
			}
			if _, _, ok := dataImage(p.ImageURL.URL); !ok {
				return errors.New("images must be inline data URLs (data:image/...;base64,...)")
			}
		default:
			return errors.New("unsupported content part type: " + p.Type)
		}
	}
	c.Parts = parts
	return nil
}

func (c Content) MarshalJSON() ([]byte, error) {
	if c.Parts == nil {
		return json.Marshal(c.Text)
	}
	return json.Marshal(c.Parts)
}

// String is the content's text: the string, or its text parts joined by blank lines.
func (c *Content) String() string {
	if c == nil {
		return ""
	}
	if c.Parts == nil {
		return c.Text
	}
	var texts []string
	for _, p := range c.Parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

// Images counts the image parts.
func (c *Content) Images() int {
	if c == nil {
		return 0
	}
	n := 0
	for _, p := range c.Parts {
		if p.Type == "image_url" {
			n++
		}
	}
	return n
}

// HasImages reports whether any message carries an image.
func HasImages(r Request) bool {
	for _, m := range r.Messages {
		if m.Content.Images() > 0 {
			return true
		}
	}
	return false
}

// dataImage splits data:image/<type>;base64,<data> into its media type and data.
func dataImage(u string) (mediaType, data string, ok bool) {
	rest, found := strings.CutPrefix(u, "data:")
	if !found {
		return "", "", false
	}
	meta, data, found := strings.Cut(rest, ",")
	mediaType, enc, _ := strings.Cut(meta, ";")
	if !found || enc != "base64" || data == "" {
		return "", "", false
	}
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mediaType, data, true
	}
	return "", "", false
}

// anthropicBlocks converts content to Anthropic content blocks.
func (c *Content) anthropicBlocks() []any {
	if c == nil {
		return nil
	}
	if c.Parts == nil {
		if c.Text == "" {
			return nil
		}
		return []any{map[string]any{"type": "text", "text": c.Text}}
	}
	var out []any
	for _, p := range c.Parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, map[string]any{"type": "text", "text": p.Text})
			}
		case "image_url":
			mediaType, data, _ := dataImage(p.ImageURL.URL)
			out = append(out, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mediaType, "data": data}})
		}
	}
	return out
}
