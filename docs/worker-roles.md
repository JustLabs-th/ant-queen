# Roles: what a person may make an agent do

Status: design, not built. Terms: **ant-drones** is the GUI, **ant-worker** is the engine (`ant-engine`
on `ant-core`) installed on an edge machine, **ant-queen** is this gateway. An **agent** is any engine that
runs tools for a person: the one inside ant-drones on their own computer, or an ant-worker on an edge
machine.

```
ant-drones  ⇄  ant-queen  ⇄  ant-worker
(a person)      (decides,      (an agent: runs tools
                 records)       on the edge machine)
```

An agent runs `shell`, reads and writes files and calls connectors, often on a machine the person is not
sitting at. ant-queen therefore decides what a given person may make a given agent do, and the agent
refuses anything outside that. This page designs the decision.

## The idea in one picture

There are two kinds of role, and queen combines them:

| Kind | Attached to | Says | Called before |
|---|---|---|---|
| **user role** | A person (or an IdP group) | What this person may **ask an agent to do** | worker role |
| **agent role** | An agent: one worker, or a label of workers | What this agent **allows anyone to do on it** (its ceiling) | worker profile |

```
queen:  the person's user role  ∩  the agent's agent role   →  one effective permission (signed)
                                                                      │
the agent (wherever it runs):  receives it  →  limits its tools, rules, skills, folders, mode to that
```

Queen does the work; the engine never decides who is allowed what. It receives one document and applies it.

| Situation | Which roles apply |
|---|---|
| A person uses ant-drones on a folder on their own computer | Their user role (a ceiling on what they may set for themselves) |
| A person uses ant-drones to drive a worker | Their user role **∩** the worker's agent role |
| *(later)* A scheduled task runs on a worker with nobody connected | The worker's agent role ∩ the grant of the person who created the task |

**Example.** The user role `analyst`: read files, search, write only under `D:\Reports`, no shell. The agent
role `build-server`: work only in `/srv/build`, `shell` allowed, no network. When an analyst drives the
build server, the result is: read and search in `/srv/build`, no shell. The `D:\Reports` write is gone,
because that folder is not in the machine's ceiling.

## What exists today

| Piece | Where | Limit for this purpose |
|---|---|---|
| `policies` (name = IdP group or `client:<azp>`): models, rpm, concurrency, budget, connectors | `00004_policies.sql`, merged across every policy a caller matches | Nothing about tools or skills on a machine |
| `ClientSettings`: `deny_rules`, `default_mode`, `max_mode`, `max_steps`, `instructions` | `GET /v1/client-config` | One setting for everybody; the app applies it itself ("not a security boundary") |
| Admin UI roles `owner` / `admin` / `viewer`, `can_read_payload` | `users`, `00012_role_grants.sql` | Roles for the Admin UI, not for what an agent may do; **a different thing from the roles on this page** |
| Connector grants | policy / key `connectors` | Enforced at the gateway, so a real boundary, but only for connector tools |
| Permission rules and modes in ant-core | `Rule` (`read(**)`, `shell(cargo *)`, `write(*.lock)`), `PermissionMode` (plan, default, accept-edits, auto), hard prompts for secrets, writes outside the workspace and `.git`, destructive commands | Already the right vocabulary; only the source of the rules is missing |

## How the two roles combine

Effective permission = user role ∩ agent role. Deny wins over allow, allow lists intersect, modes take the
more restrictive, numbers take the smaller. Neither side can widen the other. ant-core's hard prompts stay
on top of everything: a role can say "no prompt" for a command, never for a secret file or a write into
`.git`.

### A role says

The same fields describe a user role and an agent role.

