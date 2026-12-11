# The worker link: how ant-drones reaches an ant-worker through ant-queen

Status: **built** (2026-12-10). Terms: **ant-drones** is the GUI, **ant-worker** runs Codex on an edge machine,
**ant-queen** is this gateway. The first draft of this page planned an engine of our own and signed session grants;
both were dropped when Codex became the only engine (`codex-policy.md`, `worker-codex.md`). This page now says what
is built; `architecture.md` ("Worker link") lists the details and limits.

```
ant-drones  ⇄  ant-queen  ⇄  ant-worker ── one Codex app-server per session
 a person       relays and      on the edge machine
 (SSO)          decides              │
                    ▲                │
                    └────────────────┘  the session's model and connector calls, as the person
```

Codex's app-server protocol says *what* is spoken: requests, notifications, server requests. This page says *how
it travels*: who connects to whom, how each side proves who it is, how frames are numbered and resumed, under which
policy a session runs and whose name its model calls carry. What a person may make a worker do is
`codex-policy.md` (section 8) and `worker-roles.md`.

## 1. Decisions

| # | Question | Decision |
|---|---|---|
| 1 | Who dials whom? | The worker dials queen and stays connected. Drones dials queen too. Nothing connects in to an edge machine. |
| 2 | Transport | WebSocket over TLS, JSON text frames (`github.com/coder/websocket`). |
| 3 | How does a worker prove itself? | Its own credential from a one-time enrollment, revocable at queen. Never a person's sign-in. |
| 4 | Under which policy does a session run? | The person's Codex policy capped by the worker's agent role, plus the worker's own instructions, sent in `open` (section 6). |
| 5 | Whose name do the session's model calls carry? | The person's: queen issues a session token at `open`, valid while the session is open; Codex uses queen as its provider with it (section 6). |
| 6 | Who may drive which worker? | Default deny; access granted to a person, an IdP group or a service client, for one worker or a label (section 7). |
| 7 | Where does chat history live? | On the edge machine, in the person's Codex home. Queen keeps session metadata, the audit trail and the model traffic it captures under the capture settings. |
| 8 | Frames missed on reconnect | Numbered per session and direction; queen keeps a bounded replay buffer; either side resumes from the last number it saw. |
| 9 | One controller or many? | One controller per session. Only it answers Codex's questions. |
| 10 | Protocol version | `{min, max}` in each `hello`; the highest common version is used. Only version 1 exists. |

## 2. The parties and what each can prove

| Party | Identity | Proof |
|---|---|---|
| A person at ant-drones | Their SSO identity (`users`, `(issuer, subject)`), or a service client | Bearer token on the control connection, as for `/v1/mcp` |
| An ant-worker | A worker id (`wk_…`) and a label | Its id and secret in the first frame, compared by hash |
| A session's Codex | The person who opened the session, on that worker | The session token (`ws_…`), held by queen as a hash only |

A worker never holds a person's sign-in token, and a person's token never leaves Drones and queen. The session token
is the person's only for that session on that worker, and dies with the session.

## 3. Transport

| Endpoint | Who connects | Authenticates with |
|---|---|---|
| `GET /v1/link/worker` (upgrade to WebSocket) | ant-worker | The worker credential, in the first frame (never in the URL) |
| `GET /v1/link/control?worker=<id>` (upgrade) | ant-drones | The person's bearer token |
| `POST /v1/link/enroll` | ant-worker, once | A single-use enrollment token (section 5) |
| `GET /v1/link/workers` | ant-drones | The person's bearer token; the workers they may drive and whether each is online |
| `/v1/responses`, `/v1/models`, `/v1/mcp` | A session's Codex | The session token (section 6) |

WebSocket rather than server-sent events plus POST: the flow goes both ways and interleaves (a turn streams out while
the person answers a question), and one connection keeps order and shows liveness. The proxy in front of queen must
pass `Upgrade`/`Connection` on `/v1/link/*` and allow a long read timeout.

Queen is a relay. It authorises, records and forwards; it reads the frame header, not the body, except for `open`.

## 4. Frames

Every message is one JSON object in a text frame, at most 1 MiB.

