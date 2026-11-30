# Worker roles: who may make an ant-worker do what

Status: design, not built. Terms: **ant-drones** is the GUI, **ant-worker** is the engine (`ant-engine`
on `ant-core`) installed on an edge machine, **ant-queen** is this gateway.

```
ant-drones  ⇄  ant-queen  ⇄  ant-worker
(a person)      (decides,      (runs tools on the
                 records)       edge machine)
```

A worker runs `shell`, reads and writes files and calls connectors on a machine the person is not
sitting at. ant-queen therefore decides what a given person may make a given worker do, and the worker
refuses anything outside that. This page designs the decision.

## What exists today

| Piece | Where | Limit for this purpose |
|---|---|---|
| `policies` (name = IdP group or `client:<azp>`): models, rpm, concurrency, budget, connectors | `00004_policies.sql`, merged across every policy a caller matches | Nothing about tools or skills on a machine |
| `ClientSettings`: `deny_rules`, `default_mode`, `max_mode`, `max_steps`, `instructions` | `GET /v1/client-config` | One setting for everybody; the app applies it itself ("not a security boundary") |
| User roles `owner` / `admin` / `viewer`, `can_read_payload` | `users`, `00012_role_grants.sql` | Roles for the Admin UI, not for what an agent may do |
| Connector grants | policy / key `connectors` | Enforced at the gateway, so a real boundary, but only for connector tools |
| Permission rules and modes in ant-core | `Rule` (`read(**)`, `shell(cargo *)`, `write(*.lock)`), `PermissionMode` (plan, default, accept-edits, auto), hard prompts for secrets, writes outside the workspace and `.git`, destructive commands | Already the right vocabulary; only the source of the rules is missing |

## The model

Two things meet, and the effective permission is their **intersection**:

1. **The machine's ceiling** (a *worker profile*): what anyone at all may do on this machine. A build
   server allows `shell` in `/srv/build`; a front-desk PC allows only reading documents.
2. **The person's grant** (a *worker role*): what this person may ask for, wherever they are.

Effective permission = ceiling ∩ grant. Deny wins over allow, allow lists intersect, modes take the more
restrictive, numbers take the smaller. Neither side can widen the other. ant-core's hard prompts stay on
top of everything: a role can say "no prompt" for a command, never for a secret file or a write into `.git`.

### A role (and a profile) says

| Field | Meaning | Example |
|---|---|---|
| `tools.allow` / `tools.deny` | Tool names, globs allowed (`mcp__ant-queen__*`) | allow `read_file`, `grep`, `glob`; deny `shell` |
| `rules.deny` / `rules.allow` | ant-core `Rule` strings | deny `write(**/.env)`, allow `shell(cargo test*)` |
| `paths` | Folders the agent may work in (a profile) or ask for (a role) | `/srv/build`, `D:\Reports` |
| `network.hosts` | Hosts `web_fetch` may reach; empty means none | `docs.internal.example` |
| `skills.allow` | Skill names or globs the model may load; `create_skill` is separate | `report-*`, `incident-runbook` |
| `skills.create` | May the agent write new skills on the machine (off unless set) | false |
| `mode.default` / `mode.max` | Start and most permissive permission mode | `default` / `accept-edits` |
| `approval.always_ask` | Tools that need a person's yes every time, whatever the mode | `shell`, `xlsx_edit` |
| `limits` | `max_steps`, shell timeout, file size | 50 steps |
| `instructions` | Added to the system prompt | "Never touch production data" |

Connector tools (`mcp__ant-queen__*`) are also filtered here, but the gateway's own check on `/v1/mcp`
stays the real boundary for them.

### Who gets which role

- **Person → role** by IdP group, exactly like `policies.name`: a group name maps to one or more roles; a
  person who matches several gets the union of their grants (the union is taken *within the grant side*,
  then intersected with the ceiling). No match means the person may chat with no worker, or only read.
- **Worker → profile** by what the worker enrolled as: a label set when it was registered (`build`,
  `frontdesk`) or a group of machines. A worker with no profile gets the built-in `locked` profile
  (read-only, no shell, no network), so a new machine is safe before anyone configures it.
- **Per-session narrowing**: a person may start a session with less than their grant (plan mode, fewer
  tools). Never more.

The existing `ClientSettings` becomes the **baseline role** every person has, so nothing changes for
chat-only use, and its `deny_rules` keep applying to everyone on top of their role.

## How it is enforced

```
person asks → queen: resolve person roles ∩ worker profile → effective permission (versioned, signed)
            → worker: verify signature, build tools / skills / rules from it, then run
```

| Where | Enforces | Strength |
|---|---|---|
| ant-queen, on the command channel | Who may address which worker at all; rejects `turn/start` outside the person's grant; connector calls | A real boundary |
| ant-worker, building the agent | Only allowed tools are registered (the model never sees the others); `Rule`s and the mode go into the permission policy; only allowed skills load; paths and hosts checked per call | Enforced by company-installed software on a company machine; **not** a boundary against someone who replaces the worker binary |
| ant-queen, audit | Every command, approval, tool call and refusal is recorded with person, worker, role version | Detects, does not prevent |

The effective permission travels with the session as a document:

