# `/v1/responses`: the Responses API for Codex

Codex (the OpenAI coding agent) speaks only OpenAI's Responses API: `wire_api = "chat"` is refused as "no
longer supported" (`codex-rs/model-provider-info/src/lib.rs`). Queen's providers (vLLM, DeepSeek) speak chat
completions. `POST /v1/responses` lets Codex use queen without either side changing.

## How it works

The request is translated into chat completions and handed to the `Chat` handler, so the key, the person's
policy, rate limits, budget and capture apply exactly as they do to `/v1/chat/completions`. The answer is
translated back on the way out.

| Responses API | Chat completions |
|---|---|
| `instructions` and leading `developer`/`system` messages | one `system` message at the start (Qwen's template takes a system message only there) |
| a later `developer` message | a `user` message |
| `message` (user, assistant) | the same role; images as data URLs |
| `function_call` items in a row, with the assistant text before them | one `assistant` message with `tool_calls` |
| `function_call_output`, `custom_tool_call_output` | `tool` messages |
| `custom` tool (free text, like `apply_patch`) | a function with one string parameter `input`; the call comes back as `custom_tool_call` |
| `tool_search` (Codex runs it and holds connector tools back until found) | a function `tool_search`; the call comes back as `tool_search_call`, and the tools in a later `tool_search_output` are offered from then on, with a `tool` message naming them |
| a tool in a `namespace` (each MCP server's tools, the company's connectors) | a function named `<namespace>__<tool>`, as Codex joins them; the call comes back with `name` and `namespace` apart. Codex's own `functions` namespace keeps bare names |
| `reasoning` items Codex sends back | dropped: a chat model does not take its earlier thinking as input |
| `web_search` and other hosted tools | not offered |

Stream events: `response.created`; `response.output_item.added` and then `response.reasoning_text.delta` for the
model's thinking (vLLM's `reasoning_content` or `reasoning`; Codex drops reasoning text for an item it was not told
about); `response.output_item.added` and `response.output_text.delta` for the answer; `response.output_item.done`
for the reasoning, the message and each tool call, each item with its own `output_index` in the order it started;
`response.completed` with usage, or `response.failed` on an error chunk. These are the events Codex reads
(`codex-rs/codex-api/src/sse/responses.rs`). A request without `stream` gets one response object.

Code: `internal/responses` (the translation, pure, unit tests), `internal/gateway/responses.go` (the handler),
`tests/integration/responses_test.go` (through the real gateway).

## Using it from Codex

```toml
model = "SRT-Think"
model_provider = "queen"

[model_providers.queen]
name = "ant-queen"
base_url = "https://ant-queen.example/v1"
env_key = "QUEEN_KEY"      # an API key from the Admin UI
wire_api = "responses"
```

## Limits

- Codex itself has not been run against a real model through it yet: how well the model calls Codex's tools
  (`apply_patch` through the function form above, `shell`) is the open question.
- No `previous_response_id`: Codex sends `store: false` and the whole history, so it does not need one.
- vLLM has its own `/v1/responses`. Passing requests straight to it would keep the model's native tool handling,
  but capture and billing would then read a second wire format; this translation keeps one.
