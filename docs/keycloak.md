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
Access is **deny by default**: the caller's groups (plus `client:<azp>` for service clients) are matched against
**policies**; no match → `403 no_access_policy`.

```sh
# create/replace a policy (Admin: a service token or an admin session)
curl -X PUT $QUEEN/admin/api/policies -H "Authorization: Bearer $SVC_TOKEN" \
  -d '{"name":"llm-users","allowed_models":["chat-fast"],"rpm":30,"concurrency":2,"monthly_budget_microusd":0}'
curl     $QUEEN/admin/api/policies -H "Authorization: Bearer $SVC_TOKEN"            # list
curl -X DELETE "$QUEEN/admin/api/policies?name=llm-users" -H "Authorization: Bearer $SVC_TOKEN"
```

- Several matching policies merge most-permissively: union of models, highest rpm/concurrency, and unlimited
  budget (`0`) if any matched policy is unlimited.
- Each identity (user `sub`, or service client) gets its own accounting key (`prefix` = `sso`, visible in
  `/admin/api/keys`). Budget and usage are per identity, not shared by group. The key's limits are refreshed from the
  policy on every request, so policy edits apply immediately.
- Revoke that key (`DELETE /admin/api/keys/{id}`) to block one identity; its token alone is no longer enough.
- The identity key has an unknowable token hash and cannot be used as an API key.
- Policy names are group names as in the token (a leading `/` is ignored). Admins can also manage policies on the **Policies** page of the Admin UI.

## 4. Gateway config

```yaml
auth:
  mode: oidc
  issuer: "https://sso.digitalx.srt/auth/realms/srt"
  client_id: "ant-queen"
  client_secret: "${ANT_QUEEN_OIDC_CLIENT_SECRET}"
  groups_claim: groups
  admin_groups: ["org-owners", "org-admins"]   # -> Admin + payload read
  payload_groups: []                           # -> payload read only
  service_audience: "ant-queen"                # defaults to client_id
  service_clients: ["ai-service"]
```

When `admin_groups` or `payload_groups` is set, Keycloak is authoritative: roles are rewritten on every login
(a user removed from the group becomes Viewer at next login, and immediately on back-channel logout).
Without them the first-login role stays editable on the Users page as before.

## Behaviour notes

- Bearer tokens skip the CSRF header check (no ambient cookie); cookie sessions still require it.
- Service principals have no `users` row, so keys they create have no owner.
- Back-channel logout deletes all local sessions of the subject. Each logout token works once: a replayed `jti` is refused with 400.
- Gateway roles are still `admin` / `viewer`. Mapping `org-owners` and `org-admins` to distinct roles needs a schema change.
- The issuer string must match the token `iss` exactly (Keycloak `KC_HOSTNAME` is `https://sso.digitalx.srt/auth`).