| Field | Meaning | Example |
|---|---|---|
| `tools.allow` / `tools.deny` | Tool names, globs allowed (`mcp__ant-queen__*`) | allow `read_file`, `grep`, `glob`; deny `shell` |
| `rules.deny` / `rules.allow` | ant-core `Rule` strings | deny `write(**/.env)`, allow `shell(cargo test*)` |
| `paths` | Folders the agent may work in (an agent role) or ask for (a user role) | `/srv/build`, `D:\Reports` |
| `network.hosts` | Hosts `web_fetch` may reach; empty means none | `docs.internal.example` |
| `skills.allow` | Skill names or globs the model may load; `create_skill` is separate | `report-*`, `incident-runbook` |
| `skills.create` | May the agent write new skills on the machine (off unless set) | false |
| `mode.default` / `mode.max` | Start and most permissive permission mode | `default` / `accept-edits` |
| `approval.always_ask` | Tools that need a person's yes every time, whatever the mode | `shell`, `xlsx_edit` |
| `limits` | `max_steps`, shell timeout, file size | 50 steps |
| `instructions` | Added to the system prompt | "Never touch production data" |

Connector tools (`mcp__ant-queen__*`) are also filtered here, but the gateway's own check on `/v1/mcp`
stays the real boundary for them.

## Who gets which role

### A person's user roles

Bound three ways (one table, `role_bindings`, with a `kind`):

| Kind | Subject | Use |
|---|---|---|
| `group` | An IdP group name, as `policies.name` already does | The normal way: a whole team at once |
| `user` | A person (`users.id`) | An exception for one person: more for them, or less |
| `client` | `client:<azp>`, a service client | Programs that are not people |

A person has **a set of user roles**, combined in a fixed way:
1. Every `allow` list is the **union** across their roles.
2. A `deny` in **any** of their roles beats an `allow` in another, so a binding on one person can say "not
   `shell`, even though their team has it".
3. Numbers (`max_steps`, timeouts) take the **smaller**, modes the **more restrictive**.

Bind to `users.id`, not to an e-mail address: the address can change, and the binding should follow the
account and go away with it.

### A person's role on one particular agent

Being allowed to drive an agent is its own grant (`worker_access`, see `worker-link.md`, section 7). That
grant may carry a user role of its own:

| The access grant | The person's user role on that agent |
|---|---|
| Names a `role` | **That role** replaces their general user roles on that agent |
| Names none | Their general user roles, as above |

Either way the result is then intersected with the agent's role. So "A may drive the build server with the
`deployer` role" is one grant, and A is still an `analyst` everywhere else. Whichever applied is shown in
the preview ("using `deployer`, attached to A's access to `build-server`").

### An agent's role

- Set when a worker is enrolled, and by an Owner afterwards: one worker, or every worker under a label
  (`build`, `frontdesk`).
- A worker with no agent role gets the built-in **`locked`** (read-only, no shell, no network), so a new
  machine is safe before anyone configures it.
- The engine inside ant-drones has no agent role of its own: nothing sits above the person's own computer.

### Narrowing and the baseline

- **Per-session narrowing**: a person may start a session with less than they are allowed (plan mode, fewer
  tools). Never more.
- The existing `ClientSettings` becomes the **baseline user role** every person has, so nothing changes for
  chat-only use, and its `deny_rules` keep applying to everyone on top of their roles.

### How a person gets a role, and what it gives

> **Built** (migration 00021, commit after `eb4d707`). This replaces the earlier split of a "use tools" list, an
> Access table and two default roles; "Plan: one Role for tools, models and the console" below says why.

A **role** is a Tool set (what an agent may do), any number of policies (which models, and how much) and console
access (none, viewer, admin or owner, and whether the person may read conversations). One question has one
answer, in Settings → Roles:

1. **Which roles does this person have?** Roles an administrator gave them by hand (People page), plus the roles
   their identity-provider groups map to (the "Who gets which role" table, `role_bindings`). If they have none, they
   get the **default role** if an Owner chose one, and otherwise nothing.
2. **What do those roles add up to?** Console access takes the highest; "may read conversations" is true if any
   role says so; the Tool sets merge by the rules above; the policies of all the roles apply.
