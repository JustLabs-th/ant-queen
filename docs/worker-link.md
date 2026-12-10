# The worker link: how ant-drones reaches an ant-worker through ant-queen

Status: **draft for discussion**, nothing built. Terms: **ant-drones** is the GUI, **ant-worker** is the
engine (`ant-engine`) running on an edge machine, **ant-queen** is this gateway.

```
ant-drones  ⇄  ant-queen  ⇄  ant-worker
 a person       relays and      runs the agent, tools and
 (Keycloak)     decides         files on the edge machine
                    ▲
                    └── ant-worker's model calls come back here too
```

`ant-engine/PROTOCOL.md` says *what* is spoken: requests, notifications, questions. This page decides *how it
travels*: who connects to whom, how each side proves who it is, how messages are framed and resumed, and
what queen records. It does not repeat `worker-roles.md`, which decides what a person may make a worker do;
the two meet at the session grant (section 4).

## 1. What we are deciding, and my proposal

| # | Question | Proposal |
|---|---|---|
| 1 | Who dials whom? | The worker dials queen and keeps the connection open. Drones also dials queen. Nothing connects in to an edge machine. |
| 2 | Transport | WebSocket over TLS, JSON text frames. One new dependency (`github.com/coder/websocket`). |
| 3 | How does a worker prove itself? | Its own credential from a one-time enrollment, revocable at queen. Never a person's sign-in. |
| 4 | How is a person's work attributed when the worker calls the model? | Queen issues a short-lived signed **session grant** naming the person, the worker and the session; the worker sends it with every model call. |
| 5 | Who may drive which worker? | Default deny. An Owner grants a person or IdP group the right to drive a worker or a label of workers; one label (chosen by an Owner) may be open to everyone new by default. What they may then ask is their *user role* (or one attached to the grant) ∩ the machine's *agent role*, and a new person starts on the default user role (`worker-roles.md`). |
| 6 | Where does chat history live? | On the edge machine (the engine's session files). Queen keeps metadata and an audit trail, and the model traffic it already captures under the existing capture settings. |
| 7 | Messages missed on reconnect | Every frame in a session has a sequence number; queen keeps a bounded replay buffer; either side resumes from the last number it saw. |
| 8 | One controller or many? | One controller per session, any number of read-only watchers later. Only the controller can answer questions. |
| 9 | A controller disappears during a turn | The turn keeps running. A question waits 10 minutes for a person, then counts as "no". Never auto-approved. |
| 10 | Protocol version | An integer in the first frame each way; the lower of the two is used and each side states the oldest it still speaks. |

Each is argued below; the ones I am least sure of are 5, 6 and 8.

## 2. The parties and what each can prove

| Party | Identity | Proof |
|---|---|---|
| A person at ant-drones | Their Keycloak identity, as today (`users`, `(issuer, subject)`) | Bearer token on the control connection |
| An ant-worker | A worker id (`wk_…`) and a label | A worker credential sent in the first frame |
| A session | Person + worker + thread | A grant signed by queen |
| Queen | A signing key (Ed25519, `kid`) | The grant's signature; the worker holds only the public key |

A worker never holds a person's token and never learns more about the person than the grant names. A
person's token never leaves drones and queen.

## 3. Transport

Two endpoints, both over HTTPS (plain `http` only to localhost in development, as connectors already allow):

| Endpoint | Who connects | Authenticates with |
|---|---|---|
| `GET /v1/link/worker` (upgrade to WebSocket) | ant-worker | The worker credential, in the first frame (never in the URL) |
| `GET /v1/link/control?worker=<id>` (upgrade) | ant-drones | The person's bearer token, like `/v1/mcp` |
| `POST /v1/link/enroll` | ant-worker, once | A single-use enrollment token (section 5) |
| `GET /v1/link/workers` | ant-drones | The person's bearer token; answers `{workers: [{id, label, online}]}`, the workers they may drive |

Why WebSocket and not server-sent events plus POST: the flow is conversational in both directions and
interleaved (a turn streams out while the person answers a question), one connection keeps ordering and
makes liveness visible. The cost is a dependency and a proxy setting (`Upgrade`/`Connection` headers and a
long read timeout on `/v1/link/*` in the nginx in front of queen). SSE plus POST needs neither, and is the
fallback if the proxy cannot be changed.

Queen is a relay. It authorises, records and forwards; it does not interpret chat. It reads only the frame
header, never the body, except where it must (a grant request, a question to time out).

## 4. Frames

Every message is one JSON object in a text frame, at most 1 MiB (an image attachment is a data URL inside
`params`, already scaled by the app; larger ones are refused with `too_large`).

```json
{ "v": 1, "t": "request", "s": "ses_7f3", "n": 12, "id": "r41", "body": { "method": "turn/start", "params": {…} } }
```

| Field | Meaning |
|---|---|
| `v` | Protocol version, on every frame |
| `t` | Frame type |
| `s` | Session id (absent on connection-level frames) |
| `n` | Sequence number of this frame within the session and direction, starting at 1 |
| `a` | Highest `n` the sender has received from the other side (piggybacked acknowledgement) |
| `id` | Correlates a `response` to its `request` |
| `body` | The payload for the type |

| `t` | Direction | Body | Maps to |
|---|---|---|---|
| `hello` | either, first | `{role, credential or token, versions, resume?: {s, a}}` | – |
| `welcome` | queen → either | `{version, worker?, session?, grant?, resumeFrom?}` | – |
| `open` | controller → queen → worker | `{cwd?, threadId?}` | Starts a session: the worker calls `Engine::connect` |
| `request` | controller → worker | `{method, params}` | `Engine::request` |
| `response` | worker → controller | `{result}` or `{error}` | its result |
| `event` | worker → controller | `{method, params}` | `EventSink::event` |
| `question` | worker → controller | the JSON-RPC message | `EventSink::approval` |
| `answer` | controller → worker | `{id, decision, answer?}` | `Engine::respond` |
| `grant` | queen → worker | the signed grant (section 6) | refresh, mid-session change |
| `close` | either | `{reason}` | `Engine::disconnect` |
| `ping` / `pong` | either | – | liveness every 20 s, dead after 60 s |
| `error` | any | `{code, message}` | `unauthorized`, `forbidden`, `no_such_worker`, `worker_offline`, `too_large`, `version`, `rate_limited` |

The body of `request`, `response`, `event`, `question` and `answer` is exactly what `PROTOCOL.md` already
defines; nothing in the engine changes shape. The worker is an adapter between those frames and the engine's
`request`/`respond` calls and its `EventSink`.

### Sequence numbers and resuming

Within a session each side numbers its own frames. A side acknowledges by putting the highest number it has
received in `a` on whatever it sends next. Queen keeps, per session and direction, the last 2,000 frames or
10 minutes, whichever is smaller. After a dropped connection a side sends `hello` with `resume: {s, a}`; the
peer replays everything after `a`. If `a` is older than the buffer, queen answers `welcome` with `resumeFrom`
set to the first frame it still has, and the controller reloads the chat with `thread/resume`, which returns
the complete history (the one thing a half-streamed answer cannot be rebuilt from). This is what fixes
"delta-only answers lose text when a window reconnects".

Requests are idempotent by `id`: a replayed `request` the worker already answered is answered again from its
memory of the last 100 ids, not run twice.

### Versions

`hello` carries `versions: {min, max}`. The relay picks the highest in both ranges, or sends `error{version}`
and closes. `PROTOCOL.md` gets a version number and a changelog; adding a request or a field is not a new
version, removing or reshaping one is.

## 5. Enrolling a worker

1. An Owner or Admin creates an enrollment in the Admin UI (**Workers → Add**): a label, an agent role
   (the ceiling, from `worker-roles.md`) and an expiry (default 24 h). Queen shows a token once; it stores only its
   hash.
2. On the edge machine: `ant-worker enroll --server https://queen… --token …`. The worker generates a random
   32-byte secret, sends `POST /v1/link/enroll` with the token and the SHA-256 of the secret, and receives its
   worker id and queen's public key set. It stores the secret and the id with file permissions for its own
   user only (no OS keychain is assumed on a server).
3. From then on the worker's `hello` carries `{id, secret}`. Queen compares a hash in constant time. The
   enrollment token is spent.
4. Rotation: the worker can request a new secret over its live link; the old one stays valid for 10 minutes.
5. Revocation: an Admin revokes the worker (sets `revoked_at`); queen closes its link at once, and every
   grant it holds expires within minutes.

A stolen secret lets someone pretend to be that worker, but not to drive it (that needs a person), and it
shows in the audit trail (`last_seen`, source address). Binding the secret to the machine with mTLS or a
hardware key is a later hardening.

## 6. The session grant

The point of the grant is that a worker's model calls are made *for a person* without the worker ever holding
the person's token.

```
controller opens a session ─► queen checks the person may drive this worker, resolves
the person's user role ∩ the worker's agent role (see worker-roles.md), signs a grant, and sends it to the worker
```

```json
{ "kid": "k1", "iss": "ant-queen", "sub": "<person subject>", "worker": "wk_01", "session": "ses_7f3",
  "iat": 1790000000, "exp": 1790000900,
  "permissions": { …the effective permission document from worker-roles.md… } }
```

Signed with Ed25519. The worker verifies it, applies `permissions` to its tools, rules and skills, and sends
its model requests to `/v1/chat/completions` with `Authorization: Bearer <worker secret>` and
`X-Ant-Grant: <grant>`. Queen accepts the pair only if both are valid and the worker is the one the grant
names; it then runs the request **as the person**: their inference policy, rate limit, budget, model
allow-list and request log, with the worker recorded as the client. The same applies to `/v1/mcp` and the
company connectors.

**Today (before grants):** queen already resolves the person's Codex policy capped by the worker's agent role
(`docs/codex-policy.md`, section 8) and sends it, unsigned, as `codex` in the `open` frame; ant-worker applies it to
the session's Codex and refuses a session without one. When the person's policy changes, queen ends their sessions
on that worker at its next access recheck, with the reason. A grant will carry the same policy, signed.

The grant lasts 15 minutes and is renewed over the link (`grant` frame) while the session is open and the
person is still allowed. Closing the session, revoking the worker or the person, or changing a role takes
effect when the current grant expires, or at once if queen pushes a `grant` with the new document or a
`close`.

## 7. Who may drive which worker

Default deny. A new table binds *subjects* (a person, an IdP group by name as `policies.name` already does,
or a service client) to *workers* (one, or every worker with a label) with the action `drive`:

```sql
CREATE TABLE worker_access (
  kind    text NOT NULL CHECK (kind IN ('group', 'user', 'client')),
  subject text NOT NULL,           -- IdP group name | users.id | "client:<azp>"
  worker  text,                    -- a worker id, or NULL when `label` is set
  label   text,                    -- every worker enrolled under this label
  role    text,                    -- optional user role to use on these workers (see below)
  PRIMARY KEY (kind, subject, coalesce(worker, ''), coalesce(label, ''))
);
-- settings: default_drive_label (a workers.label everyone may drive; unset means none)
```

`drive` only opens the door. What the person can then make the worker do is the intersection from
`worker-roles.md`: their user role ∩ the worker's agent role. A grant may name a `role`: then that user
role is used on these workers **instead of** the person's general user roles (A is an `analyst` everywhere
but may drive `build-server` as a `deployer`). Naming none means their general user roles apply. Only an
Owner can attach a role to a grant. Owners and Admins do not get access implicitly:
they must be granted like anyone, so reading the Admin UI is never the same as being able to run commands on
a machine. Every open, refusal and close is audited with the person, the worker and the role versions.

