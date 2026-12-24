# Verification · 2026-11-01

## Managed services served through Queen: queen `38fb106` · 2026-12-23

One deploy to `jmagent@192.168.100.13` of `main` after JustLabs-th/ant-queen#31, whose CI passed. Previous version
`e949e3b`. The previous `.env`, `compose.yaml`, `config.yaml`, `infra/` and node registry and a `pg_dump` (taken at
migration 30) are in `~/ant-queen/updates/38fb106/`. Times below are the server's own clock, which is not synchronised
(`NTPSynchronized=no`) and runs about 4 min 35 s slow.

- **What it brings:** which replica, machine, start command and GPUs answered a request, in Requests → Attempts
  (migration `00031_attempt_served_by.sql`, a nullable column); the impact of a start, drain, stop or restart before it is
  sent; the way from an activated service to its provider, alias, access and a first request; an explicit yes to downtime
  before the last replica is rolled back; a wait of up to 5 s before an idle check, without which activation always failed
  with TensorFold; `docs/infrastructure-recovery.md`.
- **Before the switch:** the image IDs on the server equalled the ones built, and the new controller accepted the
  production configuration (`-check`). The controller was switched before the gateway.
- **After the switch (10:11 UTC):** gateway, worker, web and infrastructure on `38fb106`; the migration reached version
  31; `/readyz` and `/admin` 200 on the server and through `https://ant-queen.digitalx.srt`; the admin API 401 without a
  session.
- **13 hours later (23:18 UTC):** no restart, and no `error`, `panic` or `fatal` line in the four logs; `/readyz` and
  `/admin` still 200. One key listed the models 9 times, all 200.
- **Rollback:** `VERSION=e949e3b` and `docker compose up -d`; the added column does not affect the older version. To undo
  the migration as well, restore the dump.
- **First chats (2026-12-24, 00:35 UTC):** none had reached a provider until then. Two streamed chats sent from the
  Playground on production completed with 200 through `spark-qwen4`, with first output after 0.4 s and 2.2 s, and tokens and
  cost recorded. Both were then archived.
- **Not checked:** which replica answered, on production, because `spark-qwen4` is a direct provider and not a pool of the
  controller; the other new pages with an SSO sign-in there; a start, stop or activation, because production has no
  profile.

## Machine capabilities, service commands and key policies: queen `e949e3b` · 2026-12-23

One deploy to `jmagent@192.168.100.13`, built from `git archive e949e3b` (`main` after JustLabs-th/ant-queen#30, whose
CI passed on the same tree), loaded with `docker save | ssh docker load`, switched by `VERSION` in `.env` and
`docker compose up -d`. Previous version `5a49bf3`. The previous `.env`, `compose.yaml`, `config.yaml`, `infra/` and node
registry and a checked `pg_dump` (taken at migration 29) are in `~/ant-queen/updates/e949e3b/`.

- **What it brings:** what Queen may do on each machine, on the Machines pages and in the API; starts, stops and
  restarts that are recorded before they are sent and never repeated by Queen; profiles that must prove their model
  revision and GPUs (`docs/infrastructure.md`); API keys that can follow a policy (migration `00030_key_policy.sql`, a
  nullable column); whom a change affects, guided first setup and pricing; streamed answers captured in batches.
- **Before the switch:** the image IDs on the server equalled the ones built, and the new controller accepted the
  production collector configuration (`-check`).
- **After the switch:** gateway, worker, web and infrastructure on `e949e3b`; the migration reached version 30;
  `/readyz`, `/admin` and `/.well-known/ant-queen` 200 on the server and through `https://ant-queen.digitalx.srt`;
  `/admin/api/me` and the new `/admin/api/infrastructure/capabilities` and `/operations` 401 without a session; no
  `error`, `panic` or `fatal` line in the four logs and no restart in the first two minutes; 19 requests from existing
  keys completed and none failed; the monitored machine's readings continued as online. All 17 keys are still there, none
  with a policy.
- **Rollback:** `VERSION=5a49bf3` and `docker compose up -d`; the added column does not affect the older version. To undo
  the migration as well, restore the dump.
- **Not checked:** the new pages with an SSO sign-in on production; a start, stop or restart, because production has no
  profile; anything of the service commands on a DGX or another real GPU machine (they ran against stand-ins for SSH,
  systemd and `nvidia-smi`, see `deploy/infrastructure/pilot/README.md`). The edge worker `edge-jetson` was offline: it
  last connected on 2026-12-21, and its machine 192.168.89.73 answered neither the server nor this computer.

## ant-drones 0.3.42 and queen `5368fce` · 2026-12-14

