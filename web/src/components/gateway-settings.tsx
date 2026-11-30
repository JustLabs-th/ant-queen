"use client";
import { useEffect, useState, type ReactNode } from "react";
import { api, APIError, type Catalog } from "@/lib/api";
import { hrefWith, useUrlState } from "@/lib/url-state";
import { EmailPanel } from "./email-settings";
import { CloseIcon, ConfirmDialog, ErrorNote, PanelHeading } from "./ui";
import { RolePicker, UserRolesPanel, useUserRoles, type UserRolesView } from "./user-roles";

type Lists = {
  owner_groups: string[];
  admin_groups: string[];
  payload_groups: string[];
  tool_groups: string[];
  service_clients: string[];
};
type ListKey = keyof Lists;
/** What Ant Code reads from /v1/client-config. Empty values leave the app's own defaults. */
type Client = {
  default_model: string;
  default_mode: string;
  max_mode: string;
  max_steps: number;
  deny_rules: string[];
  instructions: string;
  notice: string;
};
type SsoField =
  | "issuer"
  | "client_id"
  | "client_secret"
  | "service_audience"
  | "device_client_id"
  | "groups_claim";
type Settings = Lists & {
  client: Client;
  capture_encryption: boolean;
  /** Keep connector tool arguments and results with each /v1/mcp call. */
  connector_capture: boolean;
  /** 0 means the value from the config file. */
  retention_days: number;
  config: Lists & {
    auth_mode: string;
    groups_claim: string;
    retention_days: number;
    owner_subjects: number;
    admin_subjects: number;
    sso: {
      issuer: string;
      client_id: string;
      client_secret_set: boolean;
      service_audience: string;
      device_client_id: string;
      groups_claim: string;
      /** Which values an Owner set on this page instead of in the config file. */
      set_here: Record<SsoField, boolean>;
      /** The config file's own values, for what "reset" goes back to. */
      in_config: Record<Exclude<SsoField, "client_secret">, string>;
      allow_unverified_email: boolean;
      redirect_uri: string;
      login_url: string;
      discovery_url: string;
    };
  };
};

const listFields: { key: ListKey; label: string; hint: string }[] = [
  {
    key: "owner_groups",
    label: "Owner",
    hint: "Full control, including providers, people’s roles and these settings.",
  },
  {
    key: "admin_groups",
    label: "Admin",
    hint: "Manage keys, models and policies, and read conversations.",
  },
  {
    key: "payload_groups",
    label: "Read conversations",
    hint: "Viewers who may also open prompts and replies.",
  },
  {
    key: "tool_groups",
    label: "Use ant-drones and other tools",
    hint: "Who may sign in to tools through queen. Their roles for tools are set under Access. Leave empty to let anyone with a matching policy sign in.",
  },
  {
    key: "service_clients",
    label: "Service clients (Admin)",
    hint: "OAuth client IDs whose client-credentials tokens act as Admin on the admin API.",
  },
];

const lines = (s: string) =>
  s
    .split("\n")
    .map((x) => x.trim())
    .filter(Boolean);

/** The pages of Settings, in the order of the side menu. */
const sections = [
  { id: "overview", name: "In force", hint: "What applies right now" },
  { id: "conversations", name: "Conversations", hint: "Logging and retention" },
  { id: "user-roles", name: "Tool roles", hint: "What a person may make an agent do" },
  { id: "access", name: "Access", hint: "Groups, tool access and defaults" },
  { id: "sso", name: "Single sign-on", hint: "Keycloak, and who may use this console" },
  { id: "ant-code", name: "Ant Code", hint: "Defaults for the app" },
  { id: "email", name: "Email", hint: "Sender and mail server" },
] as const;
type SectionID = (typeof sections)[number]["id"];

/**
 * Gateway-wide settings, one page per topic behind a side menu. Everyone with Admin can read them;
 * only an Owner can change them.
 */
export function SettingsPanel({
  canEdit,
  generation,
  catalog,
}: {
  canEdit: boolean;
  generation: number;
  catalog: Catalog;
}) {
  const [params, setParams] = useUrlState();
  // The old Roles page now lives under Single sign-on; keep its links working.
  const wanted = params.section === "roles" ? "sso" : params.section;
  const section: SectionID = sections.some((s) => s.id === wanted) ? (wanted as SectionID) : "overview";
  return (
    <div className="settings-layout">
      <nav className="subnav" aria-label="Settings">
        <ul>
          {sections.map((s) => (
            <li key={s.id}>
              <a
                href={hrefWith(
                  { section: s.id === "overview" ? null : s.id },
                  new URLSearchParams(params).toString(),
                )}
                aria-current={section === s.id ? "page" : undefined}
                onClick={(e) => {
                  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
                  e.preventDefault();
                  setParams({ section: s.id === "overview" ? null : s.id }, "push");
                }}
              >
                <span>{s.name}</span>
                <small>{s.hint}</small>
              </a>
            </li>
          ))}
        </ul>
      </nav>
      <div className="settings-content">
        {section === "email" ? (
          <EmailPanel canEdit={canEdit} generation={generation} />
        ) : section === "user-roles" ? (
          <UserRolesPanel canEdit={canEdit} generation={generation} />
        ) : section === "access" ? (
          <AccessSettings canEdit={canEdit} generation={generation} />
        ) : (
          <GatewaySettings
            section={section}
            canEdit={canEdit}
            generation={generation}
            catalog={catalog}
          />
        )}
      </div>
    </div>
  );
}