```json
{ "v": 1, "t": "request", "s": "ses_7f3", "n": 12, "id": "r41", "body": { "method": "turn/start", "params": {…} } }
```

| Field | Meaning |
|---|---|
| `v` | Protocol version, on every frame |
| `t` | Frame type |
| `s` | Session id (absent on connection-level frames) |
| `n` | Sequence number of this frame within the session and direction, from 1 |
| `a` | Highest `n` the sender has received from the other side (piggybacked acknowledgement) |
| `id` | Correlates a `response` with its `request` |
| `body` | The payload for the type |

| `t` | Direction | Body |
|---|---|---|
| `hello` | either, first | `{versions, resume?}`; a worker adds `{id, secret}` |
| `welcome` | queen → either | the version, the worker or the sessions resumed, and what was `lost` |
| `open` | controller → queen → worker | queen adds `person`, `codex` (the policy) and `token`; the worker starts the session's Codex and answers with what its `initialize` returned |
| `request` / `response` | controller ⇄ worker | a Codex app-server request and its result or error |
| `event` | worker → controller | a Codex notification, or `worker/offline` from queen |
| `question` / `answer` | worker ⇄ controller | a Codex server request waiting on the person (an approval, a question) and the person's answer |
| `close` | either | `{reason}` |
| `ping` / `pong` | either | liveness every 20 s, dead after 60 s |
| `error` | any | `{code, message}`: `unauthorized`, `forbidden`, `no_such_worker`, `worker_offline`, `too_large`, `version`, `rate_limited`, … |

The bodies of `request`, `response`, `event` and `question` are Codex's own messages; the worker adapts frames to
its app-server over stdio. A Codex server request no person can answer is refused by the worker, never answered
for the person.

### Sequence numbers and resuming

Within a session each side numbers its own frames and acknowledges the other's in `a`. Queen keeps, per session and
direction, the frames not yet acknowledged, at most 2,000 or 10 minutes. A side that reconnects sends `hello` with
`resume` and receives what it missed; if frames were already dropped the welcome says `lost` and the controller
reloads the chat with `thread/resume`. A session survives the controller or the worker being away for 10 minutes.

### Versions

`hello` carries `versions: {min, max}`; the relay picks the highest in both ranges, or sends `error{version}` and
closes. Adding a frame type or a field is not a new version; removing or reshaping one is.

## 5. Enrolling a worker

1. An Owner creates an enrollment on the Workers page: a label and a lifetime (default 24 h). Queen shows the token
   once and stores only its hash.
2. On the edge machine: `ant-worker enroll --server https://queen… --token …` (`--server` may be left out where IT
   deployed `queen.toml`, `codex-deployment.md`). The worker makes a random secret,
   sends the token and the secret's SHA-256 to `POST /v1/link/enroll`, and receives its worker id. It keeps the
   secret and id in `worker.json` in its home; queen never sees the secret.
3. `ant-worker run` connects with `{id, secret}` in its `hello` and reconnects with backoff (1 s up to 60 s).
4. Revoking the worker refuses it from then on and drops its connection and sessions at once.
5. Moving queen: where the machine has a `queen.toml`, the worker reaches queen at its address instead of the
   enrolled one, with the same id and secret; no new enrollment.

A stolen secret lets someone pretend to be that worker, but not drive it (that needs a person), and shows in the
audit trail (last seen, source address). Binding the secret to the machine (mTLS, a hardware key) is later.

## 6. The session: its policy and its token

At `open`, after checking the person may drive the worker, queen resolves the session's Codex policy
(`store.WorkerCodexPolicyFor`): the person's own policy (what Drones gets on their computer, or the role named on
their worker access) capped by the worker's agent role, a worker without one being locked, and the worker's own
instructions last (`worker-codex.md`, section 4). A person queen has no policy for cannot open a session.

Queen also issues a **session token**: `ws_` and 256 random bits, kept in memory as a hash with the person, the
worker and the session. The worker receives `{person, codex, token}` and starts the session's Codex
(`ant-worker` `launch`):

