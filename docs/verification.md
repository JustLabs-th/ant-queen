# Verification · 2026-11-01

## Tool set editor and ready-made removal deploys · 2026-12-01

Four web-facing deploys to `jmagent@192.168.100.13` after the roles release, each built from `git archive HEAD`, loaded with `docker save | ssh docker load`, and switched by `VERSION` in `.env` followed by `docker compose up -d`. None has a migration, so no database dump was taken; each kept the previous `.env` as `env.before` in `~/ant-queen/updates/<tag>/`. After each: gateway, worker and web on the new tag, `/readyz`, `/admin` and `/.well-known/ant-queen` 200, no `error` lines in the gateway or worker log for the first two minutes.

- **`e30975b` · tools as a checklist** (Settings → Tool sets: Tools allowed and Tools denied list the 20 tools ant-drones ships, grouped, with an "Other" box for patterns such as `github__*`). Previous: `fe49159`. Also records the roles and client-config deploys in this file.
- **`e19ae60` · tools as a table** (a checkbox per tool, a select-all header, and "Allow all tools", which stores `*` and dims the rows; Tools denied has no such switch). Previous: `e30975b`. Checked in a browser against a throwaway PostgreSQL: one tick gave `read_file`, the header gave all 20, clearing gave nothing, Allow all gave `*` with the rows disabled.
- **`3a76d80` · ready-made roles and tool sets can be removed** (they still cannot be changed, only copied; a tool set stays while a role uses it; the default role stays until another is chosen; deleting a role deletes its group bindings). New integration test `TestReadyMadeRolesAndToolSetsCanBeRemoved`; the test that said a ready-made role could not be deleted now says the default role cannot. Previous: `e19ae60`.
- **`3fd530f` · spacing on the Roles and Tool sets pages** (`split-fields` had no style, so fields inside it ran together; taller rows and spaced buttons in the two lists; a gap in the tool checklist and the inline forms). Previous: `3a76d80`. Rollback of any of these: `VERSION=<previous>`.
- **Production state afterwards** (read-only query, not a change by Claude): the ready-made roles and tool sets were removed by an Owner through the console. Roles left: `Administrator` and `user`, both on tool set `member`; tool sets left: `member`; bindings `admin` → `Administrator` and `ai-user` → `user`.
- **Local checks before each deploy:** `pnpm typecheck` and the pages in a browser against a throwaway PostgreSQL; for `3a76d80` also `go build`, `go vet` and the store and integration tests for roles, tool sets, console and settings.
- **Not checked:** saving a tool set from the table form, and editing an existing one (such as `member`), in the console; the pages on a phone-width screen and the People page after the spacing change; any of this against the real Keycloak. The tool list in the checklist is kept by hand in `web/src/components/roles.tsx` and must follow the tools ant-drones ships.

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

