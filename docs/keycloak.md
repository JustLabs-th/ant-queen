# Keycloak (realm `srt`) setup

ant-queen is an OIDC **client**; Keycloak stays the identity provider (MFA, password policy, LDAP/AD,
SAML brokering). Issuer: `https://sso.digitalx.srt/auth/realms/srt`.

## 1. Admin UI client — `ant-queen`

| Setting | Value |
|---|---|
| Client authentication | On (confidential) |
| Standard flow | On (PKCE S256 is always sent) |
| Valid redirect URIs | `<public_url>/auth/callback` |
| Backchannel logout URL | `<public_url>/auth/backchannel-logout` |
| Backchannel logout session required | On |

Add a **Group Membership** mapper (token claim name `groups`, *Full group path* off or on — a
leading `/` is ignored, add to ID token + access token). Keep the secret in `ANT_QUEEN_OIDC_CLIENT_SECRET`.

## 2. Service client — `ai-service` (client credentials)

Confidential client, *Service accounts roles* on, Standard flow off. Add an **Audience** mapper that adds
`ant-queen` to the access token (otherwise `aud` is only `account` and the token is rejected).
List its client id under `auth.service_clients`; its tokens act as Admin on `/admin/api` (no payload read).

## 3. CLI users — `ant-code` (device code)

Public client, *OAuth 2.0 Device Authorization Grant* on. Same Audience mapper and `groups` mapper. Roles come
from groups exactly as for the UI.

## 3b. Calling `/v1` with a Keycloak token

`/v1/chat/completions` and `/v1/models` accept `Authorization: Bearer <access token>` as well as `gw_...` API keys.
Access is **deny by default**: a caller with no **policy** gets `403 no_access_policy`. Where the policy comes from:

| Caller | Gets the policies of |
|---|---|
| A person | Their **roles**: the ones their Keycloak groups map to and the ones given to them by hand; with neither, the default role if an Owner chose one |
| A service client | The policy named `client:<azp>` |

A group name alone gives nothing, even when a policy has the same name. To give a Keycloak group access to models:

1. Create a policy (an Admin, on **Policies** or with the API below).
2. Under **Settings → Roles**, tick the policy in a role, then map the group to that role under "Who gets which role"
   (an Owner; a service token acts as Admin and cannot do this). Write the group as in the token; a leading `/` is ignored.

Installs from before roles existed were converted by the upgrade: each policy became a role bound to its groups.

```sh
# create/replace a policy (Admin: a service token or an admin session)
curl -X PUT $QUEEN/admin/api/policies -H "Authorization: Bearer $SVC_TOKEN" \
  -d '{"name":"llm-users","allowed_models":["chat-fast"],"rpm":30,"concurrency":2,"monthly_budget_microusd":0}'
curl     $QUEEN/admin/api/policies -H "Authorization: Bearer $SVC_TOKEN"            # list
curl -X DELETE "$QUEEN/admin/api/policies?name=llm-users" -H "Authorization: Bearer $SVC_TOKEN"
```

- Several policies merge most-permissively: union of models and connectors, highest rpm/concurrency, and the highest
  budget, or unlimited (`0`) if any of them is unlimited.
- Each identity (user `sub`, or service client) gets its own accounting key (`prefix` = `sso`, visible in
  `/admin/api/keys`). Budget and usage are per identity, not shared by group. What a Keycloak token
  resolves to is reused for up to a minute, so an edit to a policy, role or group mapping applies within a minute.
- Revoke that key (`DELETE /admin/api/keys/{id}`) to block one identity at once; its token alone is no longer enough.
- The identity key has an unknowable token hash and cannot be used as an API key.
- A policy that an active `gw_...` API key uses cannot be deleted (409): replace and revoke the key first.

## 4. Gateway config

```yaml
auth:
  mode: oidc
  issuer: "https://sso.digitalx.srt/auth/realms/srt"
  client_id: "ant-queen"
  client_secret: "${ANT_QUEEN_OIDC_CLIENT_SECRET}"
  groups_claim: groups                         # or realm_access.roles / resource_access.<client>.roles
  owner_groups: ["org-owners"]                 # -> Owner + payload read
  admin_groups: ["org-admins"]                 # -> Admin + payload read
  payload_groups: []                           # -> payload read only
  service_audience: "ant-queen"                # defaults to client_id
  service_clients: ["ai-service"]
```

Console access:

