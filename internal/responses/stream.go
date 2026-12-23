package responses

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// chatChunk is the part of a chat completions stream chunk (or a whole completion) the translation reads.
type chatChunk struct {
	ID      string `json:"id"`
	Choices []struct {
		Delta        chatMessage `json:"delta"`
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

type chatMessage struct {
	Content string `json:"content"`
	// The model's thinking, apart from its answer: vLLM's reasoning parser sends it as `reasoning_content`
	// (older releases) or `reasoning`.
	ReasoningContent string `json:"reasoning_content"`
	Reasoning        string `json:"reasoning"`
	ToolCalls        []struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type toolCall struct {
	id, name string
	args     strings.Builder
}

// Stream turns a chat completions stream into Responses API events, one chunk at a time.
type Stream struct {
	custom     map[string]bool
	namespaced map[string]ToolRef
	search     bool
	id         string
	started    bool
	thinking   strings.Builder
	text       strings.Builder
	textOpen   bool
	calls      map[int]*toolCall
	usage      map[string]int64
	// Why the answer is unfinished (`incomplete_details.reason`), when the model stopped before it was done.
	incomplete string
	done       bool
	// Each output item gets its own output_index in the order it starts; -1 until it has one.
	reasoningIndex, messageIndex, nextIndex int
}

// NewStream starts translating the answer to t's request.
func NewStream(t Translation, responseID string) *Stream {
	return &Stream{custom: t.Custom, namespaced: t.Namespaced, search: t.Search, id: responseID, calls: map[int]*toolCall{}, reasoningIndex: -1, messageIndex: -1}
}

// place gives an item its output_index the first time it is needed.
func (s *Stream) place(index *int) int {
	if *index < 0 {
		*index = s.nextIndex
		s.nextIndex++
	}
	return *index
}

// Event is one Responses API server-sent event, ready to write as `event: <Type>\ndata: <Data>\n\n`.
type Event struct {
	Type string
	Data []byte
}

func event(kind string, fields map[string]any) Event {
	fields["type"] = kind
	b, _ := json.Marshal(fields)
	return Event{Type: kind, Data: b}
}

func (s *Stream) messageID() string   { return "msg_" + s.id }
func (s *Stream) reasoningID() string { return "rs_" + s.id }

func (m chatMessage) thought() string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	return m.Reasoning
}

// Chunk translates one `data:` payload of the chat stream. `[DONE]` ends the response.
func (s *Stream) Chunk(data []byte) []Event {
	if s.done {
		return nil
	}
	var out []Event
	if !s.started {
		s.started = true
		out = append(out, event("response.created", map[string]any{"response": map[string]any{"id": s.id, "status": "in_progress"}}))
	}
	if strings.TrimSpace(string(data)) == "[DONE]" {
		return append(out, s.Finish()...)
	}
	var c chatChunk
	if json.Unmarshal(data, &c) != nil {
		return out
	}
	if len(c.Error) > 0 && string(c.Error) != "null" {
		s.done = true
		return append(out, event("response.failed", map[string]any{"response": map[string]any{"id": s.id, "status": "failed", "error": json.RawMessage(c.Error)}}))
	}
	if c.Usage != nil {
		s.usage = map[string]int64{"input_tokens": c.Usage.PromptTokens, "output_tokens": c.Usage.CompletionTokens, "total_tokens": c.Usage.PromptTokens + c.Usage.CompletionTokens}
	}
	for _, choice := range c.Choices {
		s.stopped(choice.FinishReason)
		d := choice.Delta
		if t := d.thought(); t != "" {
			// Codex drops reasoning text for an item it has not been told about, so the item is added first.
			if s.reasoningIndex < 0 {
				out = append(out, event("response.output_item.added", map[string]any{"output_index": s.place(&s.reasoningIndex), "item": map[string]any{"id": s.reasoningID(), "type": "reasoning", "summary": []any{}, "content": []any{}}}))
			}
			s.thinking.WriteString(t)
			out = append(out, event("response.reasoning_text.delta", map[string]any{"item_id": s.reasoningID(), "output_index": s.reasoningIndex, "content_index": 0, "delta": t}))
		}
		if d.Content != "" {
			if !s.textOpen {
				s.textOpen = true
				out = append(out, event("response.output_item.added", map[string]any{"output_index": s.place(&s.messageIndex), "item": map[string]any{"id": s.messageID(), "type": "message", "role": "assistant", "status": "in_progress", "content": []any{}}}))
			}
			s.text.WriteString(d.Content)
			out = append(out, event("response.output_text.delta", map[string]any{"item_id": s.messageID(), "output_index": s.messageIndex, "content_index": 0, "delta": d.Content}))
		}
		for _, tc := range d.ToolCalls {
			call := s.calls[tc.Index]
			if call == nil {
				call = &toolCall{}
				s.calls[tc.Index] = call
			}
			if tc.ID != "" {
				call.id = tc.ID
			}
			if tc.Function.Name != "" {
				call.name = tc.Function.Name
			}
			call.args.WriteString(tc.Function.Arguments)
		}
	}
	return out
}

// Interrupt is used when the transport ended without a terminal event.
func (s *Stream) Interrupt() []Event {
	if s.done {
		return nil
	}
	s.done = true
	return []Event{event("response.failed", map[string]any{"response": map[string]any{
		"id": s.id, "status": "failed",
		"error": map[string]string{"code": "response_interrupted", "message": "Upstream stream ended before completion."},
	}})}
}

// Finish closes the response at `[DONE]`.
func (s *Stream) Finish() []Event {
	if s.done {
		return nil
	}
	s.done = true
	out := s.Items()
	response := s.ending()
	response["id"] = s.id
	if s.usage != nil {
		response["usage"] = s.usage
	}
	return append(out, event("response."+response["status"].(string), map[string]any{"response": response}))
}

// stopped notes why the model stopped. Only a stop that leaves the answer unfinished matters: running out of output
// tokens, or the provider's content filter.
func (s *Stream) stopped(finishReason string) {
	switch finishReason {
	case "length":
		s.incomplete = "max_output_tokens"
	case "content_filter":
		s.incomplete = "content_filter"
	}
}

// ending is how the response ends: completed, or incomplete with the reason. Codex tells the person an incomplete
// response was cut off rather than taking it as the whole answer.
func (s *Stream) ending() map[string]any {
	if s.incomplete == "" {
		return map[string]any{"status": "completed"}
	}
	return map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": s.incomplete}}
}

func (s *Stream) itemStatus() string {
	if s.incomplete != "" {
		return "incomplete"
	}
	return "completed"
}

// Items are the `response.output_item.done` events for the answer so far, in output_index order: the reasoning and
// the message in the order they started, then each tool call in the order the model made them.
func (s *Stream) Items() []Event {
	type placed struct {
		index int
		item  map[string]any
	}
	var items []placed
	if s.thinking.Len() > 0 {
		items = append(items, placed{s.place(&s.reasoningIndex), s.reasoningItem()})
	}
	if s.textOpen || s.text.Len() > 0 {
		items = append(items, placed{s.place(&s.messageIndex), s.messageItem()})
	}
	sort.Slice(items, func(a, b int) bool { return items[a].index < items[b].index })
	keys := make([]int, 0, len(s.calls))
	for k := range s.calls {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		items = append(items, placed{s.nextIndex, s.callItem(k)})
		s.nextIndex++
	}
	out := make([]Event, 0, len(items))
	for _, p := range items {
		out = append(out, event("response.output_item.done", map[string]any{"output_index": p.index, "item": p.item}))
	}
	return out
}

// reasoningItem carries the model's thinking as plain text. Codex shows it; when Codex sends it back on the next
// turn, ToChat drops it, as chat models do not take their earlier thinking as input.
func (s *Stream) reasoningItem() map[string]any {
	return map[string]any{"id": s.reasoningID(), "type": "reasoning", "summary": []any{}, "encrypted_content": nil,
		"content": []any{map[string]any{"type": "reasoning_text", "text": s.thinking.String()}}}
}

func (s *Stream) messageItem() map[string]any {
	return map[string]any{"id": s.messageID(), "type": "message", "role": "assistant", "status": s.itemStatus(),
		"content": []any{map[string]any{"type": "output_text", "text": s.text.String(), "annotations": []any{}}}}
}

// callItem is the model's tool call as the client knows the tool: a free-text tool gets its `input` back as text,
// and a tool in a namespace gets its own name and the namespace back.
func (s *Stream) callItem(k int) map[string]any {
	c := s.calls[k]
	id := c.id
	if id == "" {
		id = fmt.Sprintf("call_%s_%d", s.id, k)
	}
	args := c.args.String()
	if s.search && c.name == searchTool {
		// The client runs the search and answers with a tool_search_output listing the tools found.
		var query map[string]any
		if json.Unmarshal([]byte(args), &query) != nil || query == nil {
			query = map[string]any{}
		}
		return map[string]any{"id": "tsc_" + id, "type": "tool_search_call", "status": "completed", "call_id": id, "execution": "client", "arguments": query}
	}
	var item map[string]any
	if s.custom[c.name] {
		var in map[string]any
		input := args
		if json.Unmarshal([]byte(args), &in) == nil {
			if v, ok := in[customInput].(string); ok {
				input = v
			}
		}
		item = map[string]any{"id": "ctc_" + id, "type": "custom_tool_call", "status": "completed", "call_id": id, "name": c.name, "input": input}
	} else {
		if !jsonObject(args) {
			args = "{}"
		}
		item = map[string]any{"id": "fc_" + id, "type": "function_call", "status": "completed", "call_id": id, "name": c.name, "arguments": args}
	}
	if ref, ok := s.namespaced[c.name]; ok {
		item["name"], item["namespace"] = ref.Name, ref.Namespace
	}
	return item
}

// FromCompletion turns a whole (not streamed) chat completion, the answer to t's request, into a Responses API
// response object.
func FromCompletion(raw []byte, t Translation, responseID string) ([]byte, error) {
	var c chatChunk
	if e := json.Unmarshal(raw, &c); e != nil {
		return nil, e
	}
	s := NewStream(t, responseID)
	for _, choice := range c.Choices {
		s.stopped(choice.FinishReason)
		m := choice.Message
		s.thinking.WriteString(m.thought())
		if m.Content != "" {
			s.textOpen = true
			s.text.WriteString(m.Content)
		}
		for i, tc := range m.ToolCalls {
			call := &toolCall{id: tc.ID, name: tc.Function.Name}
			call.args.WriteString(tc.Function.Arguments)
			s.calls[i] = call
		}
	}
	var output []any
	for _, e := range s.Items() {
		var ev struct {
			Item any `json:"item"`
		}
		_ = json.Unmarshal(e.Data, &ev)
		output = append(output, ev.Item)
	}
	if output == nil {
		output = []any{}
	}
	response := s.ending()
	response["id"], response["object"], response["output"] = responseID, "response", output
	if c.Usage != nil {
		response["usage"] = map[string]int64{"input_tokens": c.Usage.PromptTokens, "output_tokens": c.Usage.CompletionTokens, "total_tokens": c.Usage.PromptTokens + c.Usage.CompletionTokens}
	}
	return json.Marshal(response)
}