- in the person's own Codex home (`people/<hash>`), with the policy's command rules;
- in the worker's own folder (`--folder`, default `work` in the worker's home), which a thread works in when the
  person names no folder on that machine;
- with the policy applied by `ant_codex::policy`, as in Drones: config overrides at launch, the machine's own
  requirements checked first, the sandbox, approvals and instructions set on every thread;
- with queen as its model provider and its connectors as an MCP server (`ant_codex::provider::queen`), the token in
  `ANT_SESSION_TOKEN`, which commands Codex runs do not see;
- with the person's models (`/v1/models` with the token) as its catalog.

The gateway accepts the token on `/v1/responses`, `/v1/models` and `/v1/mcp` and runs the call on the person's own
key: their models, rate limit, budget and connectors. The request log records the worker (`requests.worker_id`).
The worker has no provider of its own; a `config.toml` on the machine is not used.

**When things change.** A session's Codex is started under its policy, so the policy does not change inside a
session. When the person's policy changes (an Owner publishes, their roles or the worker's agent role change, an
Admin edits the worker's instructions) or their access is withdrawn, queen ends their sessions on that worker with
the reason, at once for admin changes and at the person's next request otherwise (at most every 5 seconds); they
open the worker again. The token is revoked before either side hears that the session ended. A queen restart ends
every session and every token.

The policy is not signed: the worker trusts it because it comes over its own authenticated link to queen.

## 7. Who may drive which worker

Default deny. `worker_access` grants a person (`users.id`), an IdP group or a service client the right to drive one
worker or every worker under a label. A person's grant beats a group's, and a grant that names a role beats one that
does not. A role named on a grant replaces the person's own roles on those workers for the Codex policy. Owners and
Admins get no access implicitly: reading the Admin UI is never the same as running commands on a machine. Only an
Owner adds access; an Admin may remove it.

`default_drive_label` opens one label to every identified caller, meant for a shared, locked-down machine. Access
is checked before the control connection upgrades and again at most every 5 seconds; withdrawn access ends the
person's sessions on that worker. Every open, refusal and close is audited.

## 8. Where things live

| Thing | Where |
|---|---|
| Chat history and Codex's state | On the edge machine, in the person's Codex home |
| Who opened which session on which worker, when and why it ended | Queen: `link_sessions` and `audit_events` |
| What the model saw and said | Queen, as for any call: the session's Codex calls `/v1/responses`, so capture, encryption and retention apply, with the worker on the request |
| Command output and file contents | On the edge machine; queen sees them only inside model prompts |
| Frames in flight | Queen's replay buffer, in memory only |

## 9. Delivery rules

- Frames of a session arrive in order, each direction.
- A controller that drops leaves the turn running; it reconnects within the resume window and sees what it missed.
- A worker that drops: the controller gets `worker/offline` and `error{worker_offline}` for its requests; the worker
  reconnects with backoff, and a worker that restarted ends the sessions it no longer has.
- Limits: 16 sessions per worker, 100 requests per minute per session, 1 MiB per frame, a send queue of 512 frames,
  and the person's own model limits on the model calls.

## 10. Threats

| Threat | Mitigation |
|---|---|
| Stolen worker secret | Revocation; audit shows source address and time; the secret alone cannot drive anything |
| Stolen session token | Valid only while its session is open, only for that person's own models and connectors, only in queen's memory as a hash; excluded from commands Codex runs |
| A person drives a worker they were not given | `worker_access` checked at connect, at `open` and every 5 seconds |
| A person asks for more than their policy allows | Codex runs under the resolved policy from launch; overrides from the window are removed and each thread is checked when it opens |
| A modified worker ignores its policy | Not preventable from queen. Queen still enforces models, budgets and connectors on the token, and the audit shows the sessions |
| Queen is down | Workers keep retrying; running turns lose their model calls; nothing runs without queen |
| Oversized or flooding frames | Frame size and rate limits close the link |

## 11. Not built yet

- Worker-initiated secret rotation (`RotateWorkerSecret` exists, nothing calls it).
- Read-only watchers of a session.
- Scheduled work on a worker with nobody connected: it would need a token not tied to an open session.
- Binding a worker's secret to the machine.
