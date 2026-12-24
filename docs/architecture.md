# Architecture

This is a modular Go service with a separate archive worker and a Next.js administrative UI. The HTTP routing layer uses chi and standard `http.Handler` middleware. PostgreSQL is authoritative for credentials, sessions, catalog, budgets, request state, encrypted capture events and audits. Redis supplies distributed RPM and concurrent-request admission. No queue broker is needed in Phase 1.

```mermaid
flowchart LR
  Client --> Gateway[Go / net/http + chi]
  Browser --> Gateway
  Gateway --> UI[Next.js Admin]
  Gateway <--> IdP[Optional OIDC]
  Gateway --> Providers[OpenAI-compatible / Anthropic]
  Gateway --> PostgreSQL
  Gateway --> Redis
  PostgreSQL --> Worker
  Worker --> Archive[Filesystem / S3]
```

## Repository boundaries

- `cmd/gateway`, `cmd/worker`, `cmd/migrate`: executable entry points.
- `internal/transport/http`: routes, admin handlers, authorization composition and UI reverse proxy.
- `internal/gateway`: inference orchestration, admission, retries and durable HTTP/SSE forwarding.
- `internal/provider`: strict compatible request types, provider request/response conversion and SSE parsing.
- `internal/identity`: optional OIDC, local sessions, roles and browser mutation protection.
- `internal/quota`: atomic Redis Lua admission with expiring concurrent-request leases.
- `internal/store`: PostgreSQL persistence, transactional budget settlement and capture transactions; `dbgen` contains sqlc output for the catalog. Multi-step lifecycle/budget transactions use pgx directly.
- `internal/capture`: AES-256-GCM encryption and filesystem/S3 archive adapters.
- `internal/app`: runtime wiring and archive/recovery/retention worker.
- `internal/telemetry`: optional OTLP tracing. Inference metrics are registered per server instance.
- `web`: Next.js UI; the Go server owns authentication and all permissions.

Small responsibilities are colocated in these modules rather than creating an empty package per feature. Database access remains parameterized and behind the store except for administrative reporting queries.

## Identity

The same domain serves `/admin`, `/admin/api`, `/auth` and `/v1`. Next.js only renders UI; the browser calls Go directly through that origin. Only internal services access the web container directly.

`auth.mode=disabled` creates an in-memory anonymous administrator principal, with no database account/session. `oidc` requires an issuer/client and verifies issuer, audience, expiration, state, nonce and PKCE. Accounts are identified by `(issuer, subject)` rather than email. Existing account permissions are read for each request, so revocation does not wait for session expiry.

Viewer can read catalog, overview and request metadata. Reading payload requires its own permission. Key/config/user/audit administration requires Admin. Mutations require `X-Gateway-Admin: 1`; an Origin header, when present, must match the configured public origin. No cross-origin browser API access is enabled.

API key authentication is independent of SSO. Credentials use random tokens and only their SHA-256 hashes and display prefixes are retained. A rotation invalidates the previous token immediately. Request ownership follows the key's optional user owner; anonymous keys have no owner account.

Human bearer-token users (including Ant Enterprise device sign-in) are provisioned in the same `users` table as browser sign-ins when their verified token first reaches the gateway, even if no inference policy matches yet. They appear in People without visiting the Admin login callback. Service-client tokens do not create People entries. Both paths share `(issuer, subject)` identity and permission synchronization. Existing SSO accounting key IDs remain unchanged, and the user's existing key is linked to its persisted owner on the next policy-authorized request; historical requests are not backfilled.

## Providers

Providers come from two sources, merged at request time:

- **Operator config** (`providers:` in YAML, secrets from the environment). These win over a UI provider with the same name and are read-only in the UI.
- **Admin UI** (`providers` table). Only an Owner may create, change or delete them (`PUT`/`DELETE /admin/api/providers/{name}`). The API key is sealed with AES-256-GCM under the gateway encryption key, with `provider:<name>` as associated data, so a sealed key cannot be moved to another provider row. It is decrypted only when a request is sent upstream and is never returned by the admin API, which reports only whether a key is saved. Saving without a key keeps the existing one. A provider still referenced by a model alias cannot be deleted.

Model aliases and their limits/prices live in PostgreSQL; YAML `models:` only seeds missing aliases, and both `providers:` and `models:` may be empty when everything is managed in the UI. A provider that cannot be resolved or decrypted fails the request with 503 `provider_unavailable`.

