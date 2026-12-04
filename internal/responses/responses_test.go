package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"ant-queen/internal/provider"
)

// What Codex sends on a second turn: instructions, its developer messages, the person's message, a function call
// it made with its output, a free-text apply_patch call, and a reasoning item.
const codexTurn = `{
  "model": "SRT-Think",
  "instructions": "You are Codex.",
  "input": [
    {"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "sandbox: workspace-write"}]},
    {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "list the files"}]},
    {"type": "reasoning", "id": "rs_1", "summary": [], "encrypted_content": null},
    {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Listing."}]},
    {"type": "function_call", "name": "shell", "arguments": "{\"command\":[\"ls\"]}", "call_id": "call_1"},
    {"type": "custom_tool_call", "name": "apply_patch", "input": "*** Begin Patch", "call_id": "call_2"},
    {"type": "function_call_output", "call_id": "call_1", "output": "a.txt"},
    {"type": "custom_tool_call_output", "call_id": "call_2", "output": "Done!"},
    {"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "approval changed"}]}
  ],
  "tools": [
    {"type": "function", "name": "shell", "description": "Runs a command", "parameters": {"type": "object", "properties": {"command": {"type": "array"}}}},
    {"type": "custom", "name": "apply_patch", "description": "Edits files", "format": {"type": "grammar"}},
    {"type": "web_search"}
  ],
  "tool_choice": "auto",
  "parallel_tool_calls": false,
  "reasoning": {"effort": "medium"},
  "store": false,
  "stream": true,
  "include": ["reasoning.encrypted_content"],
  "prompt_cache_key": "abc"
}`

func TestACodexTurnBecomesAChatRequestTheGatewayAccepts(t *testing.T) {
	tr, e := ToChat([]byte(codexTurn))
	if e != nil {
		t.Fatal(e)
	}
	c := tr.Chat
	if c.Model != "SRT-Think" || !c.Stream || c.StreamOptions == nil || !c.StreamOptions.IncludeUsage {
		t.Fatalf("request: %+v", c)
	}
	roles := []string{}
	for _, m := range c.Messages {
		roles = append(roles, m.Role)
	}
	if got := strings.Join(roles, ","); got != "system,user,assistant,tool,tool,user" {
		t.Fatalf("roles: %s", got)
	}
	if s := c.Messages[0].Content.String(); s != "You are Codex.\n\nsandbox: workspace-write" {
		t.Errorf("one system message at the start: %q", s)
	}
	a := c.Messages[2]
	if a.Content.String() != "Listing." || len(a.ToolCalls) != 2 {
		t.Fatalf("the assistant's text and both calls in one message: %+v", a)
	}
	if a.ToolCalls[1].Function.Arguments != `{"input":"*** Begin Patch"}` {
		t.Errorf("a free-text call becomes a function call with one input: %s", a.ToolCalls[1].Function.Arguments)
	}
	if c.Messages[3].ToolCallID != "call_1" || c.Messages[3].Content.String() != "a.txt" {
		t.Errorf("tool output: %+v", c.Messages[3])
	}
	if len(c.Tools) != 2 || c.Tools[1].Function.Name != "apply_patch" || !tr.Custom["apply_patch"] {
		t.Errorf("tools: %+v custom: %v", c.Tools, tr.Custom)
	}
	// The gateway's own validation must accept what comes out.
	b, _ := json.Marshal(c)
	if _, e := provider.Decode(b); e != nil {
		t.Fatalf("the gateway refuses the translation: %v\n%s", e, b)
	}
}

func TestAStringInputIsOneUserMessage(t *testing.T) {
	tr, e := ToChat([]byte(`{"model":"m","input":"hi"}`))
	if e != nil || len(tr.Chat.Messages) != 1 || tr.Chat.Messages[0].Role != "user" || tr.Chat.Messages[0].Content.String() != "hi" {
		t.Fatalf("%+v %v", tr.Chat.Messages, e)
	}
}

func TestARequestWithoutAModelOrInputIsRefused(t *testing.T) {
	for _, body := range []string{`{"input":"hi"}`, `{"model":"m","input":[]}`, `not json`} {
		if _, e := ToChat([]byte(body)); e == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func types(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.Type)
	}
	return strings.Join(out, ",")
}