```json
{ "version": 17, "issuedAt": "...", "expiresAt": "...", "person": "sub", "worker": "wk_01",
  "tools": ["read_file","grep","glob"], "rules": {"deny": ["write(**/.env)"], "allow": []},
  "paths": ["/srv/build"], "networkHosts": [], "skills": ["report-*"], "createSkills": false,
  "mode": {"default": "default", "max": "default"}, "alwaysAsk": ["shell"],
  "limits": {"maxSteps": 50}, "instructions": "..." }
```

signed with a queen key (Ed25519; the worker holds only the public key). The worker accepts nothing
unsigned, expired or for another worker, and re-asks queen at expiry (short, e.g. 15 minutes), so a role
change or a revoked person takes effect without restarting anything. `permissions/updated` pushes a new
document mid-session; closing the channel is the kill switch.

## Skills

Skills are a distribution problem as well as a permission one.

- **Company skills** live in queen (versioned, with an owner and a changelog), are signed, and are sent to
  workers whose effective `skills.allow` matches. A worker caches them and loads only the ones in its
  document. This is how a role can mean "may use the incident runbook".
- **Local skills** (a folder on the machine) load only if the document allows `skills.local`; the default
  is off for profiles marked sensitive.
- `create_skill` is off unless `skills.create` is true, because a skill is prompt text the agent will
  trust later. A created skill stays local and is never promoted to company skills without an admin.

## Storage (sketch)

```sql
CREATE TABLE worker_roles (
  name text PRIMARY KEY, description text NOT NULL DEFAULT '',
  spec jsonb NOT NULL,            -- the fields above
  version integer NOT NULL DEFAULT 1, updated_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE worker_profiles (     -- same shape, the machine's ceiling
  name text PRIMARY KEY, description text NOT NULL DEFAULT '',
  spec jsonb NOT NULL, version integer NOT NULL DEFAULT 1, updated_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE worker_role_bindings (  -- who gets which role
  subject text NOT NULL,            -- IdP group, or "client:<azp>"
  role text NOT NULL REFERENCES worker_roles(name), PRIMARY KEY (subject, role));
CREATE TABLE workers (
  id text PRIMARY KEY, label text NOT NULL, profile text NOT NULL REFERENCES worker_profiles(name),
  credential_hash bytea NOT NULL, enrolled_by uuid REFERENCES users(id),
  last_seen_at timestamptz, revoked_at timestamptz);
CREATE TABLE company_skills (name text, version integer, body text, sha256 bytea, allowed_by text[], PRIMARY KEY (name, version));
```

`spec` is validated in Go the same way `ClientSettings` is today: rules parsed with a Go port of the
`Rule` grammar, tool names checked against the known list, and unknown fields refused.

## Admin UI and API

- **Worker roles** (Owner and Admin): edit a role, see which groups it is bound to, see a *preview*:
  pick a person (or group) and a worker and get the effective document and a plain list ("can read files
  in /srv/build; cannot run commands; skill `report-*`").
- **Workers**: enrolled machines, profile, last seen, revoke. Enrollment uses a one-time token and gives
  the worker its own revocable credential (not a person's sign-in).
- API: `/admin/api/worker-roles`, `/admin/api/worker-profiles`, `/admin/api/worker-role-bindings`,
  `/admin/api/workers`, mutations Owner-only with `X-Gateway-Admin: 1` and audited like connectors.
- Audit events: `worker_role.put`, `worker_profile.put`, `worker.enroll`, `worker.revoke`,
  `worker.command` (person, worker, role versions, outcome), `worker.approval`, `worker.refused`.

## What changes in ant-core / ant-engine

- `EffectivePermission` (serde struct) plus `apply(&mut Agent, &mut ToolRegistry, &mut SkillLibrary)`: the
  one place a document becomes tools, rules, mode and skills.
- `ToolRegistry::retain(names)` and `SkillLibrary::restrict(globs)`; the permission policy gains a path
  allow-list and a host allow-list.
- A `PermissionSource` the engine asks for the document (queen in the worker, a local file in the CLI) and
  signature verification behind a trait, so ant-core does not depend on any crypto crate by default.
- Without a document the CLI behaves as it does today; the worker without one runs the `locked` profile.

## Rollout

1. Document + `EffectivePermission` in ant-core with local-file source; CLI can load one (testable alone).
2. Queen: tables, validation, resolve (roles ∩ profile), preview endpoint, Admin UI; no worker yet.
3. Worker: enrol, fetch and verify the document, apply it; start with one profile (`locked`) and one role.
4. Company skills distribution.
5. Live updates (`permissions/updated`) and expiry/refresh.

## Open questions

- Should one person be able to hold roles for different workers (a role bound to a worker label), or is
  "person role ∩ worker profile" enough? The design assumes enough; bind-by-worker is a later addition.
- Where do approvals go when the person who started a session is offline? Proposed: the turn waits, then
  fails after a timeout; it is never auto-approved.
- Signing key: one per queen with rotation, or per worker? Proposed one per queen, `kid` in the document.
- Do `viewer` admins see worker audit content? Proposed: metadata yes, tool arguments only with
  `can_read_payload`, as for requests today.