3. **May they use tools?** Yes when at least one role has a Tool set. Signing a tool in (`login-broker.md`) asks
   exactly this. A person with a Tool set and no policy can sign in and cannot call a model; the tool says so.
4. **May they enter this console?** Yes when the higher of the config file's answer and their roles' console
   access is above none. A person who signs in to the console with none is told so on a page of their own, can
   still sign a tool in, and every console API but `/admin/api/me` refuses them (403).
5. **At work:** what they may do = their merged Tool set intersected with the agent's role.

The names in the IdP (`ai-user`, `tianyan`) are only keys into the table; queen's roles keep their own names. The
IdP stays the source of truth for groups: queen stores the table and the default, and a role given by hand is the
exception. If any group is mapped to a role with console access, the IdP is authoritative for the console role too:
it is worked out again at every sign-in, so a person removed from the group loses it at their next one.

**What stays in the config file.** `auth.owner_subjects`, `owner_groups`, `admin_subjects`, `admin_groups` and the
payload lists still work and are added to what roles give, so a wrong role can never lock every Owner out. The
Admin UI no longer has lists for them: an upgrade turned the lists an Owner had saved there into roles
(`queen-owner`, `queen-admin`, `queen-auditor`) and each policy into a role that gives it to its groups, so nobody
lost what they had. Service clients (`auth.service_clients`, and the list on the Single sign-on page) are not
people and stay as they were.

| Page | Holds |
|---|---|
| **Settings → Roles** | The roles, the group → role table and the default role |
| **Settings → Tool sets** | What a Tool set allows |
| **Policies** | Models and limits, by name; a role lists the policies it gives |
| **Settings → Single sign-on** | The connection to the identity provider, service clients and the "Your sign-in" panel (claims, and "Try the roles") |
| **People** | Each person's console role and their roles, with where each came from (hand, group, default) |

**Policies.** A policy is a named set of models and limits with no groups of its own; a role names it. A policy
named `client:<azp>` is for a service client, as before. Deleting a policy takes it out of the roles that named it.

### Who may change what

- Owner: everything, including the default role, agent roles, access grants and per-person bindings that
  add permissions.
- Admin: may bind a person to a user role that only **restricts** (no allows, only denies and lower limits)
  and may remove such bindings and access grants; may not give anyone, themselves included, more than an
  Owner has given. Every change is audited with the before and after.

## How it is enforced

```
person asks → queen: (access grant's role or the person's user roles) ∩ the agent's role
            → one effective permission (versioned, signed)
            → the agent: verify the signature, build tools / skills / rules from it, then run
```

| Where | Enforces | Strength |
|---|---|---|
| ant-queen, on the command channel | Who may address which worker at all; rejects `turn/start` outside the person's permission; connector calls | A real boundary |
| The agent, building its tools | Only allowed tools are registered (the model never sees the others); `Rule`s and the mode go into the permission policy; only allowed skills load; paths and hosts checked per call | Enforced by company-installed software on a company machine; **not** a boundary against someone who replaces the program |
| ant-queen, audit | Every command, approval, tool call and refusal is recorded with person, worker, role versions | Detects, does not prevent |

The effective permission travels with the session as a document:

```json
{ "version": 17, "issuedAt": "...", "expiresAt": "...", "person": "sub", "worker": "wk_01",
  "from": {"userRoles": ["deployer"], "viaAccess": true, "agentRole": "build-server"},
  "tools": ["read_file","grep","glob"], "rules": {"deny": ["write(**/.env)"], "allow": []},
  "paths": ["/srv/build"], "networkHosts": [], "skills": ["report-*"], "createSkills": false,
  "mode": {"default": "default", "max": "default"}, "alwaysAsk": ["shell"],
  "limits": {"maxSteps": 50}, "instructions": "..." }
```

signed with a queen key (Ed25519; the agent holds only the public key). The agent accepts nothing unsigned,
expired or for another worker, and re-asks queen at expiry (short, e.g. 15 minutes), so a role change or a
revoked person takes effect without restarting anything. `permissions/updated` pushes a new document
mid-session; closing the channel is the kill switch.