func TestAStreamedAnswerWithTextAndToolCallsBecomesResponsesEvents(t *testing.T) {
	s := NewStream(Translation{Custom: map[string]bool{"apply_patch": true}}, "resp_1")
	var events []Event
	for _, chunk := range []string{
		`{"choices":[{"delta":{"role":"assistant","content":"Let me "}}]}`,
		`{"choices":[{"delta":{"content":"look."}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"shell","arguments":"{\"command\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"[\"ls\"]}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"apply_patch","arguments":"{\"input\":\"*** Begin Patch\"}"}}]}}]}`,
		`{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20}}`,
		`[DONE]`,
	} {
		events = append(events, s.Chunk([]byte(chunk))...)
	}
	want := "response.created,response.output_item.added,response.output_text.delta,response.output_text.delta," +
		"response.output_item.done,response.output_item.done,response.output_item.done,response.completed"
	if got := types(events); got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	var message, call, patch, done struct {
		Item     map[string]any `json:"item"`
		Response map[string]any `json:"response"`
	}
	_ = json.Unmarshal(events[4].Data, &message)
	_ = json.Unmarshal(events[5].Data, &call)
	_ = json.Unmarshal(events[6].Data, &patch)
	_ = json.Unmarshal(events[7].Data, &done)
	if text := message.Item["content"].([]any)[0].(map[string]any)["text"]; text != "Let me look." {
		t.Errorf("message: %v", message.Item)
	}
	if call.Item["type"] != "function_call" || call.Item["call_id"] != "call_a" || call.Item["arguments"] != `{"command":["ls"]}` {
		t.Errorf("function call: %v", call.Item)
	}
	if patch.Item["type"] != "custom_tool_call" || patch.Item["input"] != "*** Begin Patch" || patch.Item["call_id"] != "call_b" {
		t.Errorf("a free-text tool gets its text back: %v", patch.Item)
	}
	usage := done.Response["usage"].(map[string]any)
	if done.Response["id"] != "resp_1" || usage["input_tokens"] != float64(100) || usage["total_tokens"] != float64(120) {
		t.Errorf("completed: %v", done.Response)
	}
}

func TestAStreamThatStopsWithoutDoneIsStillCompleted(t *testing.T) {
	s := NewStream(Translation{}, "resp_1")
	s.Chunk([]byte(`{"choices":[{"delta":{"content":"hi"}}]}`))
	if got := types(s.Finish()); got != "response.output_item.done,response.completed" {
		t.Fatalf("%s", got)
	}
	if s.Finish() != nil || s.Chunk([]byte(`[DONE]`)) != nil {
		t.Error("a finished stream says nothing more")
	}
}

func TestTheModelsThinkingComesFirstAsReasoningText(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		s := NewStream(Translation{}, "resp_1")
		var events []Event
		for _, chunk := range []string{
			`{"choices":[{"delta":{"` + field + `":"Think "}}]}`,
			`{"choices":[{"delta":{"` + field + `":"twice."}}]}`,
			`{"choices":[{"delta":{"content":"Answer."}}]}`,
			`[DONE]`,
		} {
			events = append(events, s.Chunk([]byte(chunk))...)
		}
		// Codex drops reasoning text for an item it was not told about, so the reasoning item is added first.
		want := "response.created,response.output_item.added,response.reasoning_text.delta,response.reasoning_text.delta," +
			"response.output_item.added,response.output_text.delta,response.output_item.done,response.output_item.done,response.completed"
		if got := types(events); got != want {
			t.Fatalf("%s:\n got %s\nwant %s", field, got, want)
		}
		var added, delta, text, reasoning, message struct {
			OutputIndex int            `json:"output_index"`
			Item        map[string]any `json:"item"`
		}
		_ = json.Unmarshal(events[1].Data, &added)
		_ = json.Unmarshal(events[2].Data, &delta)
		_ = json.Unmarshal(events[5].Data, &text)
		_ = json.Unmarshal(events[6].Data, &reasoning)
		_ = json.Unmarshal(events[7].Data, &message)
		if added.Item["type"] != "reasoning" || added.Item["id"] != reasoning.Item["id"] {
			t.Errorf("%s: added %v", field, added.Item)
		}
		thought := reasoning.Item["content"].([]any)[0].(map[string]any)["text"]
		if reasoning.Item["type"] != "reasoning" || thought != "Think twice." {
			t.Errorf("%s: %v", field, reasoning.Item)
		}
		// The reasoning and the answer are separate items with their own output_index.
		if added.OutputIndex != 0 || delta.OutputIndex != 0 || reasoning.OutputIndex != 0 || text.OutputIndex != 1 || message.OutputIndex != 1 {
			t.Errorf("%s: indexes added=%d delta=%d done=%d text=%d message=%d", field, added.OutputIndex, delta.OutputIndex, reasoning.OutputIndex, text.OutputIndex, message.OutputIndex)
		}
	}
}