function GatewaySettings({
  section,
  canEdit,
  generation,
  catalog,
}: {
  section: Exclude<SectionID, "email" | "access" | "user-roles">;
  canEdit: boolean;
  generation: number;
  catalog: Catalog;
}) {
  const [settings, setSettings] = useState<Settings | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const c = new AbortController();
    api<Settings>("/settings", { signal: c.signal })
      .then((s) => {
        setSettings(s);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation]);

  async function save(patch: Partial<Settings>) {
    setBusy(true);
    try {
      setSettings(await api<Settings>("/settings", { method: "PUT", body: JSON.stringify(patch) }));
      setError("");
      return true;
    } catch (e) {
      setError(String(e));
      return false;
    } finally {
      setBusy(false);
    }
  }

  if (!settings)
    return (
      <section className="panel">
        <ErrorNote error={error} />
        {!error ? (
          <p role="status" className="loading">
            Loading settings…
          </p>
        ) : null}
      </section>
    );
  return (
    <>
      <ErrorNote error={error} />
      {!canEdit ? <p className="hint">Only an Owner can change these settings.</p> : null}
      {section === "overview" ? <CurrentSettings settings={settings} /> : null}
      {section === "conversations" ? (
        <ConversationSettings settings={settings} canEdit={canEdit} busy={busy} save={save} />
      ) : null}
      {section === "sso" ? (
        <>
          <SsoSettings
            key={JSON.stringify(settings.config.sso)}
            settings={settings}
            canEdit={canEdit}
            onSettings={setSettings}
          />
          <RoleSettings
            key={JSON.stringify(settings)}
            settings={settings}
            canEdit={canEdit}
            busy={busy}
            save={save}
          />
          <SignInClaims generation={generation} />
        </>
      ) : null}
      {section === "ant-code" ? (
        <ClientSettingsCard
          key={`client-${JSON.stringify(settings.client)}`}
          settings={settings}
          models={Object.keys(catalog.models).sort()}
          canEdit={canEdit}
          busy={busy}
          save={save}
        />
      ) : null}
    </>
  );
}

type Source = "config" | "here";
type Entry = { name: string; from: Source };

/** Config entries first, then those added on this page that the config does not already have. */
function merged(config: string[], here: string[]): Entry[] {
  return [
    ...config.map((name) => ({ name, from: "config" as const })),
    ...here.filter((n) => !config.includes(n)).map((name) => ({ name, from: "here" as const })),
  ];
}

function Names({ entries, empty }: { entries: Entry[]; empty: ReactNode }) {
  if (!entries.length) return <span className="hint">{empty}</span>;
  return (
    <span className="chips">
      {entries.map((e) => (
        <span className="chip" key={e.name}>
          {e.name}
          <span className="chip-source">{e.from === "config" ? "config" : "this page"}</span>
        </span>
      ))}
    </span>
  );
}