**Queen `5368fce`** ("Let a job's owner edit it", PR #25) is deployed: production's `VERSION` is `5368fce`, and a job's
owner can edit it (name, schedule, time zone, prompt, folder, time limit, e-mail).

**ant-drones 0.3.42** is released as `v0.3.42` to `JustLabs-th/ant-code-releases` (repo `ant` at `0d81602` on `main`).
The Owner ran `scripts/release.ps1` themselves, since it reads the signing key; Claude prepared the commits and the
notes and did not touch the key.

- **What it carries since 0.3.41:** workers as places in the chat (the sidebar's Workers section, a worker's past
  chats, rename and archive, the same chat view as for a folder); a Worker jobs page of its own with a form dialog that
  uses the Scheduled page's choices; job editing; a command that exits non-zero is no longer shown red; an approval in
  a worker's chat can be answered. The Workers page is removed.
- **Checked:** before the release, `cargo test --workspace`, `cargo clippy --workspace --all-targets`, `tsc` and the
  22 node tests passed. After it: the release is not a draft and has the installer (168 MB) and
  `latest-enterprise.json` (naming 0.3.42); the installer on GitHub has the same SHA-256 as the one built (`36b42843…`).
- **Tried in Drones (a dev build of the same code) against production:** a worker's chat answered a whole turn; a job
  made on the Worker jobs page and run with Run now ran on `edge-jetson` and completed with the agent's answer and its
  thread recorded; a worker's chat was renamed and archived. `edge-jetson` runs a worker built from the new allow-list
  (previous binary kept as `~/.local/bin/ant-worker.prev`).
- **Not checked:** installing 0.3.42 and an installed 0.3.41 updating itself to it; the same flows in the installed
  app rather than the dev build; the 503 "Request logging is unavailable" that one worker chat got once at 06:43 UTC
  (it did not return; queen does not log why its capture start failed, see `gateway.go`).

## ant-drones 0.3.41 · 2026-12-14

Released as `v0.3.41` to `JustLabs-th/ant-code-releases` (repo `ant` at `ef3ed3a` on `main`: "Version 0.3.41" after
"Bundle Codex 0.175"). The Owner ran `scripts/release.ps1` themselves, since it reads the signing key; Claude prepared
the commits and the notes and did not touch the key.

- **What it carries since 0.3.40:** driving an ant-worker whose Codex runs on queen as the person; worker jobs on the
  Workers page (make, run now with the run followed, pause, runs and answers, webhook secret); queen's address from a
  machine's `queen.toml`; the worker's method allow-list; Codex 0.175 (the package's SHA-256 matches OpenAI's release).
- **Checked:** before the release, `cargo test --workspace`, `cargo clippy --workspace --all-targets`, `tsc` and the 17
  node tests passed. After it: the release is Latest with the installer (168 MB) and `latest-enterprise.json`; the
  installer's SHA-256 on GitHub equals the one built (`4bc087ac…`); the manifest names 0.3.41, the release's own URL
  and a signature; the installer downloads (200).
- **Not checked:** installing 0.3.41, and an installed 0.3.40 updating itself to it; the Workers and Jobs pages in the
  installed app against production.

## Production setup for the edge worker · 2026-12-14

Changes made through the Admin API as the Owner (in their Chrome, signed in), no deploy:

- **First Drones Policy published.** Production had none, so no worker session, job or Drones on a person's machine
  could get a Codex policy. The starter for the company and the roles `Administrator` and `user`: `workspace-write`,
  approvals `on-request`, network off, web search off, commands on, no rules, no instructions. Decision note recorded
  with the release.
- **edge-jetson re-enrolled with agent role `Administrator`.** A worker's agent role is set only at enrollment, so the
  edge machine (192.168.89.73) enrolled again as `wk_ma7kia5b3t6lifhp` (same home, Codex and folder; the service
  restarted on the new credential) and the old `wk_6wgwkdx26oya5ytw` was revoked. The Owner's own access is granted
  by label `edge-jetson`, so it covers the new worker.
- **Checked:** the new worker online with agent role `Administrator`, the old one revoked and offline, the release
  active. Not checked: a session or a job on the new worker from a person's Drones.

## Worker jobs: queen `1f411a6` · 2026-12-11

One deploy to `jmagent@192.168.100.13`, built from `git archive 1f411a6` (the head of JustLabs-th/ant-queen#24 after its
CI passed), loaded with `docker save | ssh docker load`, switched by `VERSION` in `.env` and `docker compose up -d`.
Previous version `8cfd821`. The previous `.env`, `compose.yaml` and `config.yaml` and a gzip-tested `pg_dump` (taken at
migration 27) are in `~/ant-queen/updates/1f411a6/`.

- **What it brings:** worker jobs (`docs/worker-jobs.md`): migration `00028_jobs.sql` (`jobs`, `job_runs`), the runner
  and the scheduler in the gateway, the signed webhook, `/v1/jobs` for people, e-mail after a run, the Admin API and
  the Jobs table on the Workers page; and the fix that ends a closed session (revoking its token) before the worker
  hears it.
- **After the switch:** gateway, worker and web on `1f411a6`; the migration reached version 28 and both tables exist;
  `/readyz`, `/admin` and `/.well-known/ant-queen` 200 on the server; `/v1/jobs` and `/admin/api/jobs` 401 without
  credentials; no `error`, `panic` or `fatal` line in the gateway or worker log in the first minutes; the edge
  machine's worker `wk_6wgwkdx26oya5ytw` reconnected after the restart, and `https://ant-queen.digitalx.srt/readyz` is
  200 from it.
- **Rollback:** `VERSION=8cfd821` and `docker compose up -d`; the new tables do not affect the older version. To undo
  the migration as well, restore the dump.
- **Not checked on production:** making or running a job (no job exists yet), the e-mail after a run, and a webhook
  through the production proxy. The end-to-end run on a test queen is in `docs/worker-jobs.md`, slice 6.

## Workers on Codex: queen `8cfd821` · 2026-12-11

One deploy to `jmagent@192.168.100.13`, built from `git archive 8cfd821` (`main` after JustLabs-th/ant-queen#23), loaded with `docker save | ssh docker load`, switched by `VERSION` in `.env` and `docker compose up -d`. Before it, the server ran `d26c7c2` (slices 2 and 3 of `docs/worker-codex.md`, deployed on 2026-12-10 without a record here). The previous `.env`, `compose.yaml` and `config.yaml` and a gzip-tested `pg_dump` are in `~/ant-queen/updates/8cfd821/`.

- **What it brings:** what each worker is for (migration `00027_worker_instructions.sql`, an Instructions panel on Workers), the `queen.toml` export for IT (Drones Policy → Export for IT, `GET /admin/api/settings/queen-file`), and the worker-link docs as built.
- **After the switch:** gateway, worker and web on `8cfd821`; the migration reached version 27 and `workers.instructions` exists; `/readyz`, `/admin` and `/.well-known/ant-queen` 200 on the server; `/admin/api/settings/queen-file` and `/admin/api/workers` 401 without a session; no `error`, `panic` or `fatal` line in the gateway or worker log in the first minutes; `https://ant-queen.digitalx.srt/readyz` 200 from the edge machine 192.168.89.73.
- **Rollback:** `VERSION=d26c7c2` and `docker compose up -d`; the added column does not affect the older version. To undo the migration as well, restore the dump.
- **Not checked:** the new pages with an SSO sign-in on production, the exported `queen.toml` (it names `public_url`), and a worker connecting to production.

## Shell sandbox, Company defaults, queen `51bba8c` and ant-drones 0.3.27 and 0.3.28 · 2026-12-02

Three things on the same day, after the 0.3.26 section below: a bug-fix release, a sandbox for the shell tool, and a deploy of the queen side of it.

- **ant-drones 0.3.27** (`v0.3.27`, signed installer 33.7 MB). The owner's commit `172b35a` (shell output no longer dropped when a PowerShell script ends in `exit`; the agent is nudged after 3 failed shell calls and stops after 8; the read-only nudge comes after 20 steps; `shell_output`'s `until` is literal) plus `e9239bf` "Version 0.3.27". `cargo test -p ant-core -p ant-engine` passed (279 in ant-core) before the build, and the build log shows `ant-app`, `ant-core` and `ant-engine` compiled as 0.3.27. While bumping the version, `cargo update --workspace` moved `ant-core`'s `zip` from 7.3.0 to 4.6.1; that was undone and only the four crate version lines in `Cargo.lock` were changed, so the dependencies of 0.3.26 stay as released.
- **Shell sandbox (ant-drones 0.3.28, `v0.3.28`, installer 33.7 MB, commits `d725bde` and `6694b55`).** A new crate `ant-sandbox` runs the shell tool's PowerShell at **Low integrity** (it can read files and use the network, but cannot write outside the folders prepared for it) or in an **AppContainer** (only the prepared folders, no network, no other files). The app starts a copy of itself with `--ant-sandbox`, which creates the restricted process with the same output pipes, in a job that ends it if the launcher dies. The mode comes only from ant-queen's `/v1/client-config` (`sandbox`, `sandbox_readable`); a settings file that names a sandbox is refused, so a person cannot set or change it. If the sandbox cannot be set up the agent is not built and the shell is off, and a value this build does not know is taken as the strictest. Folders are prepared once with `icacls` (a Low label, or an access entry for the container) and recorded in `~/.ant/sandbox-prepared.json`; commands get their own temp folder `~/.ant/sandbox-temp`.
- **What was tried first (spike, outside the repo, on this one Windows 11 machine).** Job object alone: no file or network limit. Low integrity: writes outside refused; reads and network still allowed; `cargo`, `git`, `python`, `node` ran; the MSYS tool `whoami` failed. AppContainer: writes outside, reading outside files and the network all refused; `cargo`, `python`, `node` could not start because they live under the person's profile, and `git` gave no output. Low integrity at first could not create files in a folder that an AppContainer entry had been added to; it worked in a fresh folder, so the two modes should not be switched on one folder.
- **Tests against the real operating system** (`crates/ant-cli/tests/sandbox.rs`, 5 pass): output, stderr and exit code survive; at Low integrity a new file and an edit of an existing file in the workspace work, a write outside is refused, and reading a file outside and a loopback connection still work (the test states that); in an AppContainer the workspace is writable and a write outside, a read outside and a connection are all refused; the launcher exits 125 on arguments it does not understand; and killing the launcher ends the command it started. `cargo build` of a small crate, `git init`/`add`/`commit`, `python`, `node` and `npm --version` were run once at Low integrity by hand and worked after the temp folder was added; before that the linker failed because it writes to `%TEMP%`. Unit tests cover the quoting of the command line, the arguments, the modes and the settings. `cargo test --workspace` (all pass) and `cargo clippy --workspace --all-targets` (no warnings) were run before the 0.3.28 build, and the build log shows the five crates compiled as 0.3.28.
- **queen `51bba8c`** (previous `0f2b426`; rollback `VERSION=0f2b426`; the previous `.env` and `compose.yaml` are in `~/ant-queen/updates/51bba8c/`). No migration, so no dump. Settings → **Company defaults** (was "Ant Code") has a "Shell sandbox" for everyone, grouped as Starting point, Limits for everyone and What people are told; **Conversation logs** (was "Conversations"); a tool set has a sandbox mode and the folders an AppContainer may read. The company's sandbox is the floor: a tool set can ask for a stricter mode, never a weaker one, and a person with several roles gets the strictest. Checked after the deploy: gateway, worker and web on the new tag, `/readyz`, `/admin` and `/.well-known/ant-queen` 200, no `error`, `panic` or `fatal` line in any of the three logs for the first two minutes, `HTTPS_PROXY` and `NO_PROXY` still in the gateway's environment, and the new Settings text present in the web image. Locally, before the deploy, the page was opened in a browser against a throwaway PostgreSQL and saving "Low" stored `low` through the real API; `go build`, `go vet`, the new unit tests (`BuildClientConfig`, tool set merge and validation) and `pnpm typecheck` pass, and the integration tests pass except the four that already failed on Windows.
- **Repositories.** ant: `main` and `release-0.3.26` are both at `6694b55` and pushed; `hardening-0.3.20` has one commit (`642727d`) whose change is already in `main` (`git cherry`). queen: `main` is `51bba8c`, pushed. The remote branch `claude/beautiful-mayer-6guxch` ("Redesign the admin console around the Amber design", 19 files) was not merged: it predates the Roles and Tool sets pages and was not part of this work.
- **Not changed on production.** The sandbox is **off** there: Company defaults and every tool set are unchanged, so nobody is sandboxed until an Owner chooses a mode. "Low" was saved only in the throwaway database used for the browser check.
- **Side effects on the machine the tests ran on (this computer, not a server).** The tests created the AppContainer identity `ant.code.sandbox` in Windows and changed permissions on temporary folders. An experiment that added a pass-through entry for the container on `%LOCALAPPDATA%\Temp` was removed again (checked afterwards), and the test profile `ant.sandbox.spike` was deleted. A first attempt to give the container pass-through on every folder above a workspace made `icacls` run for minutes on `AppData\Local` and was dropped.
- **Limits.** Windows only; on other systems a company sandbox turns the shell off. The shell tool only: `write_file` and `edit_file` run inside the app and rely on the permission policy, and hooks and MCP servers are not sandboxed. AppContainer: PowerShell cannot make the workspace its location, so a relative path in a PowerShell cmdlet is taken from the drive root (git and cargo use the process's own directory and are not affected); tools under the person's profile (cargo, python) need their folders in `sandbox_readable`, which was not tried with a real toolchain. Low integrity does not hide files or cut the network. At Low integrity a command cannot write outside the workspace, so `npm install`, `cargo` fetching crates and `pip install` that write caches or packages elsewhere are expected to fail; this was **not tested** and there is no list of cache folders that may be written. A sandboxed command's directory change does not carry over to the next call. Permissions on a project folder are changed once and kept; there is no command to undo them, and a large repository was not tried. An empty `network.hosts` means no limit, unlike `docs/worker-roles.md`.
- **Not checked.** 0.3.27 and 0.3.28 installed and run in the app, and auto-update from 0.3.26; a real person signed in with a sandbox set by queen; the model list reloading in the running app; the new Settings page on production; a phone-width screen. `additional_directories` in the person's own settings file (released in 0.3.26) still lets a person add folders, which the central-control rule would remove; that is undecided.

## Folders, hosts and outside paths: queen `0f2b426` and ant-drones 0.3.26 · 2026-12-02

One deploy to `jmagent@192.168.100.13` (built from `git archive HEAD`, loaded with `docker save | ssh docker load`, `VERSION` in `.env`, `docker compose up -d`) and one release. No migration, so no database dump; the previous `.env` and `compose.yaml` were kept as `env.before` and `compose.before` in `~/ant-queen/updates/0f2b426/`.

- **queen `0f2b426`** (previous `3fd530f`; rollback `VERSION=3fd530f`). `/v1/client-config` now also sends `paths` (folders the tool set lets the agent work in) and `network_hosts` (the only hosts web requests may reach); both are empty when no tool set names any. The answer is built by `store.BuildClientConfig`, a function of values with its own unit tests, not in the handler. The store depends on a `Sealer` interface instead of `capture.Cipher`. After the deploy: gateway, worker and web on the new tag, `/readyz`, `/admin` and `/.well-known/ant-queen` 200, no `error`, `panic` or `fatal` line in the gateway log for the first two minutes, and `HTTPS_PROXY` and `NO_PROXY` present in the gateway's environment.
- **ant-drones 0.3.26** (repo `ant`, branch `release-0.3.26`, pushed as a new branch; `main` was merged and pushed later the same day, see the section above). Released as `v0.3.26` to `JustLabs-th/ant-code-releases` (signed installer 33.7 MB and `latest-enterprise.json`). It carries, besides earlier unreleased commits from this branch: the model list reloads when the company's list changes; `additional_directories` in the person's own settings and the tool set's `paths` count as part of the workspace; reads outside the folders, and shell commands that name a path outside them, ask even in auto mode; the tool set's `network.hosts` limits `web_fetch`; and subagents get the parent's whole policy configuration (before, they ignored the extra folders and the host list, so a subagent could fetch from a host its parent was refused).
- **Found while looking into a 502 on `deepseek-flash`:** the model was configured correctly (name, 1M context and 384K output match DeepSeek's table). Every provider call ended in `transport_error` after 10 s because the server has no direct internet: `curl` to `api.deepseek.com`, `www.google.com` and `api.openai.com` all timed out. The organisation's proxy at `192.168.75.10:8080` answers 407, so it needs a login. The owner added `HTTPS_PROXY` (with the login) to `~/ant-queen/.env` themselves; Claude added only a commented placeholder and `NO_PROXY=localhost,127.0.0.1,192.168.0.0/16,.srt`, and did not read the login.
- **Local checks:** `cargo test -p ant-core -p ant-engine` (276 core tests, 21 and 37 in the engine suites) and `cargo clippy --workspace --all-targets` clean; `go build`, `go vet`, the new store unit tests, and the integration tests for client-config, roles and tool sets against a throwaway PostgreSQL. Four integration tests still fail on Windows as before (`TestCaptureEncryptionSetting`, `TestInferenceCaptureArchiveAndOptionalAuth`, `TestRotationCatalogAndRetention`, `TestSettlementIsIdempotentAndRecoveryChargesUnknown`); they were not re-run on the old code this time.
- **Not checked:** the 0.3.26 installer installed, and auto-update from 0.3.25; a real person with a tool set that has `paths` or `network.hosts`, in the app (the tests cover the policy and the client-config answer, not a subagent running end to end); whether `deepseek-flash` now answers through the proxy (the owner has not reported it); the model list reloading in the running app; the shell-path check against real commands people use, which may ask more often than expected (`/tmp`, paths of other folders). The shell check reads the command text and is not a sandbox: a path built with a variable or `cd ..` is not seen. An empty `network.hosts` means no limit, which differs from `docs/worker-roles.md` ("empty means none").

## Tool set editor and ready-made removal deploys · 2026-12-01

Four web-facing deploys to `jmagent@192.168.100.13` after the roles release, each built from `git archive HEAD`, loaded with `docker save | ssh docker load`, and switched by `VERSION` in `.env` followed by `docker compose up -d`. None has a migration, so no database dump was taken; each kept the previous `.env` as `env.before` in `~/ant-queen/updates/<tag>/`. After each: gateway, worker and web on the new tag, `/readyz`, `/admin` and `/.well-known/ant-queen` 200, no `error` lines in the gateway or worker log for the first two minutes.

- **`e30975b` · tools as a checklist** (Settings → Tool sets: Tools allowed and Tools denied list the 20 tools ant-drones ships, grouped, with an "Other" box for patterns such as `github__*`). Previous: `fe49159`. Also records the roles and client-config deploys in this file.
- **`e19ae60` · tools as a table** (a checkbox per tool, a select-all header, and "Allow all tools", which stores `*` and dims the rows; Tools denied has no such switch). Previous: `e30975b`. Checked in a browser against a throwaway PostgreSQL: one tick gave `read_file`, the header gave all 20, clearing gave nothing, Allow all gave `*` with the rows disabled.
- **`3a76d80` · ready-made roles and tool sets can be removed** (they still cannot be changed, only copied; a tool set stays while a role uses it; the default role stays until another is chosen; deleting a role deletes its group bindings). New integration test `TestReadyMadeRolesAndToolSetsCanBeRemoved`; the test that said a ready-made role could not be deleted now says the default role cannot. Previous: `e19ae60`.
- **`3fd530f` · spacing on the Roles and Tool sets pages** (`split-fields` had no style, so fields inside it ran together; taller rows and spaced buttons in the two lists; a gap in the tool checklist and the inline forms). Previous: `3a76d80`. Rollback of any of these: `VERSION=<previous>`.
- **Production state afterwards** (read-only query, not a change by Claude): the ready-made roles and tool sets were removed by an Owner through the console. Roles left: `Administrator` and `user`, both on tool set `member`; tool sets left: `member`; bindings `admin` → `Administrator` and `ai-user` → `user`.
- **Local checks before each deploy:** `pnpm typecheck` and the pages in a browser against a throwaway PostgreSQL; for `3a76d80` also `go build`, `go vet` and the store and integration tests for roles, tool sets, console and settings.
- **Owner testing:** on 2026-12-01 the owner reported that they had tested everything listed above and in the roles section below (the Roles and Tool sets pages, the tool checklist and table, removing the ready-made roles and tool sets, and the drones 0.3.25 tool set limits) and found no bug. This is the owner's report; Claude did not watch it, and which cases were tried was not itemised.
- **Not checked by Claude:** saving a tool set from the table form, and editing an existing one (such as `member`); the pages on a phone-width screen and the People page after the spacing change; any of this against the real Keycloak; `go test -race`. The tool list in the checklist is kept by hand in `web/src/components/roles.tsx` and must follow the tools ant-drones ships.

## Roles, client-config tool sets and ant-drones 0.3.25 · 2026-12-01

Two deploys to `jmagent@192.168.100.13`, each built from `git archive HEAD`, loaded with `docker save | ssh docker load`, and switched by `VERSION` in `.env` followed by `docker compose up -d`. Each kept the previous `.env` as `env.before` and a gzip-tested `pg_dump` in `~/ant-queen/updates/<tag>/`.

- **`6742daf` · Roles** (a Role carries a Tool set, policies and console access; groups and people map to roles; one default role, empty by default). Migrations `00021_roles.sql` and `00022_drop_access_groups.sql`, version 22 confirmed on the server. Dump `updates/6742daf/`. The migration turned the old settings and policy groups into roles on production data: `queen-owner` for group `admin`, `queen-admin` for `ant-queen-admin`, and `ai-user` for `ai-user`. Rollback: restore the dump, then `VERSION` to the previous tag (the migration has a Down, but the dump is the safe path).
- **`fe49159` · tool set in `/v1/client-config`** (the person's merged Tool set is added to the deny rules, modes, step limit, instructions and a `tools` allow/deny list; a person with no Tool set gets `deny: ["*"]`; keys without a person are unchanged). No migration. Dump `updates/fe49159/`. Rollback: `VERSION=6742daf`.
- **Behavior change to expect:** anyone who does not match group `admin`, `ant-queen-admin` or `ai-user` can no longer enter the console (they were Viewer before), and the migrated `ai-user` role has only the `reader` Tool set until an Owner changes it.
- **ant-drones 0.3.25** (repo `ant`, commits `efab55b`, `3701d61`, `035ee8f`, pushed): signs in through queen's endpoints and limits the agent, and its subagents, to the tools the Tool set permits. Released as `v0.3.25` to `JustLabs-th/ant-code-releases` (signed installer 33.6 MB and `latest-enterprise.json`).
- **Local checks:** `go build`, `go vet`, `pnpm typecheck`, the integration tests against a throwaway PostgreSQL (new `roles_test.go`, and `TestRolesMigrationKeepsWhatGroupsHad` with production-shaped data), and the Roles pages in a browser. Four archive tests still fail on Windows with a directory-sync error that predates this work. In `ant`, two tests fail on unchanged code as well (`agent::tests::prunes_old_tool_results_when_context_is_large`, `protocol_tests::every_request_in_the_code_is_documented_and_the_other_way_round`).
- **Not checked:** the roles pages and the tool set against the real Keycloak; the 0.3.25 installer installed and signed in against production queen; auto-update from an installed older drone. Tool set fields still not applied by drones: allow rules, folders, web hosts, skills, always-ask, shell timeout, largest file size. Workers do not get the tool set yet (they need a signed grant). `go test -race` was not run.

## SSO settings, sign-in claims and queen sign-in deploys · 2026-11-30

Three deploys to `jmagent@192.168.100.13` the same day, each built from `git archive HEAD`, loaded with `docker save | ssh docker load`, and switched by `VERSION` in `.env` followed by `docker compose up -d`. Each kept the previous `.env` as `env.before` in `~/ant-queen/updates/<tag>/`. After each: gateway, worker and web on the new tag, `/readyz` 200, `/admin` 200, no errors in the gateway or worker log, and `/.well-known/ant-queen` still naming the existing issuer.

- **`bfc9d53` · editable SSO settings** (Settings → Single sign-on: issuer, client ID, client secret sealed in the database, audience, desktop client, groups claim; saving checks the provider first, takes effect without a restart, "use the config file's values" goes back). Previous version: `b21147c`. No migration, so no dump. Rollback: `VERSION=b21147c`. `/admin/api/settings` answers 401 without a session.
- **`045a051` · your sign-in claims** (Settings → Roles → "Your sign-in": the groups queen read, the claims that could hold groups, a role preview). Migration `00018_user_claims.sql` (`users.last_claims`, `last_claims_at`), version 18 confirmed on the server. Dump `updates/045a051/pre-deploy-gateway.sql.gz` (gzip test passed). Rollback: `VERSION=bfc9d53`; the added columns do not affect the older version. A person has no snapshot until they sign in again.
- **`1b8579b` · sign tools in through queen** (device-code flow at `/auth/device`, `/auth/token`, `/auth/revoke`; queen issues opaque `qa_`/`qr_` tokens after checking that the person's groups match an access policy; design in `docs/login-broker.md`). Migration `00019_device_login.sql` (`device_grants`, `login_tokens`), version 19 confirmed. Dump `updates/1b8579b/pre-deploy-gateway.sql.gz` (gzip test passed). Rollback: `VERSION=045a051`. Checked after deploy: `/auth/device/verify` 200, `POST /auth/device` without a client 400, discovery lists the new endpoints. The installed ant-drones 0.3.23 reads only `issuer` and `client_id` from discovery, so it still signs in with the identity provider directly and is not affected.
- **Local checks before each deploy:** `go build`, `go vet`, `pnpm typecheck`, and the integration tests against a throwaway PostgreSQL, including `tests/integration/sso_settings_test.go` (switching the provider live, wrong secret and unreachable issuer refused, secret never returned, owner-only, claims and role preview) and `device_login_test.go` (the whole device flow with a mock identity provider, refresh, revoke, no-policy refusal, open-redirect refusal). The full suite passes except four archive tests that fail on Windows with a directory-sync error that predates this work. `go test -race` was not run (no cgo on the build machine).
- **Not checked:** any of these pages or flows against the real Keycloak (needs an SSO sign-in the build session cannot do); the device flow end to end with a real browser; a client that uses the new endpoints (none exists yet).

## SSO settings page deploy · 2026-11-30

- Deployed `b21147c` (Settings → Single sign-on, read-only) to `jmagent@192.168.100.13`. Previous version: `482ae93`. The page shows the issuer, client ID, redirect URI, token audience, desktop client ID, groups claim and discovery URL; `/admin/api/settings` returns only whether a client secret is set, never its value.
- Gateway and web images `ant-queen-gateway:b21147c` and `ant-queen-web:b21147c` were built from `git archive HEAD` and loaded with `docker save | ssh docker load`. The previous `.env` is kept as `env.before` in `~/ant-queen/updates/b21147c/`. Rollback: set `VERSION=482ae93` in `.env` and run `docker compose up -d`.
- After `docker compose up -d`: gateway, worker and web run `b21147c`, `/readyz`, `/admin` and `/.well-known/ant-queen` return 200, no errors in the gateway or worker log. No schema migration, so no database dump was taken. Local checks: `go build`, `go vet`, `pnpm typecheck`, and the page in a browser against a throwaway PostgreSQL with SSO off (values showed "Not set").
- Not checked: the page with the real Keycloak values (needs an SSO sign-in), and the response body of `/admin/api/settings` on the server.

## Worker link deploy · 2026-11-30

- Deployed `482ae93` (worker link relay, migration `00017_workers.sql`, Workers page in the Admin UI) to `jmagent@192.168.100.13`. Previous version: `2d6863b`. Gateway and web images `ant-queen-gateway:482ae93` and `ant-queen-web:482ae93` were built from `git archive HEAD` and loaded with `docker save | ssh docker load`.
- Before the switch: PostgreSQL dump `~/ant-queen/updates/482ae93/pre-deploy-gateway.sql.gz` (gzip test passed), `env.before`, and a copy of `compose.override.yaml`. The web-only override (`ant-queen-web:2d6863b-srt`) was moved to `updates/482ae93/compose.override.yaml.removed`, because the SRT login label is now in the source and `VERSION` selects both images. Rollback: set `VERSION=2d6863b` in `.env` and run `docker compose up -d`; to get the SRT web image back, restore the override file.
- After `docker compose up -d`: gateway, worker and web run `482ae93`, the migration reached version 17, `workers` exists and is empty, `/readyz` 200, `/admin` 200, `/admin/api/workers` and `/v1/link/control` 401 without credentials, no errors in the gateway or worker log.
- Local checks before the deploy: relay unit and handler tests, the link integration tests against a throwaway PostgreSQL, `pnpm typecheck`, and the Workers page in a browser (enrollment token, grant form). `go test -race` was not run (no cgo on the build machine), and four archive integration tests fail on Windows with a directory-sync error that predates this change.
- Not checked: a WebSocket through the production proxy (nginx/Coolify question still open), an SSO sign-in to the Workers page, and a real worker connecting; none exists yet.

## send_as_me guidance deploy · 2026-11-30

- Deployed `2d6863b` to `jmagent@192.168.100.13`: the `send_as_me` guidance in the `email__send` tool description (`internal/gateway/email.go`) and the reworded default-sender help text in Settings → Email. Previous version: `c387b0b`.
- Gateway and web images `ant-queen-gateway:2d6863b` and `ant-queen-web:2d6863b` were built from `git archive HEAD` and loaded with `docker save | ssh docker load`. The previous `.env` is kept as `env.before` in `~/ant-queen/updates/2d6863b/`. Rollback: set `VERSION=c387b0b` in `.env` and run `docker compose up -d`.
- After `docker compose up -d`: gateway, worker and web run `2d6863b`, `/readyz` 200, `/admin` 200. No schema migration, so no database dump was taken. Local checks before the deploy: the email integration tests passed against a throwaway PostgreSQL, and `pnpm typecheck` passed.
- Not checked: sending a real mail with the new description, and the Settings → Email page on the server.

## App icon deploys · 2026-11-27

- Before these, `ea06d12` (default sender for e-mail, migration `00016_email_default_sender.sql`) was running on `jmagent@192.168.100.13`: gateway, worker and web on that tag, `/readyz` 200, the stored row showed `allow_send_as_user=t` and `default_sender=system`.
- `45d91eb` added `web/src/app/icon.png` (generated with Codex, resized to 512×512, 240 KB), which Next serves as the favicon. Only the web image was built, from `git archive HEAD`, and loaded with `docker save | ssh docker load`. The gateway code was unchanged, so its existing image was tagged `ant-queen-gateway:45d91eb` on the server, because `VERSION` in `.env` selects both images. After `docker compose up -d`: `/readyz` 200, and the `/admin` page links `/admin/icon.png`, which returned 200, `image/png`, 242,721 bytes.
- `c387b0b` replaced the hexagon brand mark in the console rail and on the sign-in page with that icon (28 px and 56 px). Same procedure: web image built and loaded, gateway image re-tagged. After the switch: gateway, worker and web run `c387b0b`, `/readyz` 200, `/admin` 200. Rollback: set `VERSION=45d91eb` (or `ea06d12`) in `.env` and run `docker compose up -d`; the previous `.env` is kept as `env.before` in `~/ant-queen/updates/<tag>/`.
- No schema migration in either deploy, so no database dump was taken. Local checks: `pnpm typecheck` and `pnpm build` passed.
- Not checked: how the icon looks in a browser tab, in the console rail or on the sign-in page. The SSO sign-in could not be done from the build session, and no browser screenshot was taken.

## Email tool deploy · 2026-11-27

- Deployed commit `6e82d06` (built-in `email__send` tool) to `jmagent@192.168.100.13`: gateway and web images `ant-queen-gateway:6e82d06` and `ant-queen-web:6e82d06`, built from `git archive HEAD` and loaded over `docker save | ssh docker load`. Previous version: `VERSION=94fe474`; its images remain on the server for rollback.
- Before the switch: PostgreSQL dump `~/ant-queen/updates/6e82d06/pre-deploy-gateway.sql.gz` and a copy of the previous `.env` as `env.before` in the same directory.
- After `docker compose up -d`: gateway, worker and web run the new image; `GET /readyz` returned 200 and the gateway log shows `gateway listening` with no errors. The migrate container exited normally; this change adds no schema migration.
- The tool is off on this server: the `email:` section (HTTP transport, `http://srt00sv016:7000/api/email`) is not yet in its configuration and no mail API token has been set. No mail was sent and no policy grants the `email` connector. Not checked after deploy: sending through the real mail API, and the admin UI's built-in connector list.

## Desktop SSO People fix · 2026-11-16

- Reproduced with `TestDesktopSSOSignInAppearsInPeople`: a valid desktop token could load models while `/admin/api/users` returned `200 []`.
- Human bearer authentication now shares browser user provisioning. The regression covers appearance without an inference policy, service-client exclusion, preserving the existing SSO key and revoke state, owner association and browser/desktop deduplication.
- Linux Docker verification against an isolated PostgreSQL container passed `go test -race ./... -count=1`, `go vet ./...` and a production Linux gateway build. The full Windows run encountered an unrelated directory-sync failure in archive integration tests; targeted SSO tests passed on Windows.
- Deployed the gateway binary to `jmagent@192.168.100.13` as `ant-queen-gateway:people-fix-20261116-1`; readiness passed. Previous image: `ant-queen-gateway:af24960-d1`. Compose backup: `/home/jmagent/ant-queen/compose.yaml.before-people-fix-20261116-1`. No schema migration was needed.
- The user confirmed that the Enterprise user now appears in People on the deployed server. Historical requests are not backfilled with owners.

Verified locally with Go 1.26.10, PostgreSQL 17, Redis-compatible miniredis, Node 24, Next.js 16.4.3 and Chromium. All provider traffic used fixtures; no paid LLM requests were made.

| Check | Observed result |
|---|---|
| `TEST_DATABASE_URL=… go test -race ./...` | 29 tests/subtests passed; the opt-in browser-fixture test is skipped in the normal run |
| `go vet ./...` | Passed |
| `go build ./cmd/...` | Passed |
| `go mod verify` | All modules verified |
| `pnpm typecheck` | Passed |
| `pnpm build` | Optimized production build passed |
| Playwright production UI flow | 1 test passed, using newly started backend fixture and standalone Next server |
| Docker Compose config | Validated with `docker compose … config --quiet` |
| `govulncheck` v1.9.0 | No reachable vulnerabilities found; three advisories in required modules were reported as not called by this code |
| `pnpm audit --prod` | No known vulnerabilities found |

## Tested behavior

- OpenAI and Anthropic JSON responses and SSE, model alias normalization, tool request/response conversion and streamed arguments including empty objects.
- Optional SSO: open Admin works without accounts; enabled OIDC rejects anonymous requests and verifies state, nonce and PKCE with a signing IdP fixture.
- SSO account provisioning, Admin/Viewer/payload permissions, immediate permission changes and local session invalidation on logout.
- Gateway key authentication, model permissions, rotation, revocation and browser mutation/origin restrictions.
- RPM limits, unavailable Redis failing closed, simultaneous budget reservations, idempotent settlement and conservative recovery of interrupted requests.
- Full encrypted client/upstream capture, SSE ordering, captured provider retry attempts, archive readback, retention, filesystem traversal rejection and S3 SDK round trip against an HTTP fixture.
- Initial capture failure blocks upstream execution; archive failure preserves the database journal; incomplete streams and client cancellation record incomplete usage/state.
- Browser: anonymous Admin → create key → send completion → inspect request/response → rotate key → reject old token → revoke key → audit event. Desktop/mobile screenshots were inspected, with no page errors or mobile page overflow.
- UI review: server-side authorization remains authoritative, independent dashboard requests are parallel, effects cancel obsolete fetches, payloads load on demand, inputs have labels and rendered payload text is escaped.

## Not verified against external systems

- Real OpenAI/Anthropic accounts and their selected models/prices: operator credentials and model configuration are intentionally unset.
- Organization IdP and real S3 deployment: only protocol fixtures were used.
- A real Redis server: atomic Lua behavior was exercised using miniredis, not a live Redis deployment.
- Docker image build/start: the host Docker daemon was unavailable. Compose syntax/config was validated; containers were not launched.
- CI workflow: written to reproduce the local checks, but not executed on GitHub.
- Performance/load characteristics and invoice-grade reconciliation: no benchmark or provider invoice reconciliation was performed.

See architecture.md for capture bounds, estimated budget accounting and retention semantics. This verification is a local Phase 1 implementation check, not a claim of production certification.

## Workspace enhancements

The following additions were verified against the local mock-provider preview:

- Go race tests and vet passed with new analytics tests for range/model/key filters, catalog exclusion, zero-filled empty buckets and real streaming first-output timestamps.
- Seven frontend unit tests passed: fragmented UTF-8/CRLF SSE, incomplete stream detection, tool argument assembly, captured-conversation reconstruction, lossless capture-byte decoding, malformed draft rejection and gateway error handling.
- Three browser flows passed: existing key/inference/payload/rotation flow; Playground → Inspector conversation/attempts/timing → replay draft → analytics; function arguments/tool results and Escape-to-close behavior.
- TypeScript typecheck and optimized Next production build passed. Desktop/mobile screenshots were inspected, including the native Inspector drawer and responsive Overview/Playground layouts.
- Visual inspection found the single-sample latency case: the chart now renders isolated samples as dots and resets its inspected bucket when a new dataset arrives, retaining missing-data gaps.
- Preview schema was preserved during backend reload, and migration 3 adds request operation/first-output fields without deleting request records. The public preview continues on port 18080 with simulated providers and optional SSO disabled.

Playground credentials remain in component memory; copied cURL uses an environment variable. Opening a captured request in Playground does not send it until Run is pressed. No paid model calls, external IdP changes or production deployment were performed.
## 2026-11-30 SRT sign-in

- Production web runs `ant-queen-web:2d6863b-srt`, built from deployed revision `2d6863b` with the login label changed to SRT. The host's `compose.override.yaml` selects only the web image.
- An anonymous browser confirmed the SRT link, no password form, and navigation to Keycloak. Keycloak confirmed that `/Digital Transformation/FA` inherits `ant-queen-admin` through the shared `admin` role. An authenticated FA session was not exercised.
- To roll back the web release, move the web-only override out of the Compose directory and recreate the web service from the original Compose file.