In ant-drones' own engine the same document comes from `GET /v1/client-config` (extended): for a person
working on their own computer there is no worker and no agent role, so it is the person's user roles alone,
applied as a **ceiling** (see the open question below).

## Skills

Skills are a distribution problem as well as a permission one.

- **Company skills** live in queen (versioned, with an owner and a changelog), are signed, and are sent to
  agents whose effective `skills.allow` matches. An agent caches them and loads only the ones in its
  document. This is how a role can mean "may use the incident runbook".
- **Local skills** (a folder on the machine) load only if the document allows `skills.local`; the default
  is off for agent roles marked sensitive.
- `create_skill` is off unless `skills.create` is true, because a skill is prompt text the agent will
  trust later. A created skill stays local and is never promoted to company skills without an admin.

## Storage (sketch)

> The queen side as built is migration `00021_roles.sql` (`tool_sets`, `roles`, `role_bindings`). The sketch below is
> the earlier design and still stands for agent roles and workers.

```sql
CREATE TABLE roles (
  type text NOT NULL CHECK (type IN ('user', 'agent')),
  name text NOT NULL, description text NOT NULL DEFAULT '',
  spec jsonb NOT NULL,            -- the fields above
  version integer NOT NULL DEFAULT 1, updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (type, name));
-- built in, not rows: user role `reader`, agent role `locked`

CREATE TABLE role_bindings (       -- who gets which user role
  kind    text NOT NULL CHECK (kind IN ('group', 'user', 'client')),
  subject text NOT NULL,            -- IdP group name | users.id | "client:<azp>"
  role    text NOT NULL,            -- a user role
  source  text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'default')),
  PRIMARY KEY (kind, subject, role));

CREATE TABLE workers (
  id text PRIMARY KEY, label text NOT NULL,
  agent_role text,                  -- an agent role; NULL means `locked`
  credential_hash bytea NOT NULL, enrolled_by uuid REFERENCES users(id),
  last_seen_at timestamptz, revoked_at timestamptz);
-- worker_access (worker-link.md, section 7) gains:  role text   -- a user role, optional

CREATE TABLE company_skills (name text, version integer, body text, sha256 bytea, allowed_by text[], PRIMARY KEY (name, version));
-- settings: default_user_role (a user role; unset means the built-in `reader`)
-- settings: default_drive_label (a workers.label everyone may drive; unset means none)
```

Roles are looked up by `(type, name)`; `role_bindings.role` and `worker_access.role` must name a *user* role
and `workers.agent_role` an *agent* role, checked in Go when saved and by a trigger.

`spec` is validated in Go the same way `ClientSettings` is today: rules parsed with a Go port of the
`Rule` grammar, tool names checked against the known list, and unknown fields refused.

## Admin UI and API

- **Roles** (Owner and Admin): two lists, user roles and agent roles. Edit a role, see which people, groups
  and workers it is bound to, and a *preview*: pick a person (or group) and a worker and get the effective
  document and a plain list ("can read files in /srv/build; cannot run commands; skill `report-*`"),
  saying where each part came from. Admins can only create or edit user roles that restrict.
- **People** (the existing page): a user-roles column per person with where each role came from, a place
  to add or remove a role for that person, and the "apply the default" button. The default role itself is
  chosen in **Settings**.
