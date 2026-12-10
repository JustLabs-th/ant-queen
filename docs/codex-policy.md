# A Codex-native policy for queen

> **Status: implementation in progress.** Written 2026-12-09, after ant-drones moved to Codex (0.175) and an
> integration review showed queen's policy no longer fits the engine it governs. Step 1 is implemented in the store; see the QC record below.
> Facts marked **verified** were tried against Codex 0.175 on Windows; **to verify** ones were seen only as
> setting names in the Codex binary.

## 1. The problem

queen's policy (a role's tool set in `store.ToolSpec`, the company defaults in `store.ClientSettings`) was designed
for the earlier engine, ant-core: its tool names (`read_file`, `shell`, `web_fetch`), its rules (`read(glob)`,
`write(glob)`, `fetch(domain)`, `shell(cmd)`), its permission modes (plan, default, accept-edits, auto), its own
Windows sandbox (low integrity, AppContainer), step and size limits, skills, "always ask".

Codex is now the only engine, and `CLAUDE.md` says its sandbox and approvals **are** the policy: no policy layer
beside it. Today three places disagree about what queen's settings mean:

| Place | What it does with a setting Codex has no counterpart for |
|---|---|
| queen admin UI and `docs/compatibility.md` | Notes it as "not applied by ant-drones" |
| ant-drones `codex_rules.rs` (merged) | Translates what it can, logs the rest |
| ant-drones commit `c15f72a` (pushed, unmerged) | Refuses to start Codex at all |

Each is a translation from ant-core's words into Codex's, kept in step by hand. Each translation loses something. It
also makes ordinary queen settings (`max_mode: accept-edits`, a connector rule `mcp(...)`) lock everyone out
under `c15f72a`.