| Access | Can do |
|---|---|
| Owner | Everything an Admin can, plus add, edit and delete providers (upstream API keys) and change people's roles and payload access |
| Admin | Manage API keys, model aliases and policies; read the audit log and the people list |
| Viewer | See traffic, providers, models and connectors |
| None | Nothing in the console; the person can still sign in to apps and call `/v1` as their roles allow |

Without `owner_groups` or `owner_subjects`, `admin_groups` and `admin_subjects` grant Owner, as they did before the
roles were split. Upgrading turns every stored Admin into an Owner, so nobody loses access.

These config lists are a way in that no role can take away. The Admin UI no longer has lists for them: who may enter the
console is decided by roles (Settings, Roles; see `worker-roles.md`), which add to what the config gives.

When `owner_groups`, `admin_groups` or `payload_groups` is set, or a group is mapped to a role with console access, Keycloak is authoritative: roles are rewritten on every login
(a user removed from the group loses that access at next login; a back-channel logout ends their sessions at once).
Without them, `owner_subjects`, `admin_subjects` and `payload_subjects` set the starting role, and the People page can
change it. The gateway remembers what the config granted each person at their last sign-in. A role that still equals it
follows the config: remove someone from `admin_subjects` and they drop to what their roles give, or to no access, at their
next sign-in (or SSO bearer call); add them and they are raised. A role an Owner changed on the People page differs from what the config granted and is
left alone, so removing a subject from the config does not take away a role someone gave them by hand: lower it on the
People page. People who signed in before this was recorded are treated as changed by hand until their next sign-in.
Browser sessions already open keep working until they end (8 hours) or the person signs in again, as the role is read per
request but is only recomputed at sign-in.

### Changing this in the Admin UI

An Owner can change these under **Settings** without a restart, and each save is written to the audit log:

- **Roles**: which group gets which role, and what a role gives. Roles **add to** the config lists above and never remove
  what those give, so the config (above all `owner_subjects`) stays a way back in if a change locks people out. Console
  access is worked out again at each person's next sign-in.
- **Single sign-on**: service clients, which add to `auth.service_clients`, and the connection itself (issuer, client,
  audience, groups claim), where a saved value replaces the config file's. See `sso-setup.md`.

## Using Keycloak roles instead of groups

`groups_claim` may be a dotted path into the token. Set it to `realm_access.roles` to use realm roles (for example roles
granted to a Keycloak group), or `resource_access.<client>.roles` for client roles. The values then play the part of
"groups" everywhere: `owner_groups`, `admin_groups`, `payload_groups` and the names mapped to queen's roles are then Keycloak role names. No extra mapper is needed; the
standard `roles` client scope puts `realm_access` in the token.

## Verified e-mail addresses

A personal connector (`auth: per_user`) is linked to a person by e-mail: the account they sign in with at the
connector must have the same address as their gateway sign-in. That only proves anything if both addresses are verified,
so the gateway requires `email_verified: true`:

- **At Keycloak.** The user's ID or access token must carry `email_verified: true` (the standard `email` client scope
  adds it, as `true` or `"true"`). Without it the person cannot link a connector account: they see "no verified e-mail
  address" and the refusal is written to the audit log as `connector.connect_refused ... reason=gateway_email_unverified`.
  Mark addresses verified in Keycloak (the *Verify Email* required action, or by an administrator). The flag is stored with the
  address and refreshed at each sign-in or SSO bearer call, so people who signed in before this check existed must sign in
  once more.
- **At the connector's provider.** If its userinfo says `email_verified` is false (or anything but true) the link is refused
  (`reason=provider_email_unverified`). A provider that does not send the claim at all is not held to it, because many
  do not.
- `auth.allow_unverified_email: true` accepts addresses the identity provider has not marked verified, for a provider that
  never sends the claim. Leave it off otherwise: anyone able to edit their e-mail address in the provider could then be
  linked to, or link, someone else's account. The recorded flag stays `false`.

## Behaviour notes

- Bearer tokens skip the CSRF header check (no ambient cookie); cookie sessions still require it.
- Service principals have no `users` row, so keys they create have no owner. They act as Admin, not Owner, so they
  cannot change providers or roles.
- Back-channel logout deletes all local sessions of the subject. Each logout token works once: a replayed `jti` is refused with 400.
- The issuer string must match the token `iss` exactly (Keycloak `KC_HOSTNAME` is `https://sso.digitalx.srt/auth`).
