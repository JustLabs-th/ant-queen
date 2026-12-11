# Workers on Codex: model calls as the person

Status: **built** (slices 1 to 6, 2026-12-11). It replaced the parts of `worker-link.md` that were written for the
engine before Codex (`ant-engine`, `/v1/chat/completions`, an Ed25519 grant). Terms: **ant-drones** is the GUI,
**ant-worker** runs Codex on an edge machine, **ant-queen** is this gateway.

## 1. Where things stand

| Piece | State |
|---|---|
| Enrolling a worker, its credential, revoking it | Built (`worker-link.md`, section 5) |
| The link: worker and Drones dial queen, frames, resume, audit | Built (`internal/link`, `ant-link`) |
| Who may drive which worker (`worker_access`, `default_drive_label`) | Built |
| Drones remote mode (Workers page) | Built |
| One Codex per session, a Codex home per person | Built (`ant-worker` `sessions`, `homes`) |
| The person's Codex policy capped by the agent role, sent in `open`, applied and checked by `ant_codex::policy` | Built (`codex-policy.md`, Step 7) |
| A session ends when its policy changes, at once on an admin change | Built |
| Model calls and connectors for the person | Built (slices 2 and 3). Before: the session's Codex used whatever provider the worker's own `config.toml` named, with that machine's credentials, so the person's models, rate limit, budget and connectors did not apply and the request log named nobody |
| Model catalog | Built (slice 3). Before: the worker did not know which models the person may use |
| What this worker is for | Built (slice 4). Before: instructions came from the company, the person's roles and the worker's agent role, which every worker with that role shares, and nothing said what one machine is there to do |

The first two are what `worker-link.md` called slice 4 ("grants"). The third is new (section 4).

## 2. Proposal in one picture

```
Drones ──open──► queen ──open {person, policy, token}──► ant-worker
                   │                                      │ starts Codex with
                   │                                      │   model_provider = queen, bearer = token
                   │                                      ▼
                   ◄──── /v1/responses, /v1/models, /v1/mcp ── Codex (this session only)
              looks up the token: this session, this person, this worker
              applies the person's policy: models, limits, budget, connectors; logs the worker as the client
```

1. When a person opens a session, queen issues a **session token**: random, opaque, valid only while that session
   is open on that worker.
2. It travels in the `open` frame beside the Codex policy, over the worker's authenticated link.
3. The worker starts the session's Codex with queen as its model provider and the token as the bearer, the way
   ant-drones does today through its bridge (`codex_gateway.rs`), and with the person's model catalog.
4. Queen accepts the token on `/v1/responses`, `/v1/models` and `/v1/mcp`, finds the session behind it, and
   serves the request **as the person**: their inference policy, rate limit, budget, model allow-list, connectors
   and request log, with the worker recorded as the client.
5. When the session ends (closed, the person's access or policy changed, the worker revoked or offline past the
   resume window), the token stops working at once.

## 3. Decisions to make

| # | Question | Proposal | Why |
|---|---|---|---|
| 1 | Signed grant or opaque token? | **Opaque session token** held by queen. No Ed25519 key | Queen is both the issuer and the only checker of model calls, so a signature proves nothing it does not already know. The worker already gets its policy over a TLS link to the queen it enrolled with. And there is no signing key for anyone to generate, store, rotate or leak |
| 2 | How does Codex send it? | **Directly**, as the provider's bearer (`env_key`), with queen as `base_url`. No bridge in the worker | Each session has its own Codex process, so one token per process is enough. A bridge is needed only to renew a short-lived token, and a token that lives as long as the session needs no renewal |
| 3 | How long does a token live? | **As long as the session**, with no fixed expiry. Queen revokes it when the session ends | Queen already ends sessions on every access and policy change (`codex-policy.md`, section 8), so the token follows |
| 4 | Does a call also need the worker's secret? | **No**. The token is bound to the worker it was issued for, and queen refuses it once the session ends | The secret would have to sit in Codex's environment too, which gives nothing a token that dies with the session does not |
| 5 | May a worker keep its own provider (`config.toml`), for example a local model? | **No.** A company worker always goes through queen | Otherwise the person's limits, budget and request log are bypassed, which is the gap this closes |
| 6 | Whose rate limit and budget? | **The person's**, as if they called from Drones. The request log shows the worker as the client | The person decides what the worker does; it is their work |

## 4. Instructions for one worker

An Owner or Admin writes, per worker, what that agent is for: what the machine does, where its projects are, what
to take care with. It is for workers only: ant-drones on a person's computer does not change and never gets this
layer. On a worker, Codex gets it as the last and most specific layer of its instructions:

| Layer | Set where | Shared by |
|---|---|---|
| 1. Base instructions ("You are Ant…") | In the code (`ant_codex::catalog`) | Everyone |
| 2. Company | Drones Policy, company scope | Everyone |
| 3. The person's roles | Drones Policy, each role | People with that role |
| 4. The worker's agent role | Drones Policy, the agent role | Every worker with that role |
| **5. This worker** | **Workers page, on the worker** | **This worker only** |

- Stored on the worker (`workers.instructions`, a new column), at most 20,000 characters, edited on the Workers
  page. Each change is audited.
- Queen appends it to the policy it resolves for a session on that worker (`WorkerCodexPolicyFor`), so it reaches
  the worker in `open` like the rest of the policy, and Codex reads it the way it reads the company's instructions.
  The worker needs no change.
- **Changing it takes effect at once**, with the machinery that already exists: the edit endpoint is wrapped in
  `rechecking`, the policy of every open session on that worker now differs, and those sessions end with the reason
  "your Drones policy changed". The person opens the worker again under the new instructions.
- It is not a permission. It shapes what the agent does, not what it may do; the policy layers above decide that.

## 5. What changes where

**ant-queen**
- `link`: issue a token at `open` (32 random bytes, `ws_` prefix), keep its hash with the session in the hub,
  revoke it when the session ends. A lookup `SessionToken(token) → (person, worker, session)`.
- `gateway`: one more bearer kind beside API keys and SSO tokens. A `ws_` token is looked up in the link hub, and
  the request runs with the person's access. The gateway gets this through a small interface the hub implements,
  so the gateway does not import `link`.
- `/v1/models` for the token answers the person's models, the same list Drones gets.
- The token is in memory only, like the hub's sessions. A queen restart ends every session anyway.

**ant-worker**
- Read the token from `open` and start Codex with:
  - queen as `model_provider` (`base_url` = queen's `/v1`, `wire_api = "responses"`, `env_key` = the token's
    variable),
  - the company's MCP server with the same bearer,
  - `model` and `model_catalog_json` built from the person's `/v1/models`, fetched with the token.
- Keep the token out of commands Codex runs (`shell_environment_policy.exclude`), as Drones does with its key.
- Stop copying `config.toml` from the worker's home. The provider no longer comes from there, which closes the
  known gap in `CLAUDE.md`.

**Shared code**
- The provider settings and the model catalog are what Drones builds in `codex_gateway.rs` (`codex_overrides`) and
  `codex_models.rs` today. They move to `ant-codex`, so Drones and the worker build them once. Per `CLAUDE.md`, this
  is the second frontend that makes that move worth it.

**ant-drones**: nothing. It keeps its own bridge, because its token renews and its Codex outlives any one session.

## 6. Threats

| Threat | Mitigation |
|---|---|
| Someone copies the token off the edge machine | It works only while that session is open, only as that person, and only within their own limits. It dies when the session closes. Anyone who can read the Codex process's environment on the worker can already drive that session's Codex |
| A command Codex runs reads the token | Excluded from the command environment, as Drones does |
| A person's call is attributed to someone else | The token maps to exactly one session, and the session to exactly one person, checked by queen on every call |
| A worker uses another provider to avoid limits | Not preventable on a machine someone else controls. Queen still enforces what goes through it, and the audit shows the worker made no model calls |
| Many queen replicas | The hub is in memory, so the link already assumes one queen instance. Tokens follow the same assumption; spreading them needs a shared store, a later step |

## 7. Slices

1. **Shared provider and catalog** in `ant-codex`. A refactor, with Drones' tests unchanged.
2. **Queen**: session tokens in the hub, the gateway accepting them on `/v1/responses`, `/v1/models` and `/v1/mcp`.
   Integration test: a token works while the session is open and is refused after it closes.
3. **ant-worker**: Codex started on queen with the token and the person's catalog, and no `config.toml` provider.
   The real-worker integration test sends a turn and queen logs it for the person.
4. **Worker instructions** (section 4): the column, the Workers page field, the layer appended in
   `WorkerCodexPolicyFor`, and the edit wrapped in `rechecking`. Test: a worker's instructions reach `open` last,
   and changing them ends its open sessions.
5. **Docs**: `worker-link.md` rewritten for Codex (frames, `open`, tokens instead of grants), `worker-roles.md`
   updated for tool sets as markers.
6. **End to end** on this machine, as for Drones: a person drives a worker, the turn is answered by the mock
   model, queen's request log names the person and the worker, and the worker's instructions are in the thread.

## 8. Left for later

- Read-only watchers of a session.
- Unattended work (scheduled tasks on a worker with nobody connected). That needs a token not tied to an open
  session, so it is a separate decision.