## Connectors

Connectors let Ant Code use tools from external systems through the gateway, while their credentials stay on the gateway. The only kind is `remote_mcp`: an MCP server reached over streamable HTTP.

**Storage and administration.** Table `connectors` (name, kind, url, enabled, sealed credential, timestamps; sqlc queries in `db/queries/connectors.sql`). Names follow the provider rule without `.` or `__` (`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`, no `__`, not ending in `_`) because they prefix tool names. The credential is sealed with AES-256-GCM under the gateway encryption key with `connector:<name>` as associated data, is never returned by any API (only `credential_configured`), and is kept when a save omits it; an empty string removes it. `GET /admin/api/connectors` is open to every signed-in role; `PUT`/`DELETE /admin/api/connectors/{name}` need an Owner and `X-Gateway-Admin: 1`, and are audited (`connector.put` records whether the credential was set, kept or removed, never its value). A connector still granted by a policy or a live API key cannot be deleted (409).

**Who may use which.** `policies.allowed_connectors` and `api_keys.allowed_connectors` (both default empty, so the migration grants nothing). Policies merge connectors as a union, like models, and an SSO identity's accounting key carries the merged list. API keys have no UI for connectors yet, so in practice connectors are used with SSO tokens.

**Shared or per-user sign-in.** A connector's `auth` is `shared` (default: the stored credential is sent as `Authorization: Bearer`, or as is in `auth_header` when one is set, such as Homarr's `ApiKey` or `X-API-Key`, for everyone granted the connector, who therefore all act as that one account; header names the gateway or HTTP set themselves, such as `Host`, `Cookie`, `Mcp-Session-Id` or `Proxy-*`, are refused) or `per_user` (each person connects their own account, and calls run with that person's permissions at the service). A `per_user` connector names an OAuth 2.0 / OpenID Connect issuer (`oauth_issuer`, whose `/.well-known/openid-configuration` is read and whose token and userinfo endpoints pass the network policy below), a client ID, optional scopes, and the client secret as its credential (empty for a public client). The provider's application must use the redirect URI `<public_url>/connectors/oauth/callback`. Connecting needs no gateway browser session: `/v1/mcp` and `GET /v1/connectors` hand a person a connect link (`/connectors/connect?t=…`, sealed, naming that person and the connector, valid 15 minutes), which starts an authorization code flow with PKCE and a single-use state (10 minutes; only the state's hash is stored, and the PKCE verifier is sealed with the gateway key and bound to its state, so it cannot be read from the database or moved to another row). The callback exchanges the code, reads userinfo, and saves the tokens only if the account's e-mail address equals the person's gateway identity (case-insensitive), so a forwarded link cannot attach someone else's account; openid and email are always added to the scopes for this. Tokens are sealed per person and connector (`connector-token:<connector>:<user id>`) in `connector_tokens`, refreshed a minute before expiry under a row lock (one refresh for concurrent calls, rotated refresh tokens kept), and removed when the provider refuses the refresh token or the connector answers 401, when the person disconnects (`DELETE /v1/connectors/{name}/connection`; the grant at the provider stays until revoked there), when the connector is deleted, or when an Owner changes its mode, issuer or client ID. Until a person connects, `tools/list` offers them a single tool `<connector>__connect_account` that returns their link (also listed in `result._meta["ant-queen/needs_connection"]`), so the model can ask them to connect without any client support, and their calls to the connector's tools return the link as a tool error. `per_user` connectors need a person: keys without an owner (service tokens, anonymous API keys) do not see them. Tool lists are still cached per connector, on the assumption that the tools are the same for everyone and the service enforces each person's permissions per call.

**Network policy (SSRF).** Connector URLs must be `https` (plain `http` only to localhost with `connectors.allow_insecure_localhost`, for development) and carry no credentials or fragment. Loopback, link-local (including the `169.254.169.254` metadata address), multicast, unspecified, private (RFC 1918, `fc00::/7`), shared (`100.64.0.0/10`) and special-purpose addresses (reserved, benchmarking, documentation, Teredo, the Azure metadata address `168.63.129.16`) are refused unless their range is listed in `connectors.allowed_cidrs`. An IPv6 address that only wraps an IPv4 one (NAT64 `64:ff9b::/96`, 6to4 `2002::/16`) is judged by the IPv4 address inside it. An `allowed_cidrs` entry may not cover this machine, link-local space or a cloud metadata address (so `0.0.0.0/0`, `127.0.0.0/8`, `169.254.0.0/16` and the like are rejected at startup, and ignored if they arrive any other way): list a narrower range. The check runs when the URL is saved and again on the resolved address of every connection (dialer control), so DNS rebinding is caught; redirects are not followed and no HTTP proxy is used. Model providers are not subject to this policy.

**`POST /v1/mcp`.** A stateless MCP server answering each JSON-RPC request with `application/json` (no SSE stream, no `Mcp-Session-Id`; `GET` and `DELETE` return 405). It authenticates exactly like `/v1/chat/completions` (gateway API key or SSO access token, through the same key lookup and policies) and supports `initialize`, `ping`, `tools/list` and `tools/call`; notifications get 202. `tools/list` asks every enabled connector the caller may use, in parallel, and names each tool `<connector>__<tool>` with characters outside `[A-Za-z0-9_-]` replaced by `_`. A connector that fails or exceeds `connectors.timeout` is left out and named in `result._meta["ant-queen/unavailable"]`; the others still answer. Tool lists are cached per connector for 60 seconds and refreshed when the connector changes. `tools/call` checks grant, enabled state and company deny rules before anything reaches the connector, counts against the caller's RPM and concurrency (not the budget), opens a short MCP session with the connector (initialize, call, DELETE) and returns its result unchanged. Refusals are JSON-RPC errors (`-32602`, with one message for missing, disabled and ungranted connectors); a connector that is down, too slow or answers with a JSON-RPC error comes back as a tool result with `isError: true`. Upstream responses, JSON or SSE, are capped at `connectors.max_response_bytes`.

**Company deny rules.** `client.deny_rules` entries of the form `mcp(<pattern>)` apply on the gateway with Ant Code's matching: `*` denies every tool, `rag` a whole connector, `rag__search` one tool. Denied tools are left out of `tools/list` and refused by `tools/call`.

**Logging.** Each `tools/list` and `tools/call` is a request record (`operation` `mcp.tools_list` or `mcp.tools_call`; for calls, `provider` is the connector and `model` the exposed tool name) with the caller's key and owner, state, status, `error_code` (`connector_not_allowed`, `denied_by_policy`, `unknown_tool`, `rate_limit`, `connector_failed`, `tool_error`, `connector_unavailable`, `connector_not_connected`, `connector_unauthorized`) and timing. Arguments and results are not kept unless an Owner turns on **Capture connector payloads** (setting `connector_capture`, off by default); then the call's JSON-RPC request and the connector's result are captured like inference payloads, sealed when capture encryption is on. Analytics count `chat.completion` only, so connector calls do not change the Overview.

**Audit of personal connections.** Linking, refusing and ending a `per_user` connection are written to the audit log with the person (`users.id`) as actor: `connector.connect` (target `<connector> account="<provider account>"`), `connector.connect_refused` (the account's e-mail did not match; target `<connector> reason=email_mismatch account="..."`), `connector.disconnect` (the person disconnected) and `connector.connection_ended` (the provider refused the refresh token and the gateway dropped the connection). A connection that cannot be recorded is not kept: the token is removed and the person sees an error, as with a sign-in. Disconnecting only removes access, so it is not undone when the audit log is unavailable. Neither tokens, client secrets nor e-mail addresses are written. A connection dropped because a connector answered 401 on a call is not yet audited.

**Built-in e-mail tool.** With an `email:` section in the configuration (`internal/mailer`), `/v1/mcp` offers one more tool, `email__send` (`to`, `subject`, `body`), from a built-in connector named `email`. It is granted like any connector, by listing `email` in a policy's or key's connectors (the Admin UI shows it on Policies), and the Owner cannot create a stored connector with that name. Without the section the tool is not offered and calls fail like those to a missing connector. The mail goes out from one sender fixed by the operator; every recipient must be in `allowed_domains`, at most `max_recipients` of them (default 5), the subject is one line and the body plain text up to 64 KiB, and the call takes no other argument (no sender, Cc, Bcc or headers). A refusal by this policy comes back as a tool error that says why, so the model can correct the message; a transport failure says only that the mail could not be sent. SMTP is the main transport (STARTTLS by default, certificate always checked, no password over an unencrypted connection); the company's HTTP mail API is the alternative. The call is rate limited like any connector call and recorded as a request (`operation` `mcp.tools_call`, `model` `email__send`, `error_code` `mail_refused` or `mail_failed`); the log line for a sent mail keeps the number of recipients and their domains, not the addresses, and the message is captured only when **Capture connector payloads** is on.

## Worker link

`internal/link` relays between ant-drones and an ant-worker (Codex on an edge machine). The design is in `docs/worker-link.md`; this is what is built. It forwards frames and records sessions; it does not look inside what is forwarded.

- **Endpoints**, none behind the browser session middleware because each authenticates in its own handler: `POST /v1/link/enroll`, `GET /v1/link/worker` and `GET /v1/link/control?worker=<id>` (both upgrade to WebSocket, via `github.com/coder/websocket`, and need no `write` timeout on the server). They exist whenever there is a database.
- **Workers** (`workers`, `worker_enrollments`). An Owner creates an enrollment (`POST /admin/api/workers/enrollments`, label and optional lifetime, default 24 hours); the token is shown once and only its hash is stored. The worker makes its own secret, sends the token and the SHA-256 of the secret to `/v1/link/enroll`, and receives its id (`wk_…`); queen never sees the secret. Each connection starts with a `hello` carrying the id and secret, compared by hash in constant time. A rotated secret keeps the old one valid for 10 minutes (`RotateWorkerSecret`, not yet reachable from the worker). Revoking (`POST /admin/api/workers/{id}/revoke`) refuses the worker from then on and drops its connection and sessions at once. A worker refuses a connection that carries an `Origin` header: it is a program, not a page.
- **Who may drive** (`worker_access`). Default deny. A grant names a person (`users.id`), an IdP group or a service client, and one worker or a label (every worker enrolled under it), and may carry a user role for later use. A person's grant beats a group's, and a grant that names a role beats one that does not. The setting `default_drive_label` opens one label to every identified caller. Only an Owner adds a grant; an Admin may remove one. The check runs before the control connection upgrades (403, audited as `link.refused`) and again at most every 5 seconds on that connection, ending the person's sessions on the worker when access was withdrawn.
- **Control connection.** The person authenticates with the same bearer token as `/v1/mcp`, resolved by `identity.Auth.BearerPrincipal` (no inference policy is needed to drive a worker). Only OIDC mode has bearer principals, so in the other modes the control endpoint answers 401.
- **Frames and sessions.** A frame is `{v, t, s, n, a, id, body}` with types `hello`, `welcome`, `open`, `request`, `response`, `event`, `question`, `answer`, `close`, `ping`, `pong`, `error`, at most 1 MiB. `open` makes a session (at most 16 per worker; the worker is sent `open` with the person's id and e-mail, their Codex policy and a session token) and queen answers with the session id. Inside a session each side numbers its own frames from 1 and acknowledges the other's in `a`; a gap closes the connection, a repeat is ignored. Queen keeps the frames not yet acknowledged, at most 2,000 or 10 minutes per direction, so either side can reconnect with `hello.resume` and receive what it missed; if frames were already dropped the welcome says `lost` and the controller reloads the chat. A session survives the controller or the worker being away for 10 minutes. A controller may send at most 100 requests a minute per session. A connection that cannot keep up with its send queue (512 frames) is closed rather than waited for. Pings go every 20 seconds and a connection silent for 60 seconds is dead.
- **Records.** `link_sessions` holds each session's worker, person (when they have a row in `users`), start and end, why it ended and how many frames went each way. `audit_events` gets `worker.enrollment_create`, `worker.enroll`, `worker.revoke`, `worker.access_grant`, `worker.access_revoke`, `link.open`, `link.close` and `link.refused`, and `settings.default_drive_label`. `worker.instructions` records an edit of what a worker is for. What the agent does inside a session is not recorded here; its model calls are, through `/v1/responses` with the session token, and each carries the worker (`requests.worker_id`).
- **Session policy and token.** At `open` queen resolves the session's Codex policy (the person's, capped by the worker's agent role, with the worker's own instructions last) and issues a `ws_` token, kept in memory as a hash and valid until the session ends. The gateway accepts it on `/v1/responses`, `/v1/models` and `/v1/mcp` and runs the call on the person's key. A change to the policy ends the person's sessions on that worker (`docs/worker-link.md`, section 6).
- **Not built yet:** worker-initiated secret rotation, a protocol version beyond 1, and any metric.

## Request lifecycle and capture guarantees

1. Read a bounded request body, resolve key/model metadata, and commit the client request capture.
2. Validate the supported request contract, model allowlist and provider configuration.
3. Acquire Redis RPM/concurrency admission, then reserve estimated monthly budget in PostgreSQL.
4. Create an attempt and persist its transformed upstream request before sending it.
5. Capture safe upstream response metadata, raw response bytes or SSE frames, then capture the transformed client payload before writing it to the client.
6. Complete the attempt, settle the reservation and write terminal request state in a transaction. With `experimental_deferred_settlement`, a non-streamed answer is instead closed in the commit that keeps it, and its reservation is settled in the background (`internal/store/settlement.go`).

Event IDs preserve order, and attempt IDs distinguish retries. `payload_base64` is the authoritative lossless payload representation in the Admin API; `payload_text` is a convenience UTF-8 rendering. Nonstream response chunks can be concatenated in event order to reconstruct upstream bodies. SSE frames are preserved separately.

By default, events are encrypted with AES-256-GCM, fresh nonces and request ID as authenticated associated data. An Owner can turn this off for new requests with the `capture_encryption` setting (`GET`/`PUT /admin/api/settings`, table `settings`); each change is audited. The mode is fixed per request when its row is inserted (`requests.encrypted`, read from the setting inside the same INSERT), so a request that streams while the setting changes is captured consistently, and payload reads always use the mode the request was written with. Provider API keys and the OIDC login-state cookie are always sealed, whatever the setting. Metadata used for filtering remains queryable. Only selected response headers are captured; credentials/cookies are excluded. Full request/response bodies are retained as submitted, including any sensitive content supplied within messages.

Durability means a database commit occurs before the corresponding client payload is forwarded. It does not prove that the remote client received or acknowledged those bytes. A sudden crash after a commit can leave a captured event that was never delivered. Upstream bytes not yet received/committed at a crash cannot be reconstructed. Database durability also depends on PostgreSQL/WAL configuration and storage reliability.

If initial capture fails, upstream is not called. A capture failure during a response stops forwarding; the stream closes without a success marker and terminal state is `incomplete` when finalization succeeds. If finalization fails, worker recovery marks the stale request `interrupted`. The rejection describing a logging outage itself cannot be guaranteed durable while the log store is unavailable.

The default request cap is 2 MiB. Responses are bounded to 32 MiB per attempt and individual SSE frames to 4 MiB. Oversized requests capture only the admitted prefix and return 413. Oversized responses retain the captured prefix and are incomplete. Unknown/unsupported API fields return errors. The system does not silently truncate a successful result.

## Budget and usage

All monetary amounts in PostgreSQL are integer micro-USD. Rates are operator-configured USD per million tokens; costs are estimates, not provider invoices. Actual account discounts, taxes, provider-specific reasoning/cache pricing and tool charges are not modeled separately. Anthropic cache-read/cache-creation tokens are included in total input and conservatively priced at the configured regular input rate.

Admission reserves:

`(configured input token bound × input rate + max output tokens × output rate) × maximum attempts`

The key row and monthly period aggregate are locked transactionally. Simultaneous requests cannot independently reserve the same remaining budget. Periods are UTC calendar months, and settlement uses the original reservation period even across a month boundary. Budget 0 means unlimited monetary allowance, with usage still tracked. Zero-priced models cannot be used by budget-limited keys.

Admission refuses a request whose estimated input tokens exceed the model's `max_input_tokens` (`input_limit`). The estimate counts decoded message text, tool calls and tool definitions, ASCII at three characters per token and every other character as one token, so it errs high; it is not a provider tokenizer, and the provider still refuses prompts that exceed its real context. The configured input reservation bound must reflect the selected provider/model. A provider reporting usage beyond the bound can exceed the estimated reservation, so this is not an invoice-grade hard spend cap.

Successful reported usage settles estimated costs and releases unused reservation. Interrupted/unknown usage conservatively consumes the reservation; retrying an upstream 5xx also retains an uncertainty estimate for that attempt. This prevents disconnects from silently freeing potentially charged spend, but can overestimate costs. Settlement is idempotent. Provider invoice reconciliation/manual balance correction is future work.

RPM uses a fixed 60-second window from the first admitted request. Concurrency uses expiring Redis sorted-set leases. Leases outlive the configured request deadline and are removed on normal completion; crashes eventually expire them. Redis unavailability fails admission closed.

## Retry and streaming

Only explicit HTTP 429/502/503/504 responses are retried, at most twice when configured (default once). Each attempt is captured separately. Transport errors are not automatically replayed because upstream acceptance can be ambiguous. Retry delay is bounded linear backoff; adaptive Retry-After handling and circuit breakers are future work.

There is no cross-model fallback. No retry occurs after streaming begins. The upstream request inherits the client context and a total request deadline. Response-header timeout and per-write deadlines are separate. The whole streaming endpoint has no global short WriteTimeout. SSE success requires a terminal provider event; EOF alone is incomplete.

## Archive and retention

The worker locks one completed request with `FOR UPDATE SKIP LOCKED`, writes a deterministic archive object, then records its location and removes staging events within the database transaction. Archive objects contain event metadata plus payloads exactly as stored: sealed for an encrypted request (`<id>.json.enc`), plain for one captured with encryption off (`<id>.json`). Upload failure keeps the journal intact. Multiple workers can safely claim different rows. A crash after upload but before commit causes an overwrite/retry with the same object key.

Local files are written via fsync + atomic rename; gateway/worker must share the same directory. S3 buckets are provisioned outside this application. Read-after-archive uses a consistent database snapshot to avoid an empty-read race.

Requests without activity for longer than the maximum request timeout plus 60 seconds are finalized as interrupted. Worker expiry removes archive objects before deleting request records. External deletion is not a distributed transaction; concurrent reads at the retention boundary can return unavailable, and externally managed bucket lifecycle/versioning should follow the intended retention policy.

Retention deletes request records, attempts, captures and request ledger rows; aggregate monthly spend remains. The overview summarizes retained request records, so it is an operational dashboard rather than a billing statement. Audit retention and encryption key rotation/re-encryption are not automated in Phase 1.

## Deployment and observability

Compose provides PostgreSQL, Redis, a single migration job, gateway, worker, and web. Gateway/web run as non-root. A one-shot archive-volume initializer sets permissions on the dedicated named volume. The default gateway port binds to loopback; production TLS/origin/network settings are operator configuration.

`/readyz` checks PostgreSQL and Redis, not the IdP or archive backend. Archive storage outages may accumulate a PostgreSQL capture backlog. Metrics cover outcomes, total latency and time to first streamed write (which can be a role/metadata event, not necessarily a text token). OTLP adds HTTP server/upstream spans without prompt/response content. Operational HTTP logs use route patterns and never query strings or credentials.

## Workspace analytics, inspector and playground

`GET /admin/api/analytics?range=24h|7d|30d&model=&key_id=` produces a consistent PostgreSQL snapshot of inference traffic: request/error counts, retained tokens/estimated spend, median/P95 lifecycle latency, average streaming first-output time, zero-filled time buckets and breakdowns by model and up to 100 keys. The persisted operation separates chat completions from model-list traffic, including rejected inference without a provider. Latency samples stay null for buckets with no finished requests. The range is rolling; labels render in the browser's timezone.

`first_output_at` is recorded after the gateway's first successful streamed write containing text or a tool call. Role-only and usage chunks do not count. Like capture timestamps, a successful write does not prove remote delivery; the Playground separately measures browser-observed first output. Historical requests have no invented first-output values. Overall latency includes finalization and capture overhead. Inspector waterfall rows are derived from attempt timestamps and optional captured-header events, so intervals can overlap and captured-header timing includes local capture work.

The Inspector uses a native modal dialog, explicit payload loading with existing authorization/audit, structured conversation reconstruction and raw events. Metadata refreshes while a request is running. Live history uses non-overlapping three-second polling; it can be paused and does not replace the durable capture path.

Playground calls the same `/v1/chat/completions` route with a user-supplied gateway key. It never impersonates inference with an Admin session, stores keys in component memory only, and does not copy credentials into cURL examples. Replay only creates a local editable draft; a new request is sent only after Run. Streaming cancellation propagates to the server, and incomplete streams retain the partial answer and display an error. Tools are inspected rather than automatically executed.
