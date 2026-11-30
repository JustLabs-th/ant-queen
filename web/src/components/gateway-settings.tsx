"use client";
import { useEffect, useState, type ReactNode } from "react";
import { api, type Catalog } from "@/lib/api";
import { hrefWith, useUrlState } from "@/lib/url-state";
import { EmailPanel } from "./email-settings";
import { ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

type Lists = {
  owner_groups: string[];
  admin_groups: string[];
  payload_groups: string[];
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
  { id: "sso", name: "Single sign-on", hint: "How queen connects to Keycloak" },
  { id: "roles", name: "Roles", hint: "Who is Owner, Admin or Viewer" },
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
  const section: SectionID = sections.some((s) => s.id === params.section)
    ? (params.section as SectionID)
    : "overview";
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
  section: Exclude<SectionID, "email">;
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
      {section === "sso" ? <SsoSettings settings={settings} /> : null}
      {section === "roles" ? (
        <RoleSettings
          key={JSON.stringify(settings)}
          settings={settings}
          canEdit={canEdit}
          busy={busy}
          save={save}
        />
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

/**
 * The values queen uses to connect to the identity provider. They come from the config file and the
 * environment, so this page only shows them. The client secret is never sent to the browser.
 */
function SsoSettings({ settings }: { settings: Settings }) {
  const c = settings.config;
  const s = c.sso;
  const on = c.auth_mode === "oidc";
  const mono = (v: string) => (v ? <code>{v}</code> : <span className="hint">Not set</span>);
  const rows: { name: string; value: ReactNode; note?: string }[] = [
    {
      name: "Sign-in",
      value: <strong>{on ? "On (OpenID Connect)" : "Off"}</strong>,
      note: on
        ? "People sign in to the Admin UI with the identity provider."
        : "SSO is off, so everyone who can reach the Admin UI has full access.",
    },
    {
      name: "Issuer",
      value: mono(s.issuer),
      note: "The realm URL. Queen reads the provider’s endpoints and keys from its discovery document.",
    },
    {
      name: "Client ID",
      value: mono(s.client_id),
      note: "The confidential client the Admin UI signs in with.",
    },
    {
      name: "Client secret",
      value: <strong>{s.client_secret_set ? "Set" : "Not set"}</strong>,
      note: "Kept in the config file or environment. It is never shown here.",
    },
    {
      name: "Redirect URI",
      value: mono(s.redirect_uri),
      note: "Add this as a valid redirect URI on the client in Keycloak.",
    },
    {
      name: "Token audience",
      value: mono(s.service_audience),
      note: "The “aud” a bearer access token must carry for the API and the worker link.",
    },
    {
      name: "Desktop client ID",
      value: mono(s.device_client_id),
      note: "The public client Ant Code and ant-drones sign in with (device code).",
    },
    {
      name: "Groups claim",
      value: mono(c.groups_claim),
      note: "Where the groups for the Roles page are read from.",
    },
    {
      name: "Unverified e-mail",
      value: <strong>{s.allow_unverified_email ? "Accepted" : "Not accepted"}</strong>,
      note: "Whether an e-mail the provider has not marked verified is trusted when linking connector accounts.",
    },
    {
      name: "Discovery for apps",
      value: mono(s.discovery_url),
      note: "Desktop and CLI tools read the issuer, client and API address from here.",
    },
  ];
  return (
    <section className="panel">
      <PanelHeading
        title="Single sign-on"
        description="How this gateway connects to Keycloak. These values are set in the config file or the environment and are shown here to read, not to change."
      />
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
            Names of groups or roles in the <code>{c.groups_claim || "groups"}</code> claim of the
            SSO token. Entries here add to those in the config file, which can only be changed
            there.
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