/** What is in force right now: config and this page combined, with where each value comes from. */
function CurrentSettings({ settings }: { settings: Settings }) {
  const c = settings.config;
  const sso = c.auth_mode === "oidc";
  const owners = merged(c.owner_groups, settings.owner_groups);
  const admins = merged(c.admin_groups, settings.admin_groups);
  const readers = merged(c.payload_groups, settings.payload_groups);
  const clients = merged(c.service_clients, settings.service_clients);
  // Mirrors the gateway: with no Owner mapping at all, Admin groups and subjects grant Owner.
  const noOwnerMapping = owners.length === 0 && c.owner_subjects === 0;
  const managed = owners.length + admins.length + readers.length > 0;
  const days = settings.retention_days || c.retention_days;
  const people = (n: number, what: string) =>
    n > 0 ? `${n} ${n === 1 ? "account" : "accounts"} by ${what} in the config file.` : null;
  const rows: { name: string; value: ReactNode; note?: ReactNode }[] = [
    {
      name: "Encrypt stored conversations",
      value: <strong>{settings.capture_encryption ? "On" : "Off"}</strong>,
      note: settings.capture_encryption
        ? "New conversations are encrypted."
        : "New conversations are stored as plain text.",
    },
    {
      name: "Capture connector payloads",
      value: <strong>{settings.connector_capture ? "On" : "Off"}</strong>,
      note: settings.connector_capture
        ? "Connector tool arguments and results are kept with each call."
        : "Only who called which connector tool, and the outcome.",
    },
    {
      name: "Keep conversations for",
      value: (
        <strong>
          {days} {days === 1 ? "day" : "days"}
        </strong>
      ),
      note: settings.retention_days
        ? `Set on this page. The config file says ${c.retention_days}.`
        : "From the config file.",
    },
    {
      name: "Owner",
      value: noOwnerMapping ? (
        <span>Everyone who is Admin</span>
      ) : (
        <Names entries={owners} empty="No groups" />
      ),
      note: noOwnerMapping
        ? "No Owner groups or accounts are set, so Admin groups and accounts grant Owner too."
        : people(c.owner_subjects, "subject"),
    },
    {
      name: "Admin",
      value: <Names entries={admins} empty="None" />,
      note: people(c.admin_subjects, "subject"),
    },
    {
      name: "Read conversations",
      value: <Names entries={readers} empty="Owners and Admins only" />,
      note: readers.length ? "Owners and Admins can always read too." : null,
    },
    {
      name: "Service clients (Admin)",
      value: <Names entries={clients} empty="None" />,
    },
  ];
  return (
    <section className="panel">
      <PanelHeading
        title="Current settings"
        description={
          !sso
            ? "SSO is off, so everyone has full access. The role rows apply once SSO is on."
            : managed
              ? `Roles are worked out from the ${c.groups_claim || "groups"} claim at every sign-in. Anyone who matches none of them is a Viewer.`
              : "No role mapping is set, so roles are set by hand on the People page."
        }
      />
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>Setting</th>
              <th>In force</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.name}>
                <td>{r.name}</td>
                <td>
                  {r.value}
                  {r.note ? <small>{r.note}</small> : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

type Props = {
  settings: Settings;
  canEdit: boolean;
  busy: boolean;
  save: (patch: Partial<Settings>) => Promise<boolean>;
};

function ConversationSettings({ settings, canEdit, busy, save }: Props) {
  const [confirmOff, setConfirmOff] = useState(false);
  const [days, setDays] = useState(settings.retention_days ? String(settings.retention_days) : "");
  const on = settings.capture_encryption;
  const fromConfig = settings.config.retention_days;
  const wanted = days.trim() === "" ? 0 : Number(days);
  const daysValid = Number.isInteger(wanted) && wanted >= 0 && wanted <= 3650;
  return (
    <section className="panel">
      <PanelHeading
        title="Conversation logs"
        description="Every request and response through the gateway is recorded so it can be reviewed in Requests."
      />
      <div className="settings-body">
        <div className="option">
          <label className="checkbox">
            <input
              type="checkbox"
              checked={on}
              disabled={!canEdit || busy}
              onChange={(e) =>
                e.target.checked ? save({ capture_encryption: true }) : setConfirmOff(true)
              }
            />
            Encrypt stored conversations
          </label>
          <p className="hint">
            {on
              ? "Prompts, replies and tool traffic are encrypted with the gateway encryption key before they are written to the database and archive. Without that key they cannot be read, even from a stolen backup."
              : "New conversations are stored as plain text. Anyone who can read the database, the archive files or a backup can read them, without the gateway encryption key and without an audit record."}
          </p>
        </div>
        <div className="option">
          <label className="checkbox">
            <input
              type="checkbox"
              checked={settings.connector_capture}
              disabled={!canEdit || busy}
              onChange={(e) => save({ connector_capture: e.target.checked })}
            />
            Capture connector payloads
          </label>
          <p className="hint">
            {settings.connector_capture
              ? "The arguments and results of connector tool calls (POST /v1/mcp) are kept with each call, encrypted when the setting above is on. They can hold whatever the connected systems return."
              : "Connector tool calls record who called which tool, when, and whether it worked; not the arguments or the results."}
          </p>
        </div>
        <form
          className="stack"
          onSubmit={async (e) => {
            e.preventDefault();
            if (daysValid) await save({ retention_days: wanted });
          }}
        >
          <label className="field">
            Keep conversations for (days)
            <input
              type="number"
              min={1}
              max={3650}
              inputMode="numeric"
              placeholder={`${fromConfig} (from the config file)`}
              value={days}
              disabled={!canEdit || busy}
              onChange={(e) => setDays(e.target.value)}
            />
            <small>
              Leave empty to use the config file’s {fromConfig} days. Older requests and their
              conversations are deleted.
            </small>
          </label>
          {canEdit ? (
            <div className="actions">
              <button
                className="primary"
                disabled={busy || !daysValid || wanted === settings.retention_days}
              >
                Save retention
              </button>
            </div>
          ) : null}
        </form>
        <p className="hint">
          Both settings apply to requests that start after a change. Conversations already stored
          keep the way they were saved and their original expiry date. Provider API keys are always
          encrypted, whatever these settings say.
        </p>
      </div>
      {confirmOff ? (
        <ConfirmDialog
          title="Store new conversations unencrypted?"
          confirmLabel="Turn off encryption"
          busy={busy}
          onCancel={() => setConfirmOff(false)}
          onConfirm={async () => {
            await save({ capture_encryption: false });
            setConfirmOff(false);
          }}
        >
          <p>
            From now on, prompts and replies are written as plain text. Anyone with access to the
            database, the archive storage or a backup can read them, and those reads leave no record
            in the audit log. Conversations stored so far stay encrypted.
          </p>
          <p>This change is recorded in the audit log.</p>
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

type SsoStep = { name: string; ok: boolean; detail: string };
type SsoCheck = { ok: boolean; steps: SsoStep[] };

const ssoFields: { key: Exclude<SsoField, "client_secret">; label: string; hint: string; placeholder: string }[] = [
  {
    key: "issuer",
    label: "Issuer",
    hint: "The realm address, for example https://sso.example.com/realms/main. Queen reads the provider’s endpoints and keys from it.",
    placeholder: "https://sso.example.com/realms/main",
  },
  {
    key: "client_id",
    label: "Client ID",
    hint: "The confidential client the Admin UI signs in with.",
    placeholder: "ant-queen",
  },
  {
    key: "service_audience",
    label: "Token audience",
    hint: "The “aud” a bearer access token must carry. Leave empty to use the client ID.",
    placeholder: "same as client ID",
  },
  {
    key: "device_client_id",
    label: "Desktop client ID",
    hint: "The public client Ant Code and ant-drones sign in with (device code).",
    placeholder: "ant-code",
  },
  {
    key: "groups_claim",
    label: "Groups claim",
    hint: "The token claim that lists a person’s groups, for the console access below. A dotted name such as realm_access.roles works.",
    placeholder: "groups",
  },
];

/**
 * How queen connects to the identity provider. Values may come from the config file or be set here by
 * an Owner; a value set here wins, and "Use the config file" removes them all. Saving checks the
 * connection first, so a typo cannot lock everyone out. The client secret is never sent to the browser.
 */
function SsoSettings({
  settings,
  canEdit,
  onSettings,
}: {
  settings: Settings;
  canEdit: boolean;
  onSettings: (s: Settings) => void;
}) {
  const c = settings.config;
  const s = c.sso;
  const on = c.auth_mode === "oidc";
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [check, setCheck] = useState<SsoCheck | null>(null);
  const [resetting, setResetting] = useState(false);
  const anyHere = Object.values(s.set_here).some(Boolean);
  const mono = (v: string) => (v ? <code>{v}</code> : <span className="hint">Not set</span>);
  const from = (f: SsoField) =>
    s.set_here[f] ? (
      <span className="chip-source">this page</span>
    ) : (
      <span className="chip-source">config file</span>
    );

  const rows: { name: string; value: ReactNode; field?: SsoField; note?: string }[] = [
    {
      name: "Sign-in",
      value: <strong>{on ? "On (OpenID Connect)" : "Off"}</strong>,
      note: on
        ? "People sign in to the Admin UI with the identity provider."
        : "SSO is off, so everyone who can reach the Admin UI has full access. Turn it on with auth.mode in the config file; the values below are used from then on.",
    },
    { name: "Issuer", value: mono(s.issuer), field: "issuer" },
    { name: "Client ID", value: mono(s.client_id), field: "client_id" },
    {
      name: "Client secret",
      value: <strong>{s.client_secret_set ? "Set" : "Not set"}</strong>,
      field: "client_secret",
      note: "Never shown. Saved sealed with the gateway’s encryption key.",
    },
    { name: "Token audience", value: mono(s.service_audience), field: "service_audience" },
    { name: "Desktop client ID", value: mono(s.device_client_id), field: "device_client_id" },
    { name: "Groups claim", value: mono(s.groups_claim), field: "groups_claim" },
    {
      name: "Redirect URI",
      value: mono(s.redirect_uri),
      note: "Add this as a valid redirect URI on the client in Keycloak.",
    },
    {
      name: "Unverified e-mail",
      value: <strong>{s.allow_unverified_email ? "Accepted" : "Not accepted"}</strong>,
      note: "Config file only. Whether an e-mail the provider has not marked verified is trusted when linking connector accounts.",
    },
    {
      name: "Discovery for apps",
      value: mono(s.discovery_url),
      note: "Desktop and CLI tools read the issuer, client and API address from here.",
    },
  ];

  const body = (form: HTMLFormElement) => {
    const d = new FormData(form);
    const out: Record<string, string> = { client_secret: String(d.get("client_secret") ?? "") };
    for (const f of ssoFields) out[f.key] = String(d.get(f.key) ?? "").trim();
    return out;
  };
  async function run(fn: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (e) {
      const text = e instanceof APIError ? e.message : String(e);
      try {
        const parsed = JSON.parse(text) as SsoCheck;
        if (Array.isArray(parsed.steps)) {
          setCheck(parsed);
          setError("The connection check failed, so nothing was saved.");
          return;
        }
      } catch {}
      setError(text);
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <section className="panel">
        <PanelHeading
          title="Single sign-on"
          description="How this gateway connects to Keycloak or another OpenID Connect provider. A value set on this page replaces the config file’s; the config file stays the way back in."
        >
          {canEdit && !editing ? (
            <button
              className="primary"
              onClick={() => {
                setEditing(true);
                setCheck(null);
                setError("");
              }}
            >
              Edit connection
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={editing ? "" : error} />
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Setting</th>
                <th>Value</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.name}>
                  <td>{r.name}</td>
                  <td>
                    {r.value} {r.field ? from(r.field) : null}
                    {r.note ? <small>{r.note}</small> : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {canEdit && anyHere ? (
          <div className="inline-setting">
            <button onClick={() => setResetting(true)}>Use the config file’s values</button>
            <p className="hint">Removes everything set on this page, including the saved client secret.</p>
          </div>
        ) : null}
      </section>
      {editing ? (
        <section className="panel side-panel" aria-labelledby="sso-form-title">
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              const payload = body(e.currentTarget);
              void run(async () => {
                onSettings(
                  await api<Settings>("/settings/sso", { method: "PUT", body: JSON.stringify(payload) }),
                );
                setEditing(false);
              });
            }}
          >
            <div className="side-head">
              <h2 id="sso-form-title">Edit connection</h2>
              <button type="button" className="icon" aria-label="Close" onClick={() => setEditing(false)}>
                <CloseIcon />
              </button>
            </div>
            <p className="hint">
              Leave a field empty to use the config file’s value. Saving first checks that queen can reach the
              provider and that the client ID and secret are accepted.
            </p>
            <ErrorNote error={error} />
            {ssoFields.map((f) => (
              <label className="field" key={f.key}>
                {f.label}
                <input
                  name={f.key}
                  defaultValue={s.set_here[f.key] ? s[f.key] : ""}
                  placeholder={s.in_config[f.key] || f.placeholder}
                  autoComplete="off"
                  spellCheck={false}
                />
                <small>{f.hint}</small>
              </label>
            ))}
            <label className="field">
              Client secret
              <input
                name="client_secret"
                type="password"
                autoComplete="new-password"
                placeholder={s.client_secret_set ? "Leave empty to keep the current secret" : "Not set"}
              />
              <small>Kept sealed on the server. It is not shown again after saving.</small>
            </label>
            {check ? (
              <ul className="stack" aria-label="Connection check">
                {check.steps.map((st) => (
                  <li key={st.name}>
                    <strong>{st.ok ? "✓" : "✗"} {st.name}</strong> <small>{st.detail}</small>
                  </li>
                ))}
              </ul>
            ) : null}
            <div className="actions">
              <button className="primary" disabled={busy}>
                {busy ? "Working…" : "Check and save"}
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={(e) => {
                  const payload = body(e.currentTarget.form as HTMLFormElement);
                  void run(async () => {
                    setCheck(
                      await api<SsoCheck>("/settings/sso/test", {
                        method: "POST",
                        body: JSON.stringify(payload),
                      }),
                    );
                  });
                }}
              >
                Test only
              </button>
              <button type="button" onClick={() => setEditing(false)}>
                Cancel
              </button>
            </div>
          </form>
        </section>
      ) : null}
      {resetting ? (
        <ConfirmDialog
          title="Use the config file’s values?"
          confirmLabel="Use the config file"
          busy={busy}
          onCancel={() => setResetting(false)}
          onConfirm={() =>
            void run(async () => {
              onSettings(await api<Settings>("/settings/sso", { method: "DELETE" }));
              setResetting(false);
            })
          }
        >
          <p>
            The issuer, client, audience and groups claim go back to the config file’s, and the saved client
            secret is removed. People signed in stay signed in; the next sign-in uses the config file’s
            provider.
          </p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}

type AccessRow = { name: string; policies: string[]; roles: string[]; tools: boolean; listed: boolean };
type AccessView = { rows: AccessRow[]; tools_configured: boolean };

/**
 * One row per identity-provider group: the tool roles it maps to (optional: roles can also be given to one
 * person on the People page) and the policies that give it models. Which groups may use tools at all is
 * chosen under "Roles from SSO" on the Single sign-on page.
 */
function AccessSettings({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const [view, setView] = useState<AccessView | null>(null);
  const roles = useUserRoles(generation);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [adding, setAdding] = useState("");
  const [addRole, setAddRole] = useState("");

  useEffect(() => {
    const c = new AbortController();
    api<AccessView>("/access", { signal: c.signal })
      .then((v) => {
        setView(v);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation]);

  async function putRoles(name: string, next: string[]) {
    setBusy(true);
    try {
      setView(await api<AccessView>("/access", { method: "PUT", body: JSON.stringify({ name, roles: next }) }));
      roles.reload();
      setError("");
      return true;
    } catch (e) {
      setError(e instanceof APIError ? e.message : String(e));
      return false;
    } finally {
      setBusy(false);
    }
  }
  async function putDefault(key: "member" | "admin", role: string) {
    setBusy(true);
    try {
      roles.setView(
        await api<UserRolesView>("/user-roles/defaults", { method: "PUT", body: JSON.stringify({ [key]: role }) }),
      );
      setError("");
    } catch (e) {
      setError(e instanceof APIError ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  if (!view)
    return (
      <section className="panel">
        <ErrorNote error={error} />
        {!error ? (
          <p role="status" className="loading">
            Loading…
          </p>
        ) : null}
      </section>
    );
  const choices = roles.view?.roles ?? [];
  const firstRole = addRole || choices.find((r) => r.name === "reader")?.name || choices[0]?.name || "";
  return (
    <section className="panel">
      <PanelHeading
        title="Access by group"
        description="What each identity-provider group gets as a tool user: the tool roles it maps to, and the policies that give it models and limits. Mapping a group to roles is optional; an administrator can give roles to one person on the People page."
      />
      <ErrorNote error={error} />
      {!view.tools_configured ? (
        <p className="hint settings-body">
          No group is chosen for tools yet, so a person can sign a tool in when one of their groups matches a policy.
          Choose the groups under “Roles from SSO” on the Single sign-on page.
        </p>
      ) : null}
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>Group</th>
              <th>Tool roles</th>
              <th>Policies</th>
            </tr>
          </thead>
          <tbody>
            {view.rows.map((r) => (
              <tr key={r.name}>
                <td>
                  <code>{r.name}</code>
                  {view.tools_configured ? <small>{r.tools ? "May use tools" : "Not chosen for tools"}</small> : null}
                </td>
                <td>
                  {roles.view ? (
                    <RolePicker
                      label={`Tool roles for ${r.name}`}
                      roles={choices}
                      value={r.roles}
                      disabled={!canEdit || busy}
                      onChange={(next) => void putRoles(r.name, next)}
                    />
                  ) : null}
                </td>
                <td>
                  {r.policies.length ? (
                    <span className="chips">
                      {r.policies.map((p) => (
                        <span className="chip" key={p}>
                          {p}
                        </span>
                      ))}
                    </span>
                  ) : r.tools ? (
                    <span className="hint">None: can sign in, cannot call a model</span>
                  ) : (
                    <span className="hint">None</span>
                  )}
                </td>
              </tr>
            ))}
            {!view.rows.length ? (
              <tr>
                <td colSpan={3}>
                  <span className="hint">No groups yet. Map a group below, or add a policy for it.</span>
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
      {canEdit ? (
        <form
          className="inline-setting"
          onSubmit={(e) => {
            e.preventDefault();
            const name = adding.trim();
            if (name && firstRole)
              void putRoles(name, [firstRole]).then((ok) => {
                if (ok) setAdding("");
              });
          }}
        >
          <div className="split-fields">
            <label className="field">
              Map a group to a role
              <input
                value={adding}
                onChange={(e) => setAdding(e.target.value)}
                maxLength={200}
                spellCheck={false}
                autoComplete="off"
                placeholder="ai-user"
              />
              <small>
                The name as it appears under “Groups queen read” on the Single sign-on page. A leading “/” is ignored.
              </small>
            </label>
            <label className="field">
              Role
              <select value={firstRole} onChange={(e) => setAddRole(e.target.value)}>
                {choices.map((x) => (
                  <option key={x.name} value={x.name}>
                    {x.name}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <div className="actions">
            <button className="primary" disabled={busy || !adding.trim() || !firstRole}>
              Add
            </button>
          </div>
        </form>
      ) : null}
      {roles.view ? (
        <div className="inline-setting">
          <strong>Default role</strong>
          <p className="hint">
            For a person who may use tools but whose groups map to no role and who has none of their own.
          </p>
          <div className="split-fields">
            {(["member", "admin"] as const).map((k) => (
              <label className="field" key={k}>
                {k === "member" ? "Members" : "Admins of queen"}
                <select
                  value={roles.view?.defaults[k] ?? "reader"}
                  disabled={!canEdit || busy}
                  onChange={(e) => void putDefault(k, e.target.value)}
                >
                  {roles.view?.roles.map((x) => (
                    <option key={x.name} value={x.name}>
                      {x.name}
                    </option>
                  ))}
                </select>
              </label>
            ))}
          </div>
        </div>
      ) : null}
    </section>
  );
}

type MyClaims =
  | { available: false; reason: string }
  | {
      available: true;
      at: string | null;
      snapshot: {
        groups_claim: string;
        groups: string[];
        claims: Record<string, { from: "id" | "access"; value: unknown }>;
        candidates: string[];
      };
    };
type Preview = {
  groups: string[];
  result: {
    role: string;
    can_read_payload: boolean;
    managed: boolean;
    owner_matches: string[];
    admin_matches: string[];
    payload_matches: string[];
    by_subject: boolean;
  };
};

const shown = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v));

/**
 * What the identity provider sent when you last signed in, and a way to try the role mapping on it
 * (or on groups you type) before relying on it. It shows only your own sign-in.
 */
function SignInClaims({ generation }: { generation: number }) {
  const [mine, setMine] = useState<MyClaims | null>(null);
  const [error, setError] = useState("");
  const [typed, setTyped] = useState("");
  const [preview, setPreview] = useState<Preview | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const c = new AbortController();
    api<MyClaims>("/me/claims", { signal: c.signal })
      .then((v) => {
        setMine(v);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation]);

  async function tryIt(groups: string[]) {
    setBusy(true);
    try {
      setPreview(
        await api<Preview>("/roles/preview", { method: "POST", body: JSON.stringify({ groups }) }),
      );
      setError("");
    } catch (e) {
      setError(e instanceof APIError ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  const snap = mine && mine.available ? mine.snapshot : null;
  const names = snap ? Object.keys(snap.claims).sort() : [];
  const roleName: Record<string, string> = { owner: "Owner", admin: "Admin", viewer: "Viewer" };
  return (
    <section className="panel">
      <PanelHeading
        title="Your sign-in"
        description="What the identity provider sent when you last signed in. Use it to see which claim holds your groups and which names to enter above. Only you can see this."
      />
      <div className="settings-body">
        <ErrorNote error={error} />
        {!mine && !error ? (
          <p role="status" className="loading">
            Loading…
          </p>
        ) : null}
        {mine && !mine.available ? <p className="hint">{mine.reason}</p> : null}
        {snap ? (
          <>
            <div>
              <strong>Groups queen read</strong>{" "}
              <small>
                from the <code>{snap.groups_claim}</code> claim
                {mine && mine.available && mine.at ? `, at your sign-in on ${new Date(mine.at).toLocaleString()}` : ""}
              </small>
              <p>
                {snap.groups.length ? (
                  <span className="chips">
                    {snap.groups.map((g) => (
                      <span className="chip" key={g}>
                        {g}
                      </span>
                    ))}
                  </span>
                ) : (
                  <span className="hint">
                    None. The token has no <code>{snap.groups_claim}</code> claim with groups in it.
                    {snap.candidates.length
                      ? " Claims that hold a list and could be the right one are named below."
                      : " Ask the identity provider’s administrator to add a groups mapper to the client."}
                  </span>
                )}
              </p>
              {snap.candidates.length ? (
                <p>
                  <small>Claims that hold a list:</small>{" "}
                  <span className="chips">
                    {snap.candidates.map((n) => (
                      <span className="chip" key={n}>
                        {n}
                        {n === snap.groups_claim ? <span className="chip-source">in use</span> : null}
                      </span>
                    ))}
                  </span>
                  <br />
                  <small>
                    To read groups from another claim, change “Groups claim” under Single sign-on.
                  </small>
                </p>
              ) : null}
            </div>
            <div>
              <strong>Try the role mapping</strong>
              <p className="hint">
                Uses the role mapping that is saved, not edits above you have not saved yet.
              </p>
              <div className="actions">
                <button disabled={busy} onClick={() => void tryIt([])}>
                  With my groups
                </button>
              </div>
              <label className="field">
                Or groups you type, one per line
                <textarea
                  rows={3}
                  value={typed}
                  spellCheck={false}
                  onChange={(e) => setTyped(e.target.value)}
                  placeholder="finance&#10;org-admins"
                />
              </label>
              <div className="actions">
                <button disabled={busy || !lines(typed).length} onClick={() => void tryIt(lines(typed))}>
                  With these groups
                </button>
              </div>
              {preview ? (
                <p role="status">
                  <strong>{roleName[preview.result.role] ?? preview.result.role}</strong>
                  {preview.result.can_read_payload ? ", may read conversations" : ", may not read conversations"}.{" "}
                  <small>
                    {[
                      ["Owner", preview.result.owner_matches],
                      ["Admin", preview.result.admin_matches],
                      ["Read conversations", preview.result.payload_matches],
                    ]
                      .filter(([, m]) => (m as string[]).length)
                      .map(([n, m]) => `${n}: ${(m as string[]).join(", ")}`)
                      .join(" · ") ||
                      (preview.result.by_subject
                        ? "Matched by account, not by group."
                        : "No group matched, so this is the default.")}
                  </small>
                </p>
              ) : null}
            </div>
            <details>
              <summary>All claims in your token ({names.length})</summary>
              <div className="table-scroll">
                <table>
                  <thead>
                    <tr>
                      <th>Claim</th>
                      <th>Value</th>
                    </tr>
                  </thead>
                  <tbody>
                    {names.map((n) => (
                      <tr key={n}>
                        <td>
                          <code>{n}</code>
                          <small>{snap.claims[n].from === "id" ? "ID token" : "access token"}</small>
                        </td>
                        <td>
                          <code>{shown(snap.claims[n].value)}</code>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </details>
          </>
        ) : null}
      </div>
    </section>
  );
}

function RoleSettings({ settings, canEdit, busy, save }: Props) {
  const [draft, setDraft] = useState<Record<ListKey, string>>(
    () =>
      Object.fromEntries(listFields.map((f) => [f.key, settings[f.key].join("\n")])) as Record<
        ListKey,
        string
      >,
  );
  const [confirm, setConfirm] = useState(false);
  const c = settings.config;
  const changed = listFields.filter(
    (f) => lines(draft[f.key]).join("\n") !== settings[f.key].join("\n"),
  );
  const sso = c.auth_mode === "oidc";
  return (
    <section className="panel">
      <PanelHeading
        title="Roles from SSO"
        description={
          <>
            Which groups or roles in the <code>{c.groups_claim || "groups"}</code> claim of the SSO token
            may use this console and what they may do there, and which may use ant-drones and other
            tools. What people may do inside the tools is set under Tool roles and Access. Entries here
            add to those in the config file, which can only be changed there.
          </>
        }
      />
      <div className="settings-body">
        {!sso ? (
          <p className="hint">SSO is off, so these take effect only once auth.mode is oidc.</p>
        ) : null}
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault();
            if (changed.length) setConfirm(true);
          }}
        >
          {listFields.map((f) => (
            <label className="field" key={f.key}>
              {f.label}
              <textarea
                rows={3}
                spellCheck={false}
                placeholder="One per line"
                value={draft[f.key]}
                disabled={!canEdit || busy}
                onChange={(e) => setDraft({ ...draft, [f.key]: e.target.value })}
              />
              <small>
                {f.hint} <FromConfig names={c[f.key]} />
              </small>
            </label>
          ))}
          {canEdit ? (
            <div className="actions">
              <button className="primary" disabled={busy || changed.length === 0}>
                Save roles
              </button>
            </div>
          ) : null}
        </form>
        {c.owner_subjects > 0 ? (
          <p className="hint">
            {c.owner_subjects} {c.owner_subjects === 1 ? "account is" : "accounts are"} Owner
            through owner_subjects in the config file, whatever is set here.
          </p>
        ) : null}
      </div>
      {confirm ? (
        <ConfirmDialog
          title="Change who gets which role?"
          confirmLabel="Save roles"
          busy={busy}
          onCancel={() => setConfirm(false)}
          onConfirm={async () => {
            const patch = Object.fromEntries(changed.map((f) => [f.key, lines(draft[f.key])]));
            await save(patch);
            setConfirm(false);
          }}
        >
          <p>
            Roles are worked out again at each person’s next sign-in, and for SSO tokens on their
            next request. Anyone who no longer matches a role becomes a Viewer, including you. Roles
            set by hand on the People page are replaced while any role mapping exists.
          </p>
          <p>
            Changing: {changed.map((f) => f.label).join(", ")}. This is recorded in the audit log.
          </p>
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

function FromConfig({ names }: { names: string[] }): ReactNode {
  if (!names.length) return null;
  return <>From the config file: {names.join(", ")}.</>;
}

const modes: { value: string; label: string }[] = [
  { value: "plan", label: "Plan (read-only)" },
  { value: "default", label: "Ask before changes" },
  { value: "accept-edits", label: "Accept edits" },
  { value: "auto", label: "Auto" },
];

/** Company settings Ant Code reads at sign-in and whenever its window regains focus. */
function ClientSettingsCard({
  settings,
  models,
  canEdit,
  busy,
  save,
}: Props & { models: string[] }) {
  const c = settings.client;
  const [draft, setDraft] = useState({ ...c, deny_rules: c.deny_rules.join("\n") });
  const set = (patch: Partial<typeof draft>) => setDraft({ ...draft, ...patch });
  const next: Client = {
    ...draft,
    max_steps: Number(draft.max_steps) || 0,
    deny_rules: lines(draft.deny_rules),
  };
  const changed = JSON.stringify(next) !== JSON.stringify(c);
  const modeIndex = (m: string) => modes.findIndex((x) => x.value === m);
  const modesValid =
    !next.default_mode ||
    !next.max_mode ||
    modeIndex(next.default_mode) <= modeIndex(next.max_mode);
  const days = settings.retention_days || settings.config.retention_days;
  return (
    <section className="panel">
      <PanelHeading
        title="Ant Code"
        description="Company settings the Ant Code app reads when someone signs in and whenever its window regains focus. Leave a value empty to keep the app's own default."
      />
      <div className="settings-body">
        <form
          className="stack"
          onSubmit={async (e) => {
            e.preventDefault();
            if (changed && modesValid) await save({ client: next });
          }}
        >
          <label className="field">
            Model new chats start with
            <select
              value={draft.default_model}
              disabled={!canEdit || busy}
              onChange={(e) => set({ default_model: e.target.value })}
            >
              <option value="">The first model the person may use</option>
              {models.map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
            <small>Ignored for anyone whose policy does not allow this model.</small>
          </label>
          <div className="form-pair">
            <label className="field">
              Permission mode new chats start in
              <select
                value={draft.default_mode}
                disabled={!canEdit || busy}
                onChange={(e) => set({ default_mode: e.target.value })}
              >
                <option value="">App default (ask before changes)</option>
                {modes.map((m) => (
                  <option key={m.value} value={m.value}>
                    {m.label}
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Most permissive mode allowed
              <select
                value={draft.max_mode}
                disabled={!canEdit || busy}
                onChange={(e) => set({ max_mode: e.target.value })}
              >
                <option value="">Any mode</option>
                {modes.map((m) => (
                  <option key={m.value} value={m.value}>
                    {m.label}
                  </option>
                ))}
              </select>
            </label>
          </div>
          {!modesValid ? (
            <p className="warn-text">
              The starting mode must not be more permissive than the most permissive mode allowed.
            </p>
          ) : null}
          <label className="field">
            Most steps per turn
            <input
              type="number"
              inputMode="numeric"
              min={0}
              max={1000}
              placeholder="App default"
              value={draft.max_steps || ""}
              disabled={!canEdit || busy}
              onChange={(e) => set({ max_steps: Number(e.target.value) || 0 })}
            />
          </label>
          <label className="field">
            Deny rules for everyone
            <textarea
              rows={4}
              spellCheck={false}
              placeholder={"read(**/.env)\nshell(curl *)"}
              value={draft.deny_rules}
              disabled={!canEdit || busy}
              onChange={(e) => set({ deny_rules: e.target.value })}
            />
            <small>
              One per line: shell(command), read(glob), write(glob), fetch(domain) or mcp(server).
              They add to each person's own rules.
            </small>
          </label>
          <label className="field">
            Company instructions
            <textarea
              rows={5}
              placeholder="Added to every chat, for example coding standards or what must not be sent to the model."
              value={draft.instructions}
              disabled={!canEdit || busy}
              onChange={(e) => set({ instructions: e.target.value })}
            />
          </label>
          <label className="field">
            Notice shown in the app
            <textarea
              rows={3}
              placeholder={`Leave empty to say that conversations are recorded and kept for ${days} days.`}
              value={draft.notice}
              disabled={!canEdit || busy}
              onChange={(e) => set({ notice: e.target.value })}
            />
          </label>
          {canEdit ? (
            <div className="actions">
              <button className="primary" disabled={busy || !changed || !modesValid}>
                Save Ant Code settings
              </button>
            </div>
          ) : null}
        </form>
        <p className="hint">
          The app applies these itself, so they guide people using the company build; they are not a
          security boundary. Models, rate limits, budgets and logging are enforced by the gateway.
        </p>
      </div>
    </section>
  );
}