A second source of policy was found on the review machine. A company `C:\ProgramData\OpenAI\Codex\requirements.toml`
(Codex's own machine-level enforcement) allows only the `on-request` and `untrusted` approval policies. Codex
overrode the `never` that ant-drones asked for, and said so (**verified**). queen does not know that file exists,
so queen and the machine can disagree, and `c15f72a`'s thread check would then stop Codex.

## 2. What Codex itself offers

| Codex setting | Meaning | Status |
|---|---|---|
| `sandbox_mode`: `read-only`, `workspace-write` (`danger-full-access` exists, never used) | Where commands may write | **verified** |
| `approval_policy`: `never`, `on-request`, `untrusted` (`on-failure` also named) | When the person is asked | **verified** for `never` and `on-request` |
| `sandbox_workspace_write.writable_roots` | Folders besides the project that may be written | **verified** (in use) |
| `sandbox_workspace_write.network_access` | Network for commands, on or off | **verified** (in use) |
| `web_search` | The hosted web search tool | in use (`disabled`); other values to verify |
| `features.shell_tool`, `features.unified_exec` | The two ways to run a command; both off = no command tool offered | **verified** |
| Rules files, `prefix_rule(pattern, decision, justification)` with decision `forbidden`, `prompt` or `allow` | Command rules by the words a command starts with; most restrictive wins | **verified** (all three decisions, with `codex execpolicy check`, and `forbidden` in a real turn: the rule's justification was shown) |
| `[permissions.<profile>.network]` with `allowed_domains` (config), `[permissions.network]` (requirements) | Network limited to named domains, through Codex's network proxy | **to verify** |
| `permissions.filesystem.deny_read` | Paths commands may not read | **to verify** |
| `requirements.toml`: `allowed_sandbox_modes`, `allowed_approval_policies`, `allowed_web_search_modes`, `rules.prefix_rules`, `hooks`, `allow_managed_hooks_only`, `features` | Enforced limits that config cannot loosen. Read from `%ProgramData%\OpenAI\Codex\requirements.toml` on Windows | **verified** (machine file). The policy registry key `SOFTWARE\Policies\OpenAI\Codex` is named in the binary: **to verify**. Whether a `requirements.toml` in `CODEX_HOME` counts is **to verify** (the machine file masked it on the review machine) |
| `config_server` (Codex fetches signed `config_toml` / `requirements_toml` itself, with OAuth device sign-in) | Central delivery of enforced settings | Seen in the binary only, and settable only in machine-level requirements. Not documented, so not usable (see 6) |

Codex has nothing for: permission modes beyond read-only vs workspace, AppContainer, a step limit, a shell
timeout, a file-size limit, skill allow lists, or allow lists of tool names.

## 3. Decision proposed

1. **queen's policy is written in Codex's own words.** A role's tool set and the company defaults hold the settings
   in section 4, nothing else. Every value an Owner can set is one Codex enforces (or queen enforces, for
   connectors). There is nothing left to translate, label or refuse.
2. **One value per person.** `store` combines the company baseline and the person's roles, and for a worker also
   its agent role, into one `CodexPolicy` value. It is a pure function with unit tests, like `BuildClientConfig`
   today.
3. **The apps apply it verbatim.** `/v1/client-config` carries it as a `codex` object. ant-drones (and later
   ant-worker) turns each field into the Codex setting of the same meaning, one to one. `codex_rules.rs`'s
   translation and the "ant-drones:" notes go away.
4. **Fail closed only on what cannot be applied at all:** an unknown field, or a policy version newer than the
   app understands. Never on an ordinary setting.
5. **The machine can be stricter, never looser.** The app compares the thread Codex opened with the policy
   (`c15f72a`'s `verify_thread`). If the machine's own `requirements.toml` made it **stricter** (for example
   `read-only` instead of `workspace-write`), the app proceeds and says so. If it made it **looser**, the app stops.
   Today any difference stops it.

## 4. The policy

```jsonc
// GET /v1/client-config → "codex"
{
  "version": 1,
  "sandbox": "workspace-write",        // or "read-only"
  "approvals": "never",                // or "on-request", "untrusted"
  "writable_roots": ["D:\\shared\\libs"],
  "network": { "enabled": false },
  "commands": {
    "enabled": true,
    "rules": [
      { "prefix": ["git", "push"], "decision": "forbidden", "justification": "Push through a pull request." },
      { "prefix": ["npm", "install"], "decision": "prompt" }
    ]
  },
  "web_search": "disabled",
  "instructions": "…"
}
```

Connectors stay where they are: a policy's connector list, enforced by queen on `/v1/mcp` for every app.

**Combining** (company baseline, then a person's roles, then for a worker the agent role). Each field takes the
stricter value:

| Field | Stricter is |
|---|---|
| `sandbox` | `read-only` over `workspace-write` |
| `approvals` | Not combined: every role uses the company's approval policy (decision 2, section 10), and a thread whose approval policy differs from the one asked for stops |
| `writable_roots` | Across a person's roles: union (each role grants folders). Against an agent role or the company: intersection |
| `network.enabled`, `commands.enabled` | Off wins |
| `commands.rules` | All rules kept; Codex already applies the most restrictive decision for a command |
| `web_search` | `disabled` wins |
| `instructions` | Concatenated, company first |

Per-domain network (`network.allowed_domains`) and file-read denies (`deny_read`) are not in v1: the Step 0 QC record in section 9 says why.
They would be added as a new policy version, not as optional v1 fields.

## 5. What goes away, and migration

| Today | Becomes |
|---|---|
| `max_mode: plan` | `sandbox: read-only` |
| `max_mode` default, accept-edits, auto; `default_mode` | Dropped (Codex has no modes) |
| `sandbox_outside: ask` / `never` | `approvals: on-request` / `never` |
| `paths` | `writable_roots` |
| `network.hosts` | Report for Owner review; v1 supports only `network.enabled: false` as a conservative replacement for a host list. |
| `shell(cmd)`, `shell(cmd:*)` in a deny list or `deny_rules` | `commands.rules` with decision `forbidden` |
| `shell(cmd)` in an allow list | `commands.rules` with decision `allow` |
| `shell` denied, or an allow list naming no shell | `commands.enabled: false` |
| `read(glob)` denied | Report for Owner review; v1 has no file-read deny field. |
| `write(glob)`, `fetch(domain)`, a wildcard inside a word, tool-name allow and deny lists, sandbox low or AppContainer, `sandbox_readable`, `max_steps`, shell timeout, file size, skills, always ask | Dropped |
| `mcp(...)` rules | Unchanged (queen's connector check) |

A migration (one SQL migration plus a pure conversion function with tests) writes the new fields from the old
ones. Before it runs on a server, an Owner sees, per role, what is converted and what is dropped. A dropped value
is recorded in the audit log. The old fields stay readable for one release, for apps not yet updated.

## 6. Delivery and enforcement

| Tier | How | Strength |
|---|---|---|
| 1. ant-drones at launch (now) | Config overrides, a rules file in its own `CODEX_HOME`, `codex` features; window requests cannot change them; `verify_thread` checks each thread | Holds against the person through the app. Not against someone who runs Codex by hand, but the gateway still enforces models, budgets and connectors |
| 2. The machine's `requirements.toml` (IT) | queen exports the enforced part (`allowed_sandbox_modes`, `allowed_approval_policies`, `rules.prefix_rules`, `allowed_web_search_modes`) as a `requirements.toml` for IT to deploy with their device management. Owner-only, at `GET /admin/api/settings/codex-requirements` and Drones Policy → Export for IT (`docs/codex-deployment.md`) | Codex itself refuses anything looser, whoever starts it |
| 3. Codex's `config_server` | Codex would fetch signed requirements from queen itself | Not built: undocumented, signed payloads, and settable only in machine-level requirements. Revisit if OpenAI documents it |

## 7. Versions

ant-drones bundles one Codex version. The `codex.version` field is queen's policy schema version, not Codex's.
An app that does not know a version refuses with a message naming the app version needed. When a Codex upgrade
adds or renames a setting, the schema version goes up in queen and the apps together.

## 8. ant-worker

ant-worker runs Codex too. Each session runs under a v1 `codex` policy that queen sends with the `open` frame: the
person's own policy (what ant-drones gets on their computer; for someone without a tool set, the company's,
locked) capped by the worker's agent role, whose policy comes from the published release. A worker without an agent
role, or whose agent role is not in the release, is **locked**: read-only, no commands, no network, no web search
(`docs/worker-roles.md`). A role named on the person's worker access is used instead of their own roles. Queen
refuses to open a session it has no policy for.

The worker applies the policy with the code ant-drones uses (`ant_codex::policy`): config overrides at launch, the
machine's requirements checked before any thread, overrides from the window removed, and each thread told the
sandbox, approvals and instructions and checked when it opens. Every person gets a Codex home of their own on the
worker (`people/<hash>`, with a copy of the worker's `config.toml`), because Codex reads every rules file in its
home: one shared home would apply one person's command rules to everyone, and would list everyone's chats.

Until signed session grants exist (`docs/worker-link.md`, section 6), the policy is not signed: the worker trusts
it because it arrives over its own authenticated link to queen. The worker's Codex is started under the policy, so
the policy cannot change inside a session. Instead, when queen rechecks a person's access it also resolves their
policy again; if it changed (an Owner published again, their roles or the worker's agent role changed) or they no
longer have one, queen ends their sessions on that worker with the reason, and they open the worker again under the
new policy. Publishing the Drones policy and changing roles, tool sets, role bindings, the default role, the
company settings or worker access recheck every connected person at once; anything else (an identity provider
moving someone between groups) is caught at the person's next request, at most every 5 seconds. A failure to look the
policy up leaves sessions alone.

## 9. Plan

| Step | Where | Done means |
|---|---|---|
| 0. Verify (done for v1) | Codex 0.175 on Windows | Ship only the supported controls in the v1 schema. Record excluded controls and runtime results in the QC record. |
| 1. Policy type and combining (done) | queen `store` | `CodexPolicy` type, combining function, conversion from the old fields; unit tests |
| 2. Serve it (done) | queen | `codex` object in `/v1/client-config` beside the old fields; integration test |
| 3. Apply it (done for v1) | ant-drones | Applies `codex` v1 directly; keeps the checked legacy fallback until Step 6; verifies effective thread sandbox, approval and network |
| 4. Admin UI and migration (done) | queen | New tool set and company forms; migration with an Owner preview; audit entries |
| 5. Export for IT (done) | queen | `requirements.toml` export; documented in `docs/codex-deployment.md` |
| 6. Remove old fields (done) | queen, ant-drones | `/v1/client-config` carries `codex` only; Drones has no legacy fallback |
| 7. Workers (done, unsigned) | queen, ant-worker | Policy in the `open` frame (signed session grants later), applied by ant-worker through the shared code |

### Step 0 QC record (2026-12-09)

**Closed for v1.** Drones Policy uses only controls available in the supported Codex configuration. v1 keeps the network on/off switch and excludes per-domain allowlists, filesystem read denies, and requirements delivery through CODEX_HOME. The tests below record why those controls are outside v1. Existing legacy settings that cannot be carried over remain visible in the Owner migration preview. Step 5 targets IT-managed machine-level requirements.

| Check | Result | Reproduction / remaining evidence |
|---|---|---|
| Codex version | Verified binary | `codex --version` returned `0.175.0` on Windows. |
| `web_search` enum | Parser verification complete | With isolated `CODEX_HOME`, `codex app-server --strict-config -c 'web_search="<value>"' --print-startup-config` exited 0 for `disabled`, `cached`, `indexed`, and `live`, and 1 for an invalid value. No hosted search request was sent. |
| Network domain policy | Enforcement not verified on Windows unelevated | Real Codex 0.175.0 opened an explicit network profile with managed config included. A temporary HTTP fixture on loopback returned its body for both the allowed and the denied target. The positive control passed, the denial assertion did not. Do not ship per-domain policy based on this result. |
| Filesystem read deny | Blocked by Windows backend | Codex refused to start either read with “Restricted read-only access requires the elevated Windows sandbox backend.” No read was executed. Repeat with an IT-provisioned elevated Codex sandbox or a supported isolated test host. |
| User-home requirements | Not applied in this setup | In an isolated CODEX_HOME, strict startup exited 0 both before and after adding deliberately malformed requirements.toml. A malformed config.toml in the same home exited 1. The machine-managed requirements file was present, so this does not establish behavior on a machine without it. |

Replacing `never` with `on-request` can allow approved commands outside the sandbox and must not pass as stricter. An exec-rule `allow` for a prefix does not make a legacy allowlist exclusive. Do not migrate exclusive allowlists automatically to `allow` rules.

### Step 1 QC record (2026-12-09)

- **Done:** Added the versioned Codex policy type and typed network, command, and prefix-rule fields in internal/store/codex_policy.go.
- **Done:** Added RestrictCodexPolicy for applying a company or worker ceiling to a resolved grant. It keeps read-only, intersects additional writable roots, ANDs network and command switches, retains prefix rules, and concatenates instructions in company-first order. Different approval values currently return an explicit conflict rather than assuming an order.
- **Verified:** go test ./internal/store passed. Tests cover the ceiling, isolated rule-prefix slices, read-only roots, and conflicting approvals.
- **Done:** Added PreviewCodexPolicyMigration in internal/store/codex_policy_migration.go. It previews the effective legacy ClientConfig and reports unmapped restrictions, including exclusive tool allowlists, deny-all, unsupported shell patterns, MCP denies, custom sandbox profiles, network host constraints, and step limits. The preview does not modify persistent settings or activate a policy.
- **Verified:** go test ./internal/store passed. Added cases for supported conversion and refusal to represent exclusive allowlists as unrestricted command grants.
- **Done:** Added ResolveCodexPolicy to union and deduplicate writable roots granted across roles, then intersect with the company and optional worker ceilings. Read-only and disabled switches are preserved, prefix rules are retained, and instructions are ordered company, roles, worker. Missing roles or conflicting approvals fail explicitly.
- **Verified:** go test ./... passed. The role tests cover union, company and worker ceilings, deterministic instruction order, missing grants, and approval conflicts.
- **Next steps:** Serve the policy through /v1/client-config in Step 2 and add the Owner-facing preview in Step 4. Network domain patterns and deny_read are outside the v1 scope.

### Step 2 QC record (2026-12-09)

- **Done:** GET /v1/client-config includes an optional codex v1 object beside the legacy fields when the caller's resolved legacy settings convert without unmapped restrictions. A lossy preview is omitted, and existing clients still receive the legacy fields. This stage derives the object from resolved legacy settings. Persisting and editing native policies belongs to the migration and admin stage.
- **Verified:** go test ./... passed. Re-ran TestClientConfigAndModelCapabilities against a disposable PostgreSQL 17 Docker container so the HTTP assertions executed. The test verified v1 for compatible defaults, omission for unsupported restrictions, and legacy-field compatibility.
- **Next:** Step 3 teaches Drones to consume v1, reject unknown versions and fields, and validate effective thread settings.

### Step 3 QC record (2026-12-09)

- **Done:** Drones prefers the versioned codex object and applies its sandbox, approvals, writable roots, network switch, command switches, prefix decisions, web search, and instructions directly. Strict decoding rejects unknown versions, unknown nested fields, and malformed native policies without falling back. When the codex object is absent, Drones keeps the existing checked legacy path for the transition.
- **Done:** On start, resume and fork, the native path verifies effective sandbox, network and approval. A narrower sandbox or disabled network can proceed with a notice in the chat. Approval differences are rejected because the modes do not have an agreed strictness order. A mismatch stops Codex.
- **Verified:** 59 Rust tests passed, including startup of the real Codex binary with a v1 fixture and checks for precedence, unknown fields, narrower sandbox, and unexpected network or approval. TypeScript and seven frontend tests passed.
- **QC re-run:** Queen HTTP integration passed with a disposable PostgreSQL 17 container, and all 59 Drones Rust tests passed, including the real Codex v1 thread test. These are separate integration checks.
- **Pending QC:** Run a complete model turn through a Queen instance serving the v1 object and verify the stricter-policy notice in Tauri. Legacy translation is scheduled for removal in Step 6.

### Step 4 QC record (2026-12-09)

- **Done:** Queen Settings uses the display name **Drones Policy**. Its Owner-only preview lists company defaults and effective settings for each individual role, including the assigned tool set, the draft v1 policy, and unmapped settings. It uses GET and does not persist changes. The existing codex wire field stays in place for client compatibility.
- **Done:** Preview and v1 publication now account for legacy tool-set fields absent from the legacy client-config payload, including shell timeout, file-size limits, skill restrictions and always-ask entries. A lossy preview is not published as active v1.
- **Verified:** Queen Go suite, web typecheck and seven web unit tests passed. Targeted HTTP integration passed with PostgreSQL 17 and an OIDC fixture: anonymous and non-Owner requests were refused, Owner received the expected unmapped role restriction, and client-config compatibility still passed.
- **Browser QC passed:** Playwright in Microsoft Edge against the Queen fixture and disposable PostgreSQL 17 rendered Settings → Drones Policy, displayed the company preview and the unmapped max_steps restriction, and exposed no save or apply control. The screenshot is generated under web/test-results. The Go fixture command was made Windows-compatible.
- **Done:** Owners can edit and save v1 drafts for the company and individual roles from Drones Policy. Queen validates the draft and stores it separately from the live settings. The write and its settings.drones_policy_draft audit event commit together.
- **Verified:** Go suite and web production build passed. Playwright in Edge saved a company draft, reloaded the page, confirmed the draft persisted, found its audit event, and verified the live client instructions had not changed.
- **Done:** Owners can confirm review of a saved company or role draft. Queen compares the submitted policy with the current saved draft, records the reviewed copy and audit event atomically, and returns HTTP 409 for stale content. The UI shows Reviewed draft only for the currently saved content.
- **Verified:** Go suite and web build passed. Edge Playwright exercised company draft review, reload, audit events, and a stale review returning 409. Live client settings were unchanged.
- **Done:** Added an Owner-only activation dialog for the reviewed company and tool-granting role drafts. It requires a migration decision, rejects incomplete or stale snapshots, and publishes the snapshot and audit record in one PostgreSQL transaction. The existing JSON settings table stores drafts, reviews and releases, so this rollout needs no new SQL table. The old settings remain available during the transition.
- **Done:** Client-config serves the published native policy and applies the company ceiling to the caller's role grants. Missing published roles fail explicitly instead of using translated policy. Accounts with no tool grant still receive the legacy deny-all result. Web search uses Codex's disabled, cached, indexed, live order.
- **Verified:** Go suite and web build passed. Edge Playwright with temporary PostgreSQL verified an incomplete activation returns 409, activation through the Owner UI, the published codex object beside the old fields on GET /v1/client-config, and an activation audit event. Go tests exercised published multi-role resolution and refusal of unpublished roles.
- **QC re-run:** Targeted HTTP integration and Edge activation passed on disposable PostgreSQL 17. Drones Rust passed 59 tests including real Codex startup with a v1 fixture. The full Queen suite with PostgreSQL did not pass on Windows; TestCaptureEncryptionSetting reported access denied while syncing a temporary directory. No live model turn was run under the published release.
- **Next:** Step 5 requirements export for IT. Deployment and a live Drones model workflow under an activated release still need their own QC.

### Review fixes (2026-12-09)

- **Stale release:** a published release is resolved from the roles that give a tool set now (`RoleAccess.ToolRoles`), not from every role the person has. A role whose tool set was removed after publishing grants nothing. A role that gives tools but is not in the release is listed on Drones Policy as not in the active release, and its people get `codex_error` until an Owner publishes again.
- **Unresolved policy:** `/v1/client-config` no longer answers 403. It omits `codex`, sets `codex_error` with the reason, keeps the legacy fields for older apps, and logs a warning. Drones refuses to start Codex on `codex_error` and does not fall back to the legacy fields.
- **Connector rules:** the company's own `mcp(...)` deny rules no longer count as unmapped, because queen enforces them on `/v1/mcp`. A role's `mcp(...)` rule is still unmapped: `/v1/mcp` applies only the company's rules.
- **Machine approvals:** in v1, approvals is effectively company-wide, because a role must match the company value to be published. Before it opens any thread, Drones reads `configRequirements/read`. If the machine's Codex requirements do not allow the policy's approval value, Drones refuses and names the allowed values. On the review machine they are `on-request` and `untrusted`, so a `never` policy cannot run there.
- **Verified:** the full Queen suite passed on Linux against a disposable PostgreSQL 17, including integration. Web typecheck and Prettier passed. Drones: clippy, 60 Rust tests, and the real-Codex thread test, which now also reads the machine requirements.

### Modes and step limit (2026-12-10)

- **Dropped, not blocking:** `default_mode`, `max_steps` and `max_mode: accept-edits` are now listed under `dropped` in the migration preview, as section 5 says, instead of under `unmapped`. A company or role whose only unconvertible settings are these gets its Codex v1 policy automatically. Drones Policy shows them in a "Dropped" list. The legacy `max_steps` and `default_mode` fields are still served for older apps until Step 6, so decision 3 in section 10 can still keep `max_steps` for a future Codex setting.
- **Network was not stricter:** a legacy policy with no `network_hosts` converts to `network.enabled: false`. The legacy Drones path already gave commands no network (`sandbox_workspace_write.network_access = false`) whatever the hosts, so this conversion keeps the behaviour people have today. No change.

### Remaining review fixes (2026-12-10)

- **Policy form:** Drones Policy edits a draft in a form (sandbox, approvals, writable folders, network, commands, command rules, web search, instructions) instead of raw JSON. `web/src/lib/drones-policy-form.ts` converts between the form and the policy; its option lists are kept by hand in step with `validate`.
- **No speculative worker ceiling:** `ResolveCodexPolicy` takes the company ceiling only. A worker's ceiling (Step 7) is one more `RestrictCodexPolicy` on the result.
- **One thread check in Drones:** the legacy path launches Codex with network off, so it now verifies network like the native path, and a stricter read-only sandbox proceeds with a notice on both. The legacy path has its real-Codex thread test back beside the v1 one.
- **Policy notice:** Drones keeps the notice when a `thread/started` notification, a `thread/list` page or a `thread/read` replaces a thread.

### Step 5 QC record (2026-12-10)

- **Done:** `store.CodexRequirementsFor` builds the machine requirements from the active release and the roles that give tools now: sandbox modes and web search modes up to the loosest effective policy (company ceiling applied to each role), the release's approval policy, and the company's `forbidden` and `prompt` command rules. `allow` rules and a role's own rules are listed as omitted. The handler renders it as `requirements.toml`; Drones Policy shows it and downloads it after a publish.
- **Format:** keys and the `prefix_rules` shape (`pattern = [{ token = ... }]`, `decision`, `justification`) match the company `requirements.toml` that Codex 0.175 accepts on the review machine. The Codex binary refuses `allow` in requirements and an empty `prefix_rules`, so neither is written.
- **Not verified:** loading an exported file in Codex. Codex reads machine requirements only from `%ProgramData%` (or the policy registry key) and the review machine's file is company-managed, so it was not replaced. The exported file parses as TOML and has the same shape as the accepted one.
- **Decision 4** (section 10) is answered for queen's side: the Owner exports, IT deploys and merges with any existing machine file.

### Step 7 QC record (2026-12-10)

- **Done:** `store.WorkerCodexPolicy` caps a person's policy with the worker's agent role, or locks it; `WorkerCodexPolicyFor` resolves it per session (worker access role, no-tools case, release). The link handler puts it in the `open` frame and refuses an open without one.
- **Done:** applying a policy moved from ant-drones to `ant_codex::policy` (a refactor: the same tests pass, and both real-Codex thread tests pass after the move). ant-worker decodes the policy from `open`, prepares the person's Codex home, launches under the overrides, checks the machine's requirements, and sends every request through `ant_codex::policy::request`.
- **Verified:** queen unit and link tests; ant-worker tests for a missing policy, a thread opened under the policy whatever the request asks, and a looser thread stopping Codex; per-person homes keep rules apart. The real ant-worker binary against queen and a fake Codex opens a session on a locked worker and the thread is told `read-only`.
- **Not done:** signed grants and model calls attributed to the person (slice 4 of `docs/worker-link.md`).
- **Changed policy (2026-12-10):** the hub keeps the policy each session was opened under; at each access recheck the handler resolves it again and ends the person's sessions on the worker whose policy differs, or all of them when `store.NoCodexPolicy` says they have none, with the reason and a `link.policy_changed` audit entry. A lookup failure (database) leaves them running. Tests: hub (only other terms close), handler (a changed policy ends the session, the worker is told, reopening gets the new policy; no policy ends it; a failed lookup does not).
- **At publish:** publishing the Drones policy calls `link.Handler.RecheckPolicies`, which rechecks every open controller connection at once instead of at the person's next request. A person who is not connected (within the resume window) is rechecked when they come back and send a request. Test: a publish that leaves the policy as it was ends nothing; one that changes it ends the session before any request. 
- **At any admin change (2026-12-10):** the router wraps the endpoints that decide access or policy (publish, settings, tool sets, roles, role groups, the default role, a person's roles, granting and revoking worker access) in `rechecking`, which calls `RecheckPolicies` after a successful change. Test over HTTP through the real router: an Owner's publish ends a session with "policy changed", and revoking the worker access ends the reopened one with "access withdrawn", both before the person sends anything; with the wrapper removed the test fails.

### Step 6 record (2026-12-10)

The rollout gate (record the minimum deployed Drones build, check live roles have published policies) was waived: the owner confirmed that no one uses Drones yet, so no older app depends on the legacy fields.

- **Queen:** `/v1/client-config` carries `default_model`, `notice`, `retention_days`, `capture_encryption` and `codex`, or `codex_error`. There is no conversion from the legacy settings any more: without a published release a caller gets `codex_error`. A person with no tool role gets the company's policy locked (read-only, no commands, no network, no web search), the rule ant-drones applied before. The migration preview is gone: Drones Policy shows each scope's published policy, or `store.StarterCodexPolicy` before any release, and the publish note is "What changed". The company settings keep only the default model, the notice and `deny_rules`, which accept connector rules (`mcp(...)`) only, because the gateway enforces those for every app.
- **ant-drones:** `codex_policy.rs` (the legacy conversion) and `codex_rules.rs` are removed. Without `codex` the app does not start Codex. The shared-policy tests that used the legacy constructors moved to `ant_codex::policy` with a v1 policy, and the real-Codex v1 thread test with them.
- **Tool sets:** a tool set's own document (tools, rules, modes, limits, folders, hosts, sandbox, skills) is removed from the store, the API and the admin UI, and migration 00025 drops its column. A tool set is now a name and a description: a role that names one gives people tools, and what Codex may then do is that role's Drones policy.

## 10. Decisions

Settled by the owner on 2026-12-10, as built:

1. **Codex's words only.** Sections 3 and 4 are adopted: the policy uses only what Codex itself enforces, and
   values with no Codex counterpart were dropped (Step 6).
2. **Approvals are company-wide.** Approval policies have no agreed strictness order (`never` keeps every command
   inside the sandbox but asks nobody; `untrusted` asks more often), so they do not combine: every role must use the
   company's approval policy to be published, and a thread whose approval policy differs from the one asked for
   stops. A role that needs another one is a reason to revisit this, not to guess an order.
3. **`default_mode` and `max_steps` are dropped outright.** They left with the legacy fields in Step 6. If Codex
   gains a step limit, it is added as a field in a new policy version.
4. **The `requirements.toml` export is wanted.** An Owner exports it from Drones Policy and IT deploys it, merging it
   with any machine file they already manage (`docs/codex-deployment.md`).
5. **`c15f72a` is superseded.** Its thread check and the refusal of config writes live on in `ant_codex::policy`;
   `CodexPolicy::checked` and the legacy conversion were replaced in Step 3 and removed in Step 6.
