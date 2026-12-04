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
	"strconv"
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
	Namespace string          `json:"namespace"`
	// Arguments is a JSON string for a function call and a JSON object for a tool search call.
	Arguments json.RawMessage `json:"arguments"`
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
	// Namespaced maps a function name offered to the model back to the namespaced tool the client declared.
	Namespaced map[string]ToolRef
	// Search is whether the client offers tool search: a call to it goes back as a tool_search_call.
	Search bool
}

// searchTool is the function a chat model calls to search the tools the client holds back (Codex's tool_search,
// run by the client: it answers with the tools found, which the model may call from then on).
const searchTool = "tool_search"

// ToolRef is a tool inside a namespace, as the client names it: Codex groups each MCP server's tools in one
// namespace and expects a call to name both.
type ToolRef struct {
	Namespace, Name string
}

// defaultNamespace holds Codex's own tools, whose calls use their bare names.
const defaultNamespace = "functions"

// qualifiedName is the one function name a chat model sees for a namespaced tool, joined the way Codex joins an MCP
// tool's name (`mcp__server` + `__` + `tool`). Chat function names allow letters, digits, `_` and `-`, as do these.
func qualifiedName(namespace, name string) string {
	if namespace == "" || namespace == defaultNamespace {
		return name
	}
	return strings.TrimRight(namespace, "_") + "__" + strings.TrimLeft(name, "_")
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
	t := Translation{Stream: r.Stream, Custom: map[string]bool{}, Namespaced: map[string]ToolRef{}}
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
	tools := declaredTools(r.Tools, items)
	aliases := toolAliases(tools)
	for _, d := range tools {
		tool, name := d.tool, aliases[d.ref()]
		if d.ref().Namespace != "" {
			t.Namespaced[name] = ToolRef{Namespace: d.namespace, Name: tool.Name}
		}
		switch tool.Type {
		case "function":
			params := tool.Parameters
			if len(params) == 0 || string(params) == "null" {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			t.Chat.Tools = append(t.Chat.Tools, provider.Tool{Type: "function", Function: provider.Function{Name: name, Description: tool.Description, Parameters: params}})
		case "custom":
			t.Custom[name] = true
			t.Chat.Tools = append(t.Chat.Tools, provider.Tool{Type: "function", Function: provider.Function{Name: name, Description: tool.Description, Parameters: customParameters}})
		case searchTool:
			t.Search = true
			t.Chat.Tools = append(t.Chat.Tools, provider.Tool{Type: "function", Function: provider.Function{Name: searchTool, Description: tool.Description, Parameters: tool.Parameters}})
		}
	}
	if len(t.Chat.Tools) > 0 && isAutoOrRequired(r.ToolChoice) {
		t.Chat.ToolChoice = r.ToolChoice
	}
	t.Chat.Messages = messages(r.Instructions, items, aliases)
	if len(t.Chat.Messages) == 0 {
		return Translation{}, errors.New("input is empty")
	}
	return t, nil
}

// declared is a tool the client offers and the namespace it sits in ("" for a top-level tool).
type declared struct {
	namespace string
	tool      Tool
}

func (d declared) ref() ToolRef {
	namespace := d.namespace
	if namespace == defaultNamespace {
		namespace = ""
	}
	return ToolRef{Namespace: namespace, Name: d.tool.Name}
}

// toolAliases preserves ordinary names while assigning distinct names to declarations that flatten to the same name.
func toolAliases(tools []declared) map[ToolRef]string {
	aliases := make(map[ToolRef]string, len(tools))
	reserved := make(map[string]bool, len(tools))
	for _, d := range tools {
		name := qualifiedName(d.namespace, d.tool.Name)
		reserved[name] = true
		if d.ref().Namespace == "" || d.tool.Type == searchTool {
			aliases[d.ref()] = name
		}
	}
	used := make(map[string]bool, len(aliases))
	for _, name := range aliases {
		used[name] = true
	}
	for _, d := range tools {
		ref := d.ref()
		if _, ok := aliases[ref]; ok {
			continue
		}
		base := qualifiedName(ref.Namespace, ref.Name)
		name := base
		if used[name] {
			for n := 2; ; n++ {
				suffix := "_" + strconv.Itoa(n)
				name = base[:min(len(base), 64-len(suffix))] + suffix
				if !reserved[name] && !used[name] {
					break
				}
			}
		}
		used[name] = true
		aliases[ref] = name
	}
	return aliases
}

func toolAlias(aliases map[ToolRef]string, namespace, name string) string {
	if namespace == defaultNamespace {
		namespace = ""
	}
	if alias, ok := aliases[ToolRef{Namespace: namespace, Name: name}]; ok {
		return alias
	}
	return qualifiedName(namespace, name)
}

// declaredTools reads the tools the client offers: top-level ones and those in namespaces, those declared in the
// input history (Responses Lite), and those a tool search found earlier in the conversation. Codex puts its own
// tools in the "functions" namespace and each MCP server's tools in a namespace of their own. A later declaration
// of the same tool replaces an earlier one.
func declaredTools(topLevel []Tool, items []Item) []declared {
	var tools []declared
	positions := map[ToolRef]int{}
	add := func(namespace string, tool Tool) {
		if tool.Type == searchTool {
			tool.Name = searchTool
		}
		if tool.Name == "" || (tool.Type != "function" && tool.Type != "custom" && tool.Type != searchTool) {
			return
		}
		key := (declared{namespace, tool}).ref()
		if position, ok := positions[key]; ok {
			tools[position] = declared{namespace, tool}
			return
		}
		positions[key] = len(tools)
		tools = append(tools, declared{namespace, tool})
	}
	addList := func(list []Tool) {
		for _, tool := range list {
			if tool.Type == "namespace" {
				for _, member := range tool.Tools {
					add(tool.Name, member)
				}
				continue
			}
			add("", tool)
		}
	}
	for _, item := range items {
		if item.Type == "additional_tools" || item.Type == "tool_search_output" {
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
func messages(instructions string, items []Item, aliases map[ToolRef]string) []provider.Message {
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
		case "function_call", "custom_tool_call", "tool_search_call":
			leading = false
			name, args := toolAlias(aliases, it.Namespace, it.Name), callArguments(it.Arguments)
			switch kind {
			case "custom_tool_call":
				args = string(mustJSON(map[string]string{customInput: it.Input}))
			case "tool_search_call":
				name = searchTool
			}
			if !jsonObject(args) {
				args = "{}"
			}
			msg := assistant()
			msg.ToolCalls = append(msg.ToolCalls, provider.ToolCall{ID: it.CallID, Type: "function", Function: provider.Function{Name: name, Arguments: args}})
		case "function_call_output", "custom_tool_call_output":
			leading = false
			flush()
			text, _ := content(it.Output)
			if text == "" {
				text = "(no output)"
			}
			out = append(out, provider.Message{Role: "tool", ToolCallID: it.CallID, Content: provider.Text(text)})
		case "tool_search_output":
			// The tools found are offered from here on (declaredTools); the model reads which they are.
			leading = false
			flush()
			out = append(out, provider.Message{Role: "tool", ToolCallID: it.CallID, Content: provider.Text(foundTools(it.Tools, aliases))})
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

// callArguments reads a call's arguments, which a function call sends as a JSON string and a tool search call as a
// JSON object.
func callArguments(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(raw)
}

// foundTools tells the model which tools a tool search made available, by the names it calls them with.
func foundTools(found []Tool, aliases map[ToolRef]string) string {
	var lines []string
	for _, d := range declaredTools(found, nil) {
		line := toolAlias(aliases, d.namespace, d.tool.Name)
		if desc := strings.TrimSpace(d.tool.Description); desc != "" {
			line += ": " + strings.SplitN(desc, "\n", 2)[0]
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "No tools matched the search."
	}
	return "These tools are now available:\n" + strings.Join(lines, "\n")
}

func jsonObject(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "{") && json.Valid([]byte(s))
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
