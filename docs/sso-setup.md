# Single sign-on for customers

Status: step 1 is built; steps 2 to 5 are plans, written down so we do not lose them. Nothing after step 1 is
started.

## Why

Queen is sold to organizations that already have an identity provider (Keycloak, Microsoft Entra ID, Okta,
Google Workspace). They want their own accounts, and we do not want to hold their passwords, MFA or account
recovery. So queen is an OpenID Connect **client**, never an identity provider. Every IdP those customers use
speaks OIDC, so one client covers them. SAML-only customers are step 4.

How we sell decides the work. Separate installs per customer (one queen, one IdP each) need only steps 1 to 2.
One shared queen for many organizations (SaaS) needs step 5, which is large.

## Step 1: set the connection in the Admin UI (built)

Settings → Single sign-on. An Owner edits the issuer, client ID, client secret, token audience, desktop client ID
and groups claim.

- **Where values live.** A value saved on the page is stored in the `settings` table under the key `sso` and
  replaces the config file's value. A field left empty keeps the config file's. The client secret is sealed with
  the gateway's encryption key (scope `sso-client-secret`) and is never sent to the browser; the API only says
  whether one is set.
- **Takes effect without a restart.** `identity.Auth.conn` compares what is saved with the connection it has and
  rebuilds the provider when they differ. Other instances pick the change up within the settings cache time
  (5 s). If the new issuer cannot be reached, the previous connection keeps serving and the error is logged.
- **Cannot lock everyone out by typo.** Saving runs the same check as "Test only": read the discovery document,
  confirm the authorization, token and key addresses, then ask the token endpoint for a client-credentials token.
  `invalid_client` means a wrong ID or secret and blocks the save (422 with each step); any other answer means
  the provider knows the client.
- **The way back.** The config file still has to be complete to start (issuer, client ID, secret). "Use the
  config file's values" on the page, or deleting the `sso` row (`DELETE FROM settings WHERE key = 'sso'`),
  returns to it. The row is not cached for longer than 5 s.
- **Audit.** `settings.sso` lists the fields changed (the secret as `client_secret=changed`) and
  `settings.sso_reset`.
- **Not editable here yet:** `auth.mode`, `allow_unverified_email`. Turning SSO on or off still needs the config
  file and a restart (step 2).
- **Accounts.** Changing the issuer changes who `users` rows belong to: they are keyed by issuer and subject. A
  new issuer means people sign in as new accounts and their old roles, keys and history stay with the old
  accounts. The page does not yet say this (step 2).

Code: `internal/store/sso.go`, `internal/identity/connection.go`, `internal/transport/http/sso.go`, the
`SsoSettings` component in `web/src/components/gateway-settings.tsx`; tests in
`tests/integration/sso_settings_test.go`.

## Step 1b: see your claims and try the role mapping (built)

Settings → Roles has a "Your sign-in" panel. At each browser sign-in queen keeps one snapshot of what the
identity provider sent (`users.last_claims`, migration 00018): the groups it read from the groups claim, every
other claim from the ID and access tokens (noise such as `nonce`, `exp`, `sid` left out, long values cut), and
the claims that hold a list of strings, which are the candidates for the groups claim. A person sees only their
own snapshot (`GET /admin/api/me/claims`). "Try the role mapping" (`POST /admin/api/roles/preview`) applies the
saved mapping to the person's own groups or to groups typed in, and says which entries matched.

Not covered: sign-ins by desktop token (device code) keep no snapshot; an Owner cannot look at someone else's
claims; the preview ignores edits that are not saved yet.

## Step 2: first-run setup and mode switch

Goal: a customer installs queen with no SSO, signs in nowhere, and turns SSO on from the page.

- Let the config start with `auth.mode: oidc` and no issuer, client or secret when they are saved in the
  database, or start in `disabled` and switch live. Both need the places that read the mode at start-up to read
  it per request: `hostGuard`, `Router` (`g.Tokens`, the link's `People`), `Middleware`, discovery.
- A guarded switch: turning SSO on requires a passing check **and** a proven sign-in by the person doing it
  (they complete a login with the new provider in a second tab, and only then does the switch commit), so the
  Owner cannot turn on an IdP they cannot use. Keep "turn off" reachable through the config file.
- Say on the page what changing the issuer does to accounts (see above), and offer to map the Owner's new account
  to the old one when the email matches.
- Edit `allow_unverified_email` and the Owner/Admin subject lists here too, so a customer never needs the file.
- A "last checked" line and a periodic background check, so an expired client secret shows up before sign-in
  breaks.

## Step 3: customers' own claim shapes

- Presets for the common providers (Keycloak, Entra ID, Okta, Google): the claim that holds groups, the
  audience, the scopes, and how the redirect URI is registered. Entra sends group IDs rather than names and caps
  the list (the "groups overage"), which needs a Graph lookup.
- Role mapping accepts group IDs, not just names.
- Docs per provider, in the page's help text.

## Step 4: SAML

Do this only when a customer requires it. Cheaper first answer: put Keycloak or Entra in front and let it
translate SAML to OIDC, which needs no queen change. If a customer will not, add a SAML service provider
(`crewjam/saml`): metadata endpoint, assertion consumer service, signed requests, attribute mapping to groups,
and the same role mapping. Back-channel logout becomes SAML single logout.

## Step 5: many organizations in one queen (SaaS)

Large and cross-cutting; only if we host. Needs an organization (tenant) in every table that holds customer data
(keys, policies, requests, users, workers, connectors, settings, audit), one IdP per organization chosen by the
sign-in address (home realm discovery by email domain), roles and owners per organization, per-tenant encryption
keys and retention, per-tenant limits, and tenant-aware worker enrollment. The `workers` and `link_sessions`
tables, the settings table and `identity.Auth` are written for one organization today, so this is a rewrite of
their boundaries, not a flag. Decide the selling model before starting anything here.

## Open questions

- Is the first customer a separate install (steps 1 to 2) or the hosted queen (step 5)?
- Which providers must work on day one: Keycloak and Entra ID only, or also Okta and Google?
- Should an Owner be able to keep two providers at once during a migration (old and new), so nobody is cut off?
- Key rotation for the encryption key: the sealed client secret needs re-sealing with it (same gap as the other
  sealed values).
