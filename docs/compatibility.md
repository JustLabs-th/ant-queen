# Phase 1 API compatibility

The gateway implements a strict subset of OpenAI Chat Completions. It is not a transparent proxy for every provider feature.

| Capability | OpenAI adapter | Anthropic adapter |
|---|---|---|
| Text messages / system instructions | Yes | Yes; system messages become top-level system text |
| Content parts: `text`, inline `image_url` (data URL) | Forwarded unchanged | Converted to text and base64 image blocks |
| Single nonstream completion | Yes | Converted to Chat Completions response |
| SSE streaming | Yes | Converted to Chat Completions chunks |
| Function tool definitions / assistant calls / tool results | Yes | Converted to tool_use / tool_result |
| Streamed function arguments | Yes | Converted, including empty argument objects |
| max_tokens | Yes, subject to provider/model support | Yes |
| temperature / top_p | Forwarded | Converted; temperature must be <= 1 |
| stop | Forwarded | Converted to stop_sequences |
| tool_choice | Forwarded | auto / none / required / named function |
| response_format (`text`, `json_object`, `json_schema`) | Forwarded unchanged | `text` is a no-op; `json_object` and `json_schema` are refused with `unsupported_request` |
| chat_template_kwargs.enable_thinking | Forwarded; the only template option accepted | Refused with `unsupported_request` |
| stream_options.include_usage | Upstream usage requested for accounting | Usage chunk emitted when requested |
| /v1/models | Lists allowed gateway aliases | Same catalog |

Each `/v1/models` entry also carries gateway extensions that OpenAI clients ignore: `context_window` and `max_output_tokens` always, and `images`, `pdf`, `thinking`, `thinking_budget` and `default_max_tokens` only when the alias states them (Models page, "For Ant Code").

`GET /v1/client-config` (same authentication as `/v1/models`, not captured) returns what an app needs from the company: `default_model` (empty unless the caller may use it), `notice`, `retention_days` and `capture_encryption` so the app can tell people how conversations are kept, and the caller's Drones policy as `codex` (below). `GET /.well-known/ant-queen` (no authentication) gives the issuer, sign-in client and API base.

### The Codex policy (`codex`)

`codex` is the caller's Drones policy in Codex's own terms (`docs/codex-policy.md`, section 4): `version`, `sandbox`, `approvals`, `writable_roots`, `network.enabled`, `commands` (`enabled` and prefix `rules`), `web_search` and `instructions`. It comes from the release an Owner published on Settings → Drones Policy: for a key with no person, the company's; for a person, the company's combined with the roles that give them a tool set; for a person with no such role, the company's locked to reading and talking (read-only, no commands, no network, no web search).

When there is no policy for the caller (nothing published yet, a role that gives tools is not in the release, or two grants conflict), `codex` is absent and `codex_error` says why and what to do. The response is still 200. ant-drones does not start Codex without a policy, and refuses an unknown `version` or field the same way. The company's `deny_rules` are connector rules (`mcp(...)`) that the gateway enforces on `/v1/mcp` and the email tool; they are not sent to apps.

Required fields: `model` (gateway alias), `messages` (nonempty array). Message roles are system, user, assistant or tool. Content is a string, an array of content parts, or null for assistant tool-call messages. Parts may be `text` or `image_url` whose URL is an inline `data:image/{png,jpeg,gif,webp};base64,...` (what Ant Code sends for attached images); remote image URLs are refused so a provider is never asked to fetch a caller-chosen address. Images are accepted in user and tool messages only, and refused with `images_unsupported` for a model whose alias states `images: false`. Each image counts as 1,536 tokens in the input estimate. Tools must be of type function. max_tokens defaults to min(1024, configured model output cap). A larger max_tokens is clamped to the model cap (not rejected) and the response carries `X-Gateway-Max-Tokens-Clamped: <requested>-><applied>`; the captured client request keeps the original value.

Unknown fields, audio or file content parts, remote image URLs, multiple completions, parallel_tool_calls, logprobs, provider-native reasoning/thinking, Responses API, embeddings, native Anthropic Messages endpoints and multimodal endpoints are outside Phase 1. Unknown request fields are rejected, not silently stripped. Unsupported Anthropic response blocks/events terminate conversion and mark the request incomplete.

Tool-call request arguments must be valid JSON strings. Tool-result messages require tool_call_id and content. Streaming tool-call deltas follow OpenAI's indexed concatenation convention.

Client responses use the gateway model alias. Raw upstream payloads remain available in authorized request capture. Stream headers are `text/event-stream`, `Cache-Control: no-store`, `X-Accel-Buffering: no`; infrastructure in front of the gateway must permit streaming. The gateway always asks OpenAI for final streaming usage to support accounting, so OpenAI-compatible clients should tolerate a final usage-only chunk.

Error bodies are `{"error":{"type":"gateway_error","code":"...","message":"..."}}`. Provider error bodies are captured but are not returned verbatim. Admission statuses include 400 invalid/unsupported request, 401 invalid key, 402 budget exceeded, 403 disallowed model, 413 request cap, 429 quota exceeded, 502 provider/response failure and 503 infrastructure unavailable.

Errors after SSE output begins cannot replace the HTTP status. The stream closes, and request state records incomplete/interrupted. Clients must treat missing terminal `[DONE]` as failure.

`/v1/models` and `/v1/chat/completions` bodies are captured; headers are deliberately restricted to safe metadata. Admin operations use a separate audit trail so freshly issued credentials and login cookies are never copied into payload logs.

Live verification requires account-specific provider model IDs/credentials, and OIDC requires an organization-specific issuer/client. The supplied config uses explicit placeholder model IDs with zero example prices rather than assuming access or pricing.