- **Workers**: enrolled machines, label, agent role, last seen, revoke, and who may drive each one (with an
  optional role on each grant). Enrollment uses a one-time token and gives the worker its own revocable
  credential (not a person's sign-in).
- API: `/admin/api/roles`, `/admin/api/role-bindings`, `/admin/api/workers`, `/admin/api/worker-access`,
  `/admin/api/role-defaults` (the default user role and drive label). Mutations carry `X-Gateway-Admin: 1`
  and are audited like connectors; they need an Owner, except the restricting bindings and roles an Admin
  may make.
- Audit events: `role.put`, `role.bind` and `role.unbind` (person, role, source, who),
  `role.default_set`, `role.default_applied` (how many people), `worker.enroll`, `worker.revoke`,
  `worker.access_grant` and `worker.access_revoke` (with the attached role), `worker.command` (person,
  worker, role versions, outcome), `worker.approval`, `worker.refused`.

## What changes in ant-core / ant-engine

- `EffectivePermission` (serde struct) plus `apply(&mut Agent, &mut ToolRegistry, &mut SkillLibrary)`: the
  one place a document becomes tools, rules, mode and skills.
- `ToolRegistry::retain(names)` and `SkillLibrary::restrict(globs)`; the permission policy gains a path
  allow-list and a host allow-list.
- The document reaches the engine through `Backend::assignment`, which already hands the engine its client
  and rules: ant-drones' backend fetches it from `/v1/client-config`, an ant-worker's from the session
  grant. Signature verification sits behind a trait, so ant-core does not depend on any crypto crate by
  default.
- Without a document the CLI behaves as it does today; a worker without one runs the `locked` agent role.

## Plan: one Role for tools, models and the console

> **Built, not yet deployed.** Agreed on 2026-11-30. It replaces the split that `eb4d707` had: a list of groups
> for the console, another list for tools (`tool_groups`), the Access table, tool roles that carry their rules
> inline, and policies that list their own groups. That commit was never deployed (production is at migration
> 00020), so migration 00021 was rewritten rather than followed by another. Two things differ from the first draft
> of this plan: console access has a fourth level, **viewer** (what every signed-in person was before, and what
> "may read conversations" without more needs), and there is **one default role, empty by default**, so that a
> person with no role gets nothing rather than reader. Steps 1 to 3 below are done; step 4 is not.

The question "this person is in IdP group X: what do they get?" has one answer in one place.

```
Tool set     what an agent may do        (tools, rules, paths, network, skills, mode, approval, limits, instructions)
Policy       which models, and how much  (models, rpm, concurrency, budget, connectors)
Role         = one Tool set (optional) + Policies (any number) + Console access
Group / person  →  Role(s)
```

**Tool set.** Today's tool role spec, made a thing of its own so several roles can share it. Edit it once and
every role that uses it changes.

**Policy.** Stays what it is (a named set of models and limits, merged across all that apply), with one change:
it no longer lists groups. A role names the policies it gives. `client:<azp>` policies for service clients
are unchanged.

**Role.** A name, an optional Tool set, any number of Policies, and **Console access**:

| Console access | Meaning |
|---|---|
| None (default) | May not enter queen's admin console. This is the "member" of the earlier design. |
| Admin | May enter and administer. |
| Owner | May also change settings, roles and SSO. |

plus a checkbox *may read conversations* (what `can_read_payload` is today). Console access takes the highest a
person's roles give; *read conversations* is true if any role says so.

**What a person gets** is the union over their roles: the Tool sets merge by the rules above, the Policies
merge as today, Console access is the highest. Two consequences follow, so no separate lists are needed:

- **May use tools** = at least one of their roles has a Tool set. The `tool_groups` list goes away.
- **May enter the console** = Console access above None. A person who matches no console role no longer
  becomes a Viewer; they are refused with a clear page.

**Who gets a role.** Rows of `group → role` and `person → role` (as `role_bindings` today). A person with no
role from either gets the **default role** (an Owner chooses it; built-in `reader`, with no console access).
The earlier two defaults (members, admins of queen) collapse into one, because "admin" is now something a role
says, not a class of person. With no default chosen, a person with no role gets nothing: no console and no tools.

**Locked-out Owner.** One list stays outside the database: `auth.owner_groups` in the config file always
yields Owner, whatever the roles say, so a wrong role cannot lock everyone out.

**Where it lives in the UI.**

| Page | Holds |
|---|---|
| Settings → Single sign-on | The connection to the IdP, the "Your sign-in" claims panel, the groups claim. No role lists. |
| Settings → Roles | Tool sets, Policies, Roles, the group → role table and the default role, and a preview of "what would this person get". |
| People | Roles per person and where each came from (hand, group, default). |

**Migration of what exists.** Settings written by an Owner before this ships (`owner_groups`, `admin_groups`,
`payload_groups`, `service_clients`, policies' `groups`) become roles and bindings in one migration:
`queen-owner`, `queen-admin`, `queen-reader` with the matching Console access, and one role per group that
a policy named. After it runs, the old keys are no longer read. A test deploys the previous version's data and
checks that every person keeps what they had.

**Steps.**

1. Schema and store: `tool_sets`, roles with console access and policy list, bindings; data migration; unit
   tests of the merge. Rewrite 00021 and 00022 rather than add to them.
2. Resolution: sign-in (browser and device) reads the role result for console access and tool access;
   `mayUseTools` and the Admin role lookup become one function. Integration tests for the cases above,
   including the locked-out Owner.
3. Admin UI: the Roles page and the trimmed Single sign-on page; People column.
4. ant-drones reads the person's Tool set from `GET /v1/client-config` and applies it as a ceiling. Queen merges it
   into what that answer already carries (deny rules, modes, steps, instructions) and adds `tools: {allow, deny}`; a
   person whose roles have no Tool set gets `deny: ["*"]`; a key with no person behind it gets the company settings
   alone. ant-drones removes the tools the filter does not permit, from the main agent, from connector tools and
   from subagents. **Applied:** tools, deny rules, starting and most permissive mode, max steps, instructions.
   **Not yet applied:** allow rules, folders, web hosts, skills, always-ask, shell timeout and largest file; and
   workers, which take the Tool set in the signed grant (Rollout, step 3).

## Rollout

1. Document + `EffectivePermission` in ant-core with a local-file source; CLI can load one (testable alone).
2. Queen: tables, validation, resolve (user role ∩ agent role), preview endpoint, Admin UI, the default role
   and its provisioning hook at first sign-in; no worker yet. ant-drones' engine takes its user role from
   `client-config`.
3. Worker: enrol, fetch and verify the document, apply it; start with one agent role (`locked`) and one
   user role.
4. Company skills distribution.
5. Live updates (`permissions/updated`) and expiry/refresh.

## Open questions

- **Use-tools list by group or by role claim?** Keycloak sends realm roles (`realm_access.roles`) and groups
  (paths). The table should accept either, as the Roles page does through "Groups claim"; mixing two claims
  needs the multi-claim support listed in `sso-setup.md`.
- **Direct mode** (an IdP role named like a queen role is that role): useful, but it lets whoever administers
  the IdP grant queen roles without an Owner's say. Should it be off by default?

- **In ant-drones' own engine, is the user role a ceiling or the rule?** I propose a ceiling: the person
  may still set stricter rules in their own `settings.json`, never looser than their user role.
- Where do approvals go when the person who started a session is offline? Proposed: the turn waits, then
  fails after a timeout; it is never auto-approved.
- Signing key: one per queen with rotation, or per worker? Proposed one per queen, `kid` in the document.
- Do `viewer` admins see worker audit content? Proposed: metadata yes, tool arguments only with
  `can_read_payload`, as for requests today.
- **Binding a person who has not signed in yet** (by e-mail, ahead of time) is not supported: bindings need
  an existing `users.id`. Allowing it means trusting an address before it is verified; decide with the
  e-mail-verification rules if it is ever wanted.
- **Changing the default role** moves everyone still on `source = 'default'` at once. Should a change to a
  role that *adds* permissions need a confirmation that shows how many people it reaches? Proposed: yes.
- **A role attached to an access grant** replaces the person's general roles on that agent, so it can give
  more than they have elsewhere. Should only an Owner be able to attach one, as for any grant that adds? 
  Proposed: yes, which the "who may change what" rules above already say.