**New people.** A person who signs in for the first time gets the default user role
(`worker-roles.md`, "The default user role") but, by default, no access to any worker. An Owner may set one
setting, `default_drive_label`: every worker enrolled under that label can then be driven by everyone, with
whatever the person's user role and the machine's agent role allow. It is meant for a shared, locked-down
machine (agent role `locked` or a read-only one), not for build servers. Unset, nobody new can drive anything until an
Owner grants it. Changing or clearing the label takes effect for sessions opened afterwards; a session
already open keeps running until its grant expires, then ends.

Access is granted by kind, as roles are: to a person (`users.id`), to an IdP group, or to a service client.
Only an Owner adds access; an Admin may remove it.

## 8. Where things live

| Thing | Where | Why |
|---|---|---|
| Chat history (the engine's session files, checkpoints for rewind, lessons, skills) | On the edge machine | The files the agent works on are there; moving history to queen would copy file contents into a database |
| Who ran what, where, when, with which role version; tool-call counts and outcomes; approvals and refusals | Queen (`audit_events`, plus a `link_sessions` table) | It is the accountable record |
| What the model saw and said | Queen, as today: the worker's calls go through `/v1/chat/completions`, so capture settings, encryption and retention already apply | One place, one policy |
| Tool arguments and results (file contents, command output) | The edge machine; queen sees them only inside model prompts | Same reason as history |
| Notifications and questions in flight | Queen, in the bounded replay buffer in memory only | They are not stored |

Consequence to decide on: someone with edit rights on an edge machine can read its chat history, and queen
cannot show a transcript of a session whose model traffic was not captured. If a company needs full tool
output retained centrally, that is a *worker capture* setting added later, sealed like connector payloads.

## 9. Delivery rules

- **Order**: frames of a session are delivered in order, each direction.
- **A controller drops during a turn**: the turn runs to its end. The worker keeps the questions it has
  asked open for 10 minutes; a controller that returns in time sees them again (they are in the replay
  buffer and in `Engine::pending`); after that each counts as "no" and the turn continues without the action.
- **The worker drops**: the controller gets `error{worker_offline}` for its next request and an `event`
  `worker/offline`; the worker reconnects with exponential backoff (1 s up to 60 s). A turn in flight on a
  worker that lost its link keeps running; its events fill the buffer until it is full, then the oldest are
  dropped and a resume reloads the chat.
- **Two controllers**: the second `open` for a session is refused with `forbidden` unless the first has
  closed or has been silent for the dead-after timeout. Read-only watchers (receive events and cannot
  request or answer) are a later addition and use the same frames with `role: "watcher"`.
- **Limits**: 16 sessions per worker, 100 requests per minute per session, 1 MiB per frame, replay buffer
  as above, and the existing per-person model limits apply to the model calls.

## 10. Threats

| Threat | Mitigation |
|---|---|
| Someone stands up a fake queen and asks a worker to connect | The worker pins queen's TLS name from enrollment and verifies the grant's signature with the key it received then |
| Stolen worker secret | Revocation; rotation; audit shows the source address and time; the secret alone cannot drive anything |
| A person tries to drive a worker they were not given | `worker_access` checked at `open` and again on every `request` (cached for seconds) |
| A person asks for more than their role allows | Refused at queen (`forbidden`) *and* enforced at the worker from the grant, so a bug on one side is not enough |
| Replay of an old `answer` to approve something now | `id` of a question is single-use and bound to the session; unknown or answered ids are refused |
| A modified worker ignores its grant | Not preventable from queen. Queen still enforces models, budgets and connectors, and the audit shows what it was asked; see `worker-roles.md` for what is and is not a boundary |
| Queen is down | Workers keep retrying; running turns lose their model calls and fail; nothing runs without queen |
| Oversized or flooding frames | Frame size and rate limits close the link with `rate_limited` |

## 11. What changes where

**ant-queen** (this repo)
- `internal/link/`: the relay (registry of live workers, sessions, replay buffers, grant signing).
- Routes `/v1/link/worker`, `/v1/link/control`, `/v1/link/enroll`; a grant check in `Chat` and `MCP` next to
  the existing key and bearer checks.
- Migrations: `workers`, `worker_enrollments`, `worker_access`, `link_sessions`, the signing key.
- Admin API and UI: Workers (list, enroll, revoke, rotate, last seen), access grants, and the audit events.
- Config: `link:` section (public URL for workers, signing key, limits).

**ant-engine / ant-worker**: a version number in `PROTOCOL.md` and in `Engine::connect`'s answer; an
`ant-worker` binary that enrolls, dials, adapts frames to the engine and renews the grant; a `Backend`
whose client sends `X-Ant-Grant`. The engine itself gains nothing but the version.

**ant-drones**: a transport that speaks frames to `/v1/link/control` instead of Tauri commands, and a
worker picker. The page keeps using the same requests.

## 12. Slices, in order

1. **Spec** (this document) agreed, `PROTOCOL.md` gets its version number.
2. **Queen relay with no roles yet**: enroll, link, forward frames, access table, audit; a tiny fake worker
   in the tests that echoes.
3. **ant-worker**: enroll and dial, drive the real engine with a test backend; end to end against slice 2.
4. **Grants and roles** (`worker-roles.md`), model calls attributed to the person.
5. **Drones remote mode**.
6. **Company skills**, live permission updates, watchers.

## 13. Open questions for you

1. **Who may drive** (section 7): is "default deny, granted per person, IdP group or service client, Admins
   included, only an Owner adds" right, or should an Owner be able to reach any worker for support?
   *New in this revision:* new people start on the default user role with no access to any worker, except
   a label an Owner opens to everyone (`default_drive_label`). Is one open label enough, or do you want
   the default access tied to a group instead?
2. **History at the edge** (section 8): is it acceptable that queen cannot show a transcript when model
   capture is off, or do you need tool output kept centrally from the start?
3. **Two people on one worker** (section 9): one controller at a time is simplest; is "a second person may
   take over only after the first closes" enough for your use?
4. **Transport** (section 3), **parked**: can the proxy in front of queen pass WebSocket upgrades on
   `/v1/link/*`? Not checked yet; it does not block the design. If it turns out it cannot, the SSE plus POST
   variant is the fallback and only section 3 changes. (Related: WebSocket trouble on Coolify is being
   looked at separately; it is a different deployment from queen's.)
5. **Offline workers**: should a request for an offline worker queue (up to some minutes) or fail at once?
   I propose fail at once; queued commands that run later, unattended, are a separate decision.
6. **Scheduled tasks** (they live in the engine now): may a task run on a worker with nobody connected? That
   needs an *unattended* grant tied to the person who created the task. I would leave it out of the first
   version and keep scheduled tasks firing only while a controller is connected.