func TestAnErrorInTheStreamFailsTheResponse(t *testing.T) {
	s := NewStream(Translation{}, "resp_1")
	events := s.Chunk([]byte(`{"error":{"message":"provider down"}}`))
	if got := types(events); got != "response.created,response.failed" {
		t.Fatalf("%s", got)
	}
}

// A model that runs out of output tokens stops with finish_reason "length". Reporting that as completed made Codex
// end the turn on a cut-off answer, or on none when the budget went to thinking, without saying why.
func TestAnAnswerCutOffByTheTokenLimitIsIncomplete(t *testing.T) {
	s := NewStream(Translation{}, "resp_1")
	var events []Event
	for _, chunk := range []string{
		`{"choices":[{"delta":{"reasoning":"Thinking at length"},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"content":"The answer is"},"finish_reason":"length"}]}`,
		`[DONE]`,
	} {
		events = append(events, s.Chunk([]byte(chunk))...)
	}
	last := events[len(events)-1]
	if last.Type != "response.incomplete" {
		t.Fatalf("ends with %s: %s", last.Type, types(events))
	}
	var done struct {
		Response map[string]any `json:"response"`
	}
	_ = json.Unmarshal(last.Data, &done)
	details, _ := done.Response["incomplete_details"].(map[string]any)
	if done.Response["status"] != "incomplete" || details["reason"] != "max_output_tokens" {
		t.Errorf("%v", done.Response)
	}
	var message struct {
		Item map[string]any `json:"item"`
	}
	_ = json.Unmarshal(events[len(events)-2].Data, &message)
	if message.Item["type"] != "message" || message.Item["status"] != "incomplete" {
		t.Errorf("the cut-off message: %v", message.Item)
	}
}

func TestAnAnswerThatStopsOnItsOwnIsCompleted(t *testing.T) {
	s := NewStream(Translation{}, "resp_1")
	s.Chunk([]byte(`{"choices":[{"delta":{"content":"Done."},"finish_reason":"stop"}]}`))
	if got := types(s.Chunk([]byte(`[DONE]`))); got != "response.output_item.done,response.completed" {
		t.Fatalf("%s", got)
	}
}

func TestAWholeCompletionCutOffByTheTokenLimitIsIncomplete(t *testing.T) {
	b, e := FromCompletion([]byte(`{"choices":[{"message":{"role":"assistant","content":"The answer is"},"finish_reason":"length"}]}`), Translation{}, "resp_9")
	if e != nil {
		t.Fatal(e)
	}
	var r struct {
		Status  string            `json:"status"`
		Details map[string]string `json:"incomplete_details"`
	}
	_ = json.Unmarshal(b, &r)
	if r.Status != "incomplete" || r.Details["reason"] != "max_output_tokens" {
		t.Fatalf("%s", b)
	}
}

func TestAWholeCompletionBecomesAResponseObject(t *testing.T) {
	b, e := FromCompletion([]byte(`{"id":"x","choices":[{"message":{"role":"assistant","content":"Hello","tool_calls":[{"id":"c1","type":"function","function":{"name":"shell","arguments":"{}"}}]}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`), Translation{}, "resp_9")
	if e != nil {
		t.Fatal(e)
	}
	var r struct {
		ID     string           `json:"id"`
		Status string           `json:"status"`
		Output []map[string]any `json:"output"`
		Usage  map[string]int64 `json:"usage"`
	}
	_ = json.Unmarshal(b, &r)
	if r.ID != "resp_9" || r.Status != "completed" || len(r.Output) != 2 || r.Output[1]["type"] != "function_call" || r.Usage["total_tokens"] != 5 {
		t.Fatalf("%s", b)
	}
}