- More than one queen instance (a shared store for the hub and the tokens).

## 9. Records

### Slice 1 (2026-12-10)

`ant_codex::provider::queen` (queen as Codex's model provider and its connectors as an MCP server) and
`ant_codex::catalog` (`ModelInfo`, `queen_catalog`, the base instructions) moved from ant-drones. A refactor: Drones'
tests pass, with the catalog tests moved along.

### Slice 2 (2026-12-10)

- At `open`, the link issues a `ws_` token (256 random bits), sends it to the worker in `open` beside the policy,
  and keeps only its hash with who opened the session and on which worker. It is bound to the session under the
  hub's lock and forgotten in the hub's `Ended` hook, which now runs before either side is sent the close, so the
  token is dead before anyone hears the session ended. An open that fails drops its token.
- The gateway accepts a `ws_` bearer through `SessionKeys`; the router joins the link (who and which worker) with
  identity (`KeyForPrincipal`, split out of `resolveKey`), so the call runs on the person's own key. `Request.By`
  records the key, its owner and the worker; `requests.worker_id` is new (migration 00026).
- Tests: the gateway routes `ws_` tokens and refuses them without the link; the link's token works only while its
  session is open and a failed open leaves none; through the real router, a token lists the person's models,
  the request log names the worker, and after the session closes the token gets 401.

### Slice 3 (2026-12-10)

- ant-worker reads the token from `open` (a session without one does not start) and starts the session's Codex
  through `launch`: the policy's overrides, `ant_codex::provider::queen` at the enrolled server with the token in
  `ANT_SESSION_TOKEN`, the person's models from `/v1/models` as `model_catalog_json` (written to
  `queen-models.json` in their Codex home) and the first of them as `model`, bundled skills off.
- Where Codex's own `models.json` comes from (the open question): `--catalog` / `ANT_CODEX_CATALOG`, by default
  `codex/models.json` in the worker's home, the file `scripts/fetch-codex.ps1` stages for Drones. A worker without
  it starts no session and says where to put it.
- `homes::prepare` no longer copies the worker's `config.toml`: queen is the only provider.
- Tests: the session config (policy kept, provider and MCP on the token, model and catalog), a missing catalog,
  a missing token, the token reaching the start; the real-worker integration test now runs with a fake Codex that
  will not start without a `ws_` token and a `/v1/models` that accepts only the live session's token.

### Slice 4 (2026-12-10)

- `workers.instructions` (migration 00027), at most `store.MaxWorkerInstructions` (20,000) characters, set with
  `PUT /admin/api/workers/{id}/instructions` by an Admin or Owner, audited as `worker.instructions`.
- `store.WorkerCodexPolicy` appends them after the other layers; they change no permission (tested).
  `WorkerCodexPolicyFor` reads the worker again, because the link keeps the row from when the person connected,
  so an edit reaches the next `open` and the recheck. The endpoint is wrapped in `rechecking`: the sessions open
  on that worker end with "your Drones policy changed" and are opened again under the new instructions.
- Admin UI: an Instructions panel on each worker on the Workers page (editable by Admins and Owners), with the
  limit kept in step by hand (`maxInstructions` in `workers.tsx`).
- Tests: the store rule and the limit; through the real router, a session gets the instructions last, an edit
  ends it and the next one gets the new text, too long is 400, an unknown worker 404; a Playwright test of the panel.

### Slice 6 (2026-12-11)

On this machine: queen in docker (`antqueen-e2e`, company SSO, the mock model), a real `ant-worker` enrolled through
the Admin API and running the Codex Drones bundles (0.175), and ant-drones in dev mode, signed in as an Owner who was
granted the worker. The worker had no agent role (locked).

- The person opened the worker from Drones and sent "Say hello". The session's Codex called `/v1/models`, `/v1/mcp`
  and `/v1/responses` with its token; each request is logged with the person as owner and the worker in
  `worker_id`. The mock answered.
- The thread on the worker, in the person's own Codex home (no `config.toml`, the person's `queen-models.json`),
  has the company and role instructions followed by the worker's own as its developer message.
- Editing the worker's instructions on queen ended the open session at once: `link.policy_changed` and
  `link.close` with "your Drones policy changed: open the worker again to work under the new one", and the worker
  stopped that session's Codex.
- Found: a thread opened from Drones has no folder of its own, so it runs in the folder `ant-worker` was started
  from. Fixed since: ant-worker runs each session's Codex in its own folder (`--folder`, default `work` in its
  home), so a thread opened without a folder works there.
- Not checked here: a worker with an agent role that allows writing and commands, and a model that follows the
  instructions (the mock echoes).
