# Signing tools in through queen

Status: the queen side is built and tested; the clients (ant-core, ant-drones, ant-worker) still sign in with
the identity provider directly. Nothing changes for them until they are updated (section 6).

## Why

Today ant-drones asks queen where the identity provider is, signs in with the provider by itself (device code)
and sends the provider's token to queen. Queen can only check that token when a call arrives. It cannot decide
"this person may not sign in", cannot end a sign-in before the token expires, and every customer's provider has
to be set up for the desktop client.

Claude Code works the other way: the party that issues the token also decides who may have one. This design
gives queen that role. The tool talks only to queen; queen talks to the identity provider (it already does, for
the Admin UI), applies its own rules, and issues its own tokens.

## 1. The flow

```
tool                          queen                              browser / identity provider
 | POST /auth/device            |                                   |
 |----------------------------->| device code + user code           |
 |<-----------------------------| (XXXX-XXXX, link, interval 5 s)   |
 | shows the code and the link  |                                   |
 |                              |   GET /auth/device/verify?user_code=...
 |                              |<----------------------------------| not signed in: to /auth/login?next=...
 |                              |---------------------------------->| identity provider (authorization code)
 |                              |<----------------------------------| back to the approval page
 |                              | shows the code, Approve / Deny    |
 |                              |<-- POST /auth/device/decision ----|
 |                              | rule: the person's groups match a policy
 | POST /auth/token (polling)   |                                   |
 |----------------------------->| authorization_pending ... then access + refresh token
 | Authorization: Bearer qa_... |
 |----------------------------->| /v1/*, /v1/link/*: looked up in login_tokens
```

A tool's token does not open the admin console (`/admin/api/*` answers 403): the console needs a browser
sign-in, so a token kept in a desktop keychain cannot change providers or roles. A sign-in lasts at most 30 days
from approval however often it is refreshed, and back-channel logout or an Owner's "Sign out everywhere" ends it
at once.

Standards: RFC 8628 (device authorization grant) for the endpoints and error codes, RFC 6749 for refresh.

## 2. What was built

| Piece | Where |
|---|---|
| Tables `device_grants`, `login_tokens` | `db/migrations/00019_device_login.sql` |
| Grants, polling, tokens, refresh, revoke | `internal/store/device.go` |
| Endpoints and approval page | `internal/identity/device.go` |
| `/auth/login?next=` (a path on this site only) | `internal/identity/identity.go` |
| Queen tokens accepted as bearer tokens (`qa_` prefix) | `internal/identity/sso.go`, `internal/gateway/gateway.go` |
| Discovery adds `device_authorization_endpoint`, `token_endpoint`, `revocation_endpoint` | `internal/transport/http/router.go` |
| Tests | `tests/integration/device_login_test.go` |

Public endpoints: `POST /auth/device`, `GET /auth/device/verify`, `POST /auth/device/decision`,
`POST /auth/token`, `POST /auth/revoke`. They answer 404 unless SSO is on.

## 3. Rules and decisions

- **Who may sign a tool in.** A person whose roles include at least one role with a Tool set (Settings → Roles).
  At approval the person's roles are worked out from their groups (the snapshot from their browser sign-in, see
  `docs/sso-setup.md`, step 1b) and from roles an administrator gave them by hand; if none has a Tool set, no
  tokens are issued, with a message on the page and `access_denied` for the tool. Having a Tool set does not imply
  a model: a role with no policy signs in and cannot call one, and the tool says so. The rule is separate from
  access to the console and lives in one function (`mayUseTools`).
- **Tokens are opaque.** `qa_` access (1 h) and `qr_` refresh (7 days), random, stored as SHA-256 hashes, so
  revoking is a row update and takes effect on the next request. Not JWTs: nothing needs to read them offline.
- **Refresh replaces both tokens**; the old refresh token is refused afterwards. A stolen refresh token is
  therefore noticed when the owner next refreshes (the second use fails and they sign in again). Revoking
  every sign-in of a person when a stale refresh token is replayed is not done yet.
- **Role and payload access are read per request** from `users`, so an Owner's change applies at once.
  **Groups are those of the approval** and do not change until the person signs in again. They drive policies;
  7 days is the longest a removed group can keep working. Shorten `RefreshTokenTTL` if that is too long.
- **Accounting is unchanged.** A queen token yields the same per-person key as the identity provider's token did
  (issuer plus subject), so usage history continues.
- **The approval page defends against code phishing:** it shows the code and tells the person to approve only the
  code their app shows; the form carries a token tied to their session; the page is not framable.
- **Polling:** faster than the interval gets `slow_down` and the interval grows; grants expire after 10 minutes
  and are single use.
- **Client check:** only the configured desktop client ID (`device_client_id`, default `ant-code`) is accepted.

## 4. What this does to the identity provider setup

Once every tool signs in through queen, the identity provider needs only the confidential `ant-queen` client
(authorization code). The public `ant-code` client with device grant is no longer used, and a customer's
provider needs no desktop setup at all. Until the clients are updated, keep it.

## 5. Not done yet

- **Admin page for sign-ins:** list a person's signed-in tools (from `login_tokens`, with `last_used_at`) and
  revoke one or all (`RevokeLoginsOf` exists).
- **Back-channel logout** (provider side) should also revoke that person's `login_tokens`; today it ends only
  browser sessions.
- **Browser session side effect.** Approving needs a browser session, so signing in to approve also gives the
  person an Admin UI session as a Viewer, as `/auth/login` already does. The "member" role (no Admin UI access
  until a Viewer group is set) removes that; it should land with this.
- **Rate limits** on the public endpoints beyond the polling interval (per address, per client).
- **Device names** ("Anna's laptop") shown on the approval page and in the list of sign-ins.
- **Reuse detection** of refresh tokens (revoke the whole sign-in on replay).
- **Non-device grants:** authorization code with PKCE and a loopback redirect, for tools that have a browser.
  The device flow works everywhere, including machines with no browser, which is why it comes first.
- **Customer-chosen rules** for who may sign tools in (a required group, a blocked list), editable on a page.

## 6. Client changes (ant repo)

1. `ant-core` `company::discover`: read `device_authorization_endpoint`, `token_endpoint` and
   `revocation_endpoint`; when present, use them instead of the identity provider's (derived from `issuer`).
   Keep the old path for a queen that does not publish them.
2. `start_sign_in` / `complete_sign_in`: same request shapes (form, `client_id`, device code), different URLs.
   Handle the new outcomes: `access_denied` with a message that says the person has no access policy.
3. Tokens are opaque: stop reading claims from them (expiry comes from `expires_in`); refresh through the
   token endpoint; sign-out calls the revocation endpoint.
4. ant-worker enrolls with its own credentials (`docs/worker-link.md`) and is not affected; people driving it
   from ant-drones use the same tokens, which `/v1/link/control` already accepts through `BearerPrincipal`.
5. Roll-out order: queen first (done), then clients. A queen that publishes the new endpoints and a client that
   ignores them keep working; a new client against an old queen falls back to the identity provider.

## 7. Open questions

- Is 7 days right for the refresh token, or should it be shorter for tools on shared machines?
- Should a person be able to limit their own sign-ins (see and sign out their other devices) without an Admin?
