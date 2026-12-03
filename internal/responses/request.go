// Package responses lets a client that speaks OpenAI's Responses API (Codex) use the gateway, whose providers
// speak chat completions. It translates a request one way and the answer the other. Plain functions of bytes and
// values: no HTTP, no store, so each rule is tested alone.
//
// It covers what Codex sends and reads (docs/responses-api.md). The model's thinking reaches the client as
// reasoning text but is not sent back to the model, and hosted tools (web search, image generation) are not
// offered.
package responses

import (
	"encoding/json"
	"errors"
	"strings"

	"ant-queen/internal/provider"
)

// Request is the part of a Responses API request the gateway uses. Fields it does not use (store, include,
// reasoning, prompt_cache_key, text, metadata, ...) are accepted and ignored.
type Request struct {
	Model             string          `json:"model"`
	Instructions      string          `json:"instructions"`
	Input             json.RawMessage `json:"input"`
	Tools             []Tool          `json:"tools"`
	ToolChoice        json.RawMessage `json:"tool_choice"`
	Stream            bool            `json:"stream"`
	MaxOutputTokens   int64           `json:"max_output_tokens"`
	Temperature       *float64        `json:"temperature"`
	TopP              *float64        `json:"top_p"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls"`
}

// Tool is a Responses API tool: `function` (JSON arguments) or `custom` (free text, like Codex's apply_patch).
type Tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Tools       []Tool          `json:"tools"`
}

// Item is one entry of `input`.
type Item struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Input     string          `json:"input"`
	Output    json.RawMessage `json:"output"`
	Tools     []Tool          `json:"tools"`
}

// customInput is the one parameter a free-text tool gets when it is offered as a function.
const customInput = "input"

var customParameters = json.RawMessage(`{"type":"object","properties":{"input":{"type":"string","description":"The tool's input, as free text."}},"required":["input"]}`)

// Translation is a request turned into chat completions, and what is needed to turn the answer back.
type Translation struct {
	Chat   provider.Request
	Stream bool
	// Custom names the tools offered as functions that the client knows as free-text (custom) tools.
	Custom map[string]bool
}

// ToChat turns a Responses API request into a chat completions request.
func ToChat(raw []byte) (Translation, error) {
	var r Request
	if e := json.Unmarshal(raw, &r); e != nil {
		return Translation{}, errors.New("the body is not a Responses API request: " + e.Error())
	}
	if r.Model == "" {
		return Translation{}, errors.New("model is required")
	}
	items, e := inputItems(r.Input)
	if e != nil {
		return Translation{}, e
	}
	t := Translation{Stream: r.Stream, Custom: map[string]bool{}}
	t.Chat = provider.Request{
		Model:       r.Model,
		Stream:      r.Stream,
		MaxTokens:   r.MaxOutputTokens,
		Temperature: r.Temperature,
		TopP:        r.TopP,
	}
	if r.Stream {
		t.Chat.StreamOptions = &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: true}
	}
	for _, tool := range declaredTools(r.Tools, items) {
		switch tool.Type {
		case "function":
			params := tool.Parameters
			if len(params) == 0 || string(params) == "null" {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			t.Chat.Tools = append(t.Chat.Tools, provider.Tool{Type: "function", Function: provider.Function{Name: tool.Name, Description: tool.Description, Parameters: params}})
		case "custom":
			t.Custom[tool.Name] = true
			t.Chat.Tools = append(t.Chat.Tools, provider.Tool{Type: "function", Function: provider.Function{Name: tool.Name, Description: tool.Description, Parameters: customParameters}})
		}
	}
	if len(t.Chat.Tools) > 0 && isAutoOrRequired(r.ToolChoice) {
		t.Chat.ToolChoice = r.ToolChoice
	}
	t.Chat.Messages = messages(r.Instructions, items)
	if len(t.Chat.Messages) == 0 {
		return Translation{}, errors.New("input is empty")
	}
	return t, nil
}

// Responses Lite carries tool declarations in the input history. Codex wraps its
// default tools in the "functions" namespace, which uses unqualified names in calls.
func declaredTools(topLevel []Tool, items []Item) []Tool {
	var tools []Tool
	positions := map[string]int{}
	add := func(tool Tool) {
		if tool.Name == "" || (tool.Type != "function" && tool.Type != "custom") {
			return
		}
		if position, ok := positions[tool.Name]; ok {
			tools[position] = tool
			return
		}
		positions[tool.Name] = len(tools)
		tools = append(tools, tool)
	}
	addList := func(list []Tool) {
		for _, tool := range list {
			if tool.Type == "namespace" && tool.Name == "functions" {
				for _, member := range tool.Tools {
					add(member)
				}
				continue
			}
			add(tool)
		}
	}
	for _, item := range items {
		if item.Type == "additional_tools" {
			addList(item.Tools)
		}
	}
	addList(topLevel)
	return tools
}