func TestResponsesLiteOffersNativeToolsToChat(t *testing.T) {
	tr, err := ToChat([]byte(`{
		"model":"SRT-Think",
		"input":[
			{"type":"additional_tools","role":"developer","tools":[
				{"type":"namespace","name":"functions","tools":[
					{"type":"function","name":"shell","description":"Old description"},
					{"type":"custom","name":"apply_patch","description":"Apply a patch"}
				]},
				{"type":"namespace","name":"other","tools":[{"type":"function","name":"shell"}]}
			]},
			{"type":"additional_tools","role":"developer","tools":[
				{"type":"namespace","name":"functions","tools":[
					{"type":"function","name":"shell","description":"Run a command"}
				]}
			]},
			{"type":"message","role":"user","content":"fix arithmetic.py"}
		],
		"tool_choice":"auto",
		"stream":true
	}`))
	if err != nil {
		t.Fatal(err)
	}
	tools := tr.Chat.Tools
	if len(tools) != 3 || tools[0].Function.Name != "shell" || tools[0].Function.Description != "Run a command" || tools[1].Function.Name != "apply_patch" || tools[2].Function.Name != "other__shell" {
		t.Fatalf("translated tools: %+v", tools)
	}
	if !tr.Custom["apply_patch"] || string(tools[1].Function.Parameters) != string(customParameters) {
		t.Fatalf("patch tool schema: %s, custom tools: %v", tools[1].Function.Parameters, tr.Custom)
	}
	if len(tr.Chat.Messages) != 1 || tr.Chat.Messages[0].Content.String() != "fix arithmetic.py" {
		t.Fatalf("translated messages: %+v", tr.Chat.Messages)
	}
	body, err := json.Marshal(tr.Chat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Decode(body); err != nil {
		t.Fatalf("gateway rejected translated request: %v", err)
	}
}

// With tool search on, Codex holds the connectors' tools back and offers tool_search instead. The model searches,
// Codex answers with the tools found, and those can be called from then on.
func TestToolSearchFindsConnectorToolsTheModelCanThenCall(t *testing.T) {
	search := `{"type":"tool_search","execution":"client","description":"Search deferred tools.","parameters":{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"number"}},"required":["query"]}}`
	first, err := ToChat([]byte(`{"model":"SRT-Think","tools":[` + search + `],"input":"list my gitea repos","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Chat.Tools) != 1 || first.Chat.Tools[0].Function.Name != "tool_search" || !first.Search {
		t.Fatalf("tool search is offered as a function: %+v", first.Chat.Tools)
	}
	s := NewStream(first, "resp_1")
	var events []Event
	for _, chunk := range []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"s1","function":{"name":"tool_search","arguments":"{\"query\":\"gitea repos\"}"}}]}}]}`,
		`[DONE]`,
	} {
		events = append(events, s.Chunk([]byte(chunk))...)
	}
	var call struct {
		Item map[string]any `json:"item"`
	}
	_ = json.Unmarshal(events[1].Data, &call)
	if call.Item["type"] != "tool_search_call" || call.Item["call_id"] != "s1" || call.Item["execution"] != "client" ||
		call.Item["arguments"].(map[string]any)["query"] != "gitea repos" {
		t.Fatalf("the search comes back as a tool_search_call: %v", call.Item)
	}

	// The next request carries the search and what it found.
	next, err := ToChat([]byte(`{"model":"SRT-Think","tools":[` + search + `],"input":[
		{"type":"message","role":"user","content":"list my gitea repos"},
		{"type":"tool_search_call","call_id":"s1","status":"completed","execution":"client","arguments":{"query":"gitea repos"}},
		{"type":"tool_search_output","call_id":"s1","status":"completed","execution":"client","tools":[
			{"type":"namespace","name":"mcp__ant_queen__","description":"Company connectors","tools":[
				{"type":"function","name":"gitea__repo_read","description":"Read repositories\nwith many methods","parameters":{"type":"object","properties":{}}}
			]}
		]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tool := range next.Chat.Tools {
		names = append(names, tool.Function.Name)
	}
	if strings.Join(names, ",") != "mcp__ant_queen__gitea__repo_read,tool_search" {
		t.Fatalf("the found tool is offered: %v", names)
	}
	msgs := next.Chat.Messages
	if len(msgs) != 3 || msgs[1].ToolCalls[0].Function.Name != "tool_search" || msgs[1].ToolCalls[0].Function.Arguments != `{"query":"gitea repos"}` {
		t.Fatalf("the search is in the history as a call: %+v", msgs)
	}
	if got := msgs[2].Content.String(); msgs[2].ToolCallID != "s1" || !strings.Contains(got, "mcp__ant_queen__gitea__repo_read: Read repositories") {
		t.Errorf("the model is told what was found: %q", got)
	}
	body, _ := json.Marshal(next.Chat)
	if _, err := provider.Decode(body); err != nil {
		t.Fatalf("gateway rejected translated request: %v", err)
	}
}

// Codex offers each MCP server's tools (the company's connectors) in a namespace of their own and expects a call to
// name the tool and its namespace. A chat model sees one function per tool, named the way Codex joins them.
func TestMCPToolsInANamespaceReachTheModelAndComeBackNamed(t *testing.T) {
	tr, err := ToChat([]byte(`{
		"model":"SRT-Think",
		"tools":[
			{"type":"function","name":"exec_command","parameters":{"type":"object","properties":{}}},
			{"type":"namespace","name":"mcp__ant_queen__","description":"Company connectors","tools":[
				{"type":"function","name":"gitea__list_my_repos","description":"List repositories","parameters":{"type":"object","properties":{"page":{"type":"integer"}}}}
			]}
		],
		"input":[
			{"type":"message","role":"user","content":"list my repos"},
			{"type":"function_call","name":"gitea__list_my_repos","namespace":"mcp__ant_queen__","arguments":"{}","call_id":"c1"},
			{"type":"function_call_output","call_id":"c1","output":"[]"}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	const qualified = "mcp__ant_queen__gitea__list_my_repos"
	tools := tr.Chat.Tools
	if len(tools) != 2 || tools[0].Function.Name != "exec_command" || tools[1].Function.Name != qualified || tools[1].Function.Description != "List repositories" {
		t.Fatalf("translated tools: %+v", tools)
	}
	if got := tr.Chat.Messages[1].ToolCalls[0].Function.Name; got != qualified {
		t.Errorf("an earlier call goes back to the model under the same name: %s", got)
	}
	body, _ := json.Marshal(tr.Chat)
	if _, err := provider.Decode(body); err != nil {
		t.Fatalf("gateway rejected translated request: %v", err)
	}

	s := NewStream(tr, "resp_1")
	var events []Event
	for _, chunk := range []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","function":{"name":"` + qualified + `","arguments":"{\"page\":1}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c3","function":{"name":"exec_command","arguments":"{}"}}]}}]}`,
		`[DONE]`,
	} {
		events = append(events, s.Chunk([]byte(chunk))...)
	}
	var mcp, exec struct {
		Item map[string]any `json:"item"`
	}
	_ = json.Unmarshal(events[1].Data, &mcp)
	_ = json.Unmarshal(events[2].Data, &exec)
	if mcp.Item["name"] != "gitea__list_my_repos" || mcp.Item["namespace"] != "mcp__ant_queen__" || mcp.Item["arguments"] != `{"page":1}` {
		t.Errorf("the connector call comes back as Codex named it: %v", mcp.Item)
	}
	if _, has := exec.Item["namespace"]; has || exec.Item["name"] != "exec_command" {
		t.Errorf("a top-level tool has no namespace: %v", exec.Item)
	}
}

func TestNamespacedToolAliasesPreserveCollidingTools(t *testing.T) {
	raw := []byte(`{
		"model":"test",
		"input":[
			{"type":"message","role":"user","content":"Find it"},
			{"type":"tool_search_call","call_id":"search","arguments":{"query":"lookup"}},
			{"type":"tool_search_output","call_id":"search","tools":[
				{"type":"namespace","name":"mcp__test","tools":[
					{"type":"function","name":"lookup"},
					{"type":"function","name":"_lookup"}
				]}
			]},
			{"type":"function_call","call_id":"lookup","namespace":"mcp__test","name":"_lookup","arguments":"{}"}
		],
		"tools":[{"type":"function","name":"mcp__test__lookup_2"}]
	}`)
	tr, err := ToChat(raw)
	if err != nil {
		t.Fatal(err)
	}
	const plain = "mcp__test__lookup"
	const escaped = "mcp__test__lookup_3"
	if len(tr.Chat.Tools) != 3 || tr.Namespaced[plain] != (ToolRef{Namespace: "mcp__test", Name: "lookup"}) ||
		tr.Namespaced[escaped] != (ToolRef{Namespace: "mcp__test", Name: "_lookup"}) {
		t.Fatalf("tools and reverse routing: %+v %+v", tr.Chat.Tools, tr.Namespaced)
	}
	messages := tr.Chat.Messages
	if len(messages) != 4 || messages[3].ToolCalls[0].Function.Name != escaped ||
		!strings.Contains(messages[2].Content.Text, escaped) {
		t.Fatalf("tool aliases in history: %+v", messages)
	}
}
