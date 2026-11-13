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
from groups exactly as for the UI. (Calling `/v1` with a Keycloak token is not implemented yet; `/v1` still uses
gateway API keys.)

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
- Back-channel logout deletes all local sessions of the subject; it does not replay-check `jti`.
- Gateway roles are still `admin` / `viewer`. Mapping `org-owners` and `org-admins` to distinct roles needs a schema change.
- The issuer string must match the token `iss` exactly (Keycloak `KC_HOSTNAME` is `https://sso.digitalx.srt/auth`).
