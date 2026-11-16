"use client";
import { useEffect, useState, type ReactNode } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

type Lists = {
  owner_groups: string[];
  admin_groups: string[];
  payload_groups: string[];
  service_clients: string[];
};
type ListKey = keyof Lists;
type Settings = Lists & {
  capture_encryption: boolean;
  /** 0 means the value from the config file. */
  retention_days: number;
  config: Lists & {
    auth_mode: string;
    groups_claim: string;
    retention_days: number;
    owner_subjects: number;
    admin_subjects: number;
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

/** Gateway-wide settings. Everyone with Admin can read them; only an Owner can change them. */
export function SettingsPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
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
      <CurrentSettings settings={settings} />
      <ConversationSettings settings={settings} canEdit={canEdit} busy={busy} save={save} />
      <RoleSettings
        key={JSON.stringify(settings)}
        settings={settings}
        canEdit={canEdit}
        busy={busy}
        save={save}
      />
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
