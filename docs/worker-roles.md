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

### Two gates, then a role

Signing in to a tool and getting a role are separate questions, answered in this order
(`login-broker.md` has the sign-in side):

1. **May this person use tools at all?** The **tool access** gate. A person passes if one of their IdP groups
   (or roles) is in the *use tools* list under **Roles from SSO** on the Single sign-on page (`tool_groups`). If none is, queen issues no token and
   says why. This is not the same as having a role: it is the question "is this person meant to use
   ant-drones".
2. **Which user role do they get?** Queen maps their groups to user roles with the table on the Access page
   (`role_bindings`, kind `group`). Roles from several groups combine as described above.
3. **If no mapping matches, they get the default user role.** Because gate 1 already passed, the default
   goes only to people who are meant to use tools. Someone who fails gate 1 never reaches a role at all.
4. **At work:** what they may do = their user role intersected with the agent's role.

The names in the IdP (`ai-user`, `tianyan`) are only keys into the table. Queen's roles keep their own names
(`reader`, `analyst`, `developer`, `deployer`), so a customer's naming never leaks into queen, and renaming a
group at the IdP means editing one row. For customers who want no setup, an optional **direct mode** treats a
role name arriving from the IdP as queen's role of the same name.

The IdP stays the source of truth: queen stores the table and the default role, and per-person changes are
the exception.

### One page for a group: Access

> **Built (Access and Tool roles):** the *tool access* gate (the "use tools" list under Roles from SSO, setting
> `tool_groups`), the Access page, policies that list their groups (migration 00020; the per-group flag it first
> added was dropped by migration 00022), and Tool roles: the roles themselves, the group-to-role mapping, the two defaults
> (members and admins of queen), roles given to one person on the People page, and a preview (migration 00021).
> Not built: ant-drones using the role (it is stored and worked out at queen but nothing filters tools by it
> yet), and the "member" class that may not open this console. Until some group is chosen for tools, signing a tool
> in needs a matching policy, as before.

Two questions are asked about the same IdP group, and they live on two pages because they have two audiences:

| Page | Question | Audience |
|---|---|---|
| **Settings → Single sign-on** | *Who may use this admin console, and as what* (Owner, Admin, may read conversations, service clients), and *which groups may use tools at all*. All in one list under "Roles from SSO". Sits next to the connection to the identity provider and the "Your sign-in" panel that shows the claims. | People who run queen |
| **Settings → Access** | *What a tool user gets:* the tool roles a group maps to (optional) and the policies that give it models. One row per group. | People who use ant-drones and workers |
| **Settings → Tool roles** | *What a tool role allows.* The roles themselves. | Owners |

**Settings → Access**, one row per group:

| Column | Meaning |
|---|---|
| Group | The IdP group or role name, as the "Your sign-in" panel shows it |
| Tool roles | Which roles it maps to; may stay empty, because an administrator may give some roles by hand |
| Policies | Which models and limits its members get (a policy, see below) |

Below the table, **default roles**: one for members and one for admins of queen, for a person who passed
gate 1 and has no role from a group or by hand. A person's roles are worked out when they are asked for (hand,
then groups, then default), so changing a default moves everyone still on it at once.

The page warns about gaps: a group chosen for tools and no policy ("can sign in, cannot call a model"), or a
policy no group uses. A person's roles, and where each came from, are on the People page.

**What changes for Policies.** A policy is found today by its **name being equal to a group name**, which
is also what makes a policy the sign-in gate. Under this design:

- A policy becomes a named set of models and limits that **lists the groups it applies to** (many groups to
  one policy, and one group may add a second policy; the existing merge rules apply). It no longer has to be
  named like the group.
- A policy is no longer the sign-in gate. Gate 1 is the *use tools* list. A person may pass it and still have no
  policy, which means they can sign in and cannot call a model; the Access page warns about it, and the
  tool says so.
- Existing policies keep working with no migration: a policy with no group list matches the group of the same
  name, as now. Editing one on the Access page gives it an explicit list.
- `client:<azp>` policies for service clients are unchanged.

### The default user role

Someone who signs in for the first time must not end up with nothing, and must not end up with more than an
Owner chose. So there is one **default user role**, set by an Owner in Settings (`default_user_role`), and
it works like `users.granted_role` does for the Admin UI role: it follows the configuration until someone
changes it by hand.

1. When queen creates a person's row (the same place for a browser sign-in and for a token from ant-drones,
   which already share one provisioning path), the person has passed the **use tools** gate, and they get
   **no user role from any group mapping**, queen binds them to the default role as a `user` binding with
   `source = 'default'`.
2. A binding with `source = 'default'` **follows the default**: if the Owner later changes
   `default_user_role`, every such binding changes with it.
3. When an Admin or Owner edits that person's roles, the binding becomes `source = 'manual'`. It no longer
   follows the default, and the People page says where each of a person's roles came from ("default",
   "from group `build-team`", "set by an admin").
4. A person who does get a role from a group is **not** also given the default. Otherwise "default" would
   become a floor under everyone that nobody can lower. A floor for everyone is the baseline role above.
5. **If no default has been chosen**, the built-in role **`reader`** applies: read files, search, no shell,
   no writes, no network, no new skills. There is never a state of "no role" to interpret.
6. **People who already exist** when this ships are not changed. An Owner can press one button on the People
   page, "Apply the default to everyone without a user role", which binds them as `source = 'default'`.
   Until then they are treated as `reader`.

The default role grants no access to any agent: being allowed to *drive* a worker is separate, and an Owner
may choose one worker label that everyone may drive by default (`default_drive_label`).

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

> **Planned, not built.** Agreed on 2026-11-30. It replaces the split that exists in `eb4d707`: a list of groups
> for the console, another list for tools (`tool_groups`), the Access table, tool roles that carry their rules
> inline, and policies that list their own groups. Nothing of that has been deployed yet (production is at
> migration 00020), so migrations 00021 and 00022 can be rewritten before the first deploy.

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
says, not a class of person. Open question below.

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
4. Drones and workers read the Tool set (see Rollout, step 2), outside this plan.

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
- **One default role or two?** With console access inside the role, "members" and "admins of queen" are no
  longer separate classes. Proposed: one default role. If an Owner still wants a different default for people
  who reach the console, they can give them a role by group.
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