func isAutoOrRequired(choice json.RawMessage) bool {
	s := strings.TrimSpace(string(choice))
	return s == `"auto"` || s == `"required"` || s == `"none"`
}

// inputItems reads `input`, which is either a string (one user message) or a list of items.
func inputItems(raw json.RawMessage) ([]Item, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []Item{{Type: "message", Role: "user", Content: mustJSON(text)}}, nil
	}
	var items []Item
	if e := json.Unmarshal(raw, &items); e != nil {
		return nil, errors.New("input must be a string or a list of items")
	}
	return items, nil
}

// messages builds the chat history. The instructions and the leading system or developer messages become one
// system message: several chat templates (Qwen's among them) accept a system message only at the start. A
// developer message later in the conversation is passed as a user message for the same reason.
func messages(instructions string, items []Item) []provider.Message {
	system := []string{}
	if s := strings.TrimSpace(instructions); s != "" {
		system = append(system, s)
	}
	var out []provider.Message
	leading := true
	// pending collects consecutive tool calls (and the assistant text before them) into one assistant message.
	var pending *provider.Message
	flush := func() {
		if pending != nil {
			out = append(out, *pending)
			pending = nil
		}
	}
	assistant := func() *provider.Message {
		if pending == nil {
			pending = &provider.Message{Role: "assistant"}
		}
		return pending
	}
	for _, it := range items {
		kind := it.Type
		if kind == "" && it.Role != "" {
			kind = "message"
		}
		switch kind {
		case "message":
			text, parts := content(it.Content)
			role := it.Role
			if role == "system" || role == "developer" {
				if leading {
					if text != "" {
						system = append(system, text)
					}
					continue
				}
				role = "user"
			}
			leading = false
			if role == "assistant" {
				if text == "" {
					continue
				}
				flush()
				msg := assistant()
				msg.Content = provider.Text(text)
				continue
			}
			flush()
			if role != "user" {
				role = "user"
			}
			if parts != nil {
				out = append(out, provider.Message{Role: role, Content: &provider.Content{Parts: parts}})
			} else if text != "" {
				out = append(out, provider.Message{Role: role, Content: provider.Text(text)})
			}
		case "function_call", "custom_tool_call":
			leading = false
			args := it.Arguments
			if kind == "custom_tool_call" {
				args = string(mustJSON(map[string]string{customInput: it.Input}))
			}
			if !jsonObject(args) {
				args = "{}"
			}
			msg := assistant()
			msg.ToolCalls = append(msg.ToolCalls, provider.ToolCall{ID: it.CallID, Type: "function", Function: provider.Function{Name: it.Name, Arguments: args}})
		case "function_call_output", "custom_tool_call_output":
			leading = false
			flush()
			text, _ := content(it.Output)
			if text == "" {
				text = "(no output)"
			}
			out = append(out, provider.Message{Role: "tool", ToolCallID: it.CallID, Content: provider.Text(text)})
		default:
			// reasoning, web search calls and other hosted items: a chat model cannot use them.
		}
	}
	flush()
	if len(system) > 0 {
		out = append([]provider.Message{{Role: "system", Content: provider.Text(strings.Join(system, "\n\n"))}}, out...)
	}
	return out
}

// contentPart is one entry of a Responses API content list.
type contentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
}

// content reads a Responses API content value (a string or a list of parts) as text, and as chat parts when it
// carries an image.
func content(raw json.RawMessage) (string, []provider.Part) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var list []contentPart
	if json.Unmarshal(raw, &list) != nil {
		return "", nil
	}
	var texts []string
	var parts []provider.Part
	images := false
	for _, p := range list {
		switch p.Type {
		case "input_text", "output_text", "text":
			texts = append(texts, p.Text)
			parts = append(parts, provider.Part{Type: "text", Text: p.Text})
		case "input_image":
			if strings.HasPrefix(p.ImageURL, "data:image/") {
				images = true
				parts = append(parts, provider.Part{Type: "image_url", ImageURL: &provider.ImageURL{URL: p.ImageURL}})
			}
		}
	}
	text := strings.Join(texts, "\n")
	if !images {
		return text, nil
	}
	return text, parts
}

func jsonObject(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "{") && json.Valid([]byte(s))
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
