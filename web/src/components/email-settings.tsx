"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

type EmailSettings = {
  transport: "smtp" | "http";
  from: string;
  allowed_domains: string[];
  max_recipients: number;
  allow_send_as_user: boolean;
  /** Who a mail goes out as when the agent does not say. */
  default_sender: "system" | "user";
  smtp: {
    host: string;
    port: number;
    tls: "starttls" | "tls" | "none";
    username: string;
    hello_name: string;
    password_configured: boolean;
  };
  http: { url: string; token_configured: boolean };
};
type EmailStatus = {
  /** config: the gateway's configuration file (read-only here); ui: saved on this page. */
  source: "config" | "ui" | "none";
  active: boolean;
  enabled: boolean;
  error?: string;
  settings: EmailSettings | null;
};
type TestResult = { ok: boolean; to?: string; from?: string; error?: string };

const blank: EmailSettings = {
  transport: "smtp",
  from: "",
  allowed_domains: [],
  max_recipients: 5,
  allow_send_as_user: false,
  default_sender: "system",
  smtp: {
    host: "",
    port: 0,
    tls: "starttls",
    username: "",
    hello_name: "",
    password_configured: false,
  },
  http: { url: "", token_configured: false },
};

const defaultPort = { starttls: 587, tls: 465, none: 25 } as const;

/** Settings > Email: the sender, who may be mailed and how mail leaves, for the email tool. */
export function EmailPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const [status, setStatus] = useState<EmailStatus | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    api<EmailStatus>("/email", { signal: c.signal })
      .then((s) => {
        setStatus(s);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation]);

  if (!status)
    return (
      <section className="panel">
        <ErrorNote error={error} />
        {!error ? (
          <p role="status" className="loading">
            Loading email settings…
          </p>
        ) : null}
      </section>
    );
  return (
    <>
      <StatusCard status={status} />
      {status.source === "config" && status.settings ? (
        <ReadOnlySettings s={status.settings} />
      ) : (
        <EmailForm
          key={JSON.stringify(status)}
          status={status}
          canEdit={canEdit}
          onSaved={setStatus}
        />
      )}
    </>
  );
}

function StatusCard({ status }: { status: EmailStatus }) {
  const where =
    status.source === "config"
      ? "the gateway's configuration file"
      : status.source === "ui"
        ? "this page"
        : "";
  return (
    <section className="panel">
      <PanelHeading
        title="Email"
        description="Lets Ant Code send e-mail from one company address through the email tool. An agent can mail only the domains listed here, and never chooses the sender."
      />
      <div className="settings-body">
        <p role="status">
          <span className={`signal ${status.active ? "on" : ""}`} aria-hidden="true" />{" "}
          <strong>{status.active ? "Email is on" : "Email is off"}</strong>
          {where ? <> · settings come from {where}</> : <> · nothing is set up yet</>}
        </p>
        {status.error ? (
          <p role="alert" className="error">
            These settings cannot be used: {status.error}
          </p>
        ) : null}
        {status.source === "ui" && !status.enabled ? (
          <p className="hint">Email is switched off. The saved settings are kept.</p>
        ) : null}
        <p className="hint">
          Turning it on here is not enough: grant the <code>email</code> connector to a policy or an
          API key (Policies, API keys) for people to use it.
        </p>
      </div>
    </section>
  );
}

function ReadOnlySettings({ s }: { s: EmailSettings }) {
  const rows: [string, string][] = [
    ["Sent how", s.transport === "http" ? "Company mail API" : "SMTP server"],
    ["Sender", s.from],
    ["Allowed domains", s.allowed_domains.join(", ") || "None"],
    ["Most recipients per message", String(s.max_recipients)],
    ...(s.transport === "http"
      ? ([
          ["Mail API URL", s.http.url],
          ["Token", s.http.token_configured ? "Set" : "Not set"],
        ] as [string, string][])
      : ([
          ["Server", `${s.smtp.host}:${s.smtp.port || defaultPort[s.smtp.tls]}`],
          ["Encryption", s.smtp.tls],
          ["User name", s.smtp.username || "None"],
          ["Password", s.smtp.password_configured ? "Set" : "Not set"],
        ] as [string, string][])),
  ];
  return (
    <section className="panel">
      <PanelHeading
        title="Set in the configuration file"
        description="These come from the email section of the gateway's configuration file, so they cannot be changed here. Remove that section and restart the gateway to manage email from this page."
      />
      <div className="table-scroll">
        <table>
          <tbody>
            {rows.map(([k, v]) => (
              <tr key={k}>
                <td>{k}</td>
                <td>{v}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function EmailForm({
  status,
  canEdit,
  onSaved,
}: {
  status: EmailStatus;
  canEdit: boolean;
  onSaved: (s: EmailStatus) => void;
}) {
  const saved = status.settings ?? blank;
  const [draft, setDraft] = useState({
    enabled: status.source === "none" ? true : status.enabled,
    transport: saved.transport,
    from: saved.from,
    domains: saved.allowed_domains.join("\n"),
    max_recipients: String(saved.max_recipients),
    as_user: saved.allow_send_as_user,
    default_sender: saved.default_sender,
    host: saved.smtp.host,
    port: saved.smtp.port ? String(saved.smtp.port) : "",
    tls: saved.smtp.tls,
    username: saved.smtp.username,
    hello_name: saved.smtp.hello_name,
    url: saved.http.url,
  });
  // A secret is only sent when typed, or removed on request: leaving it empty keeps the saved one.
  const [password, setPassword] = useState("");
  const [token, setToken] = useState("");
  const [dropPassword, setDropPassword] = useState(false);
  const [dropToken, setDropToken] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [test, setTest] = useState<TestResult | null>(null);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const set = (patch: Partial<typeof draft>) => setDraft({ ...draft, ...patch });
  const disabled = !canEdit || busy;
  const http = draft.transport === "http";
  const exists = status.source === "ui";
  const unsaved =
    status.source === "none" ||
    password !== "" ||
    token !== "" ||
    dropPassword ||
    dropToken ||
    JSON.stringify(draft) !==
      JSON.stringify({
        enabled: status.enabled,
        transport: saved.transport,
        from: saved.from,
        domains: saved.allowed_domains.join("\n"),
        max_recipients: String(saved.max_recipients),
        as_user: saved.allow_send_as_user,
        default_sender: saved.default_sender,
        host: saved.smtp.host,
        port: saved.smtp.port ? String(saved.smtp.port) : "",
        tls: saved.smtp.tls,
        username: saved.smtp.username,
        hello_name: saved.smtp.hello_name,
        url: saved.http.url,
      });

  function runTest(asMe: boolean) {
    return run(async () => {
      setTest(
        await api<TestResult>("/email/test", {
          method: "POST",
          body: JSON.stringify({ as_me: asMe }),
        }),
      );
    });
  }

  function body() {
    const domains = draft.domains
      .split(/[\s,;]+/)
      .map((d) => d.trim())
      .filter(Boolean);
    return {
      enabled: draft.enabled,
      transport: draft.transport,
      from: draft.from.trim(),
      allowed_domains: domains,
      max_recipients: Number(draft.max_recipients) || 0,
      allow_send_as_user: draft.as_user,
      default_sender: draft.as_user ? draft.default_sender : "system",
      smtp: {
        host: draft.host.trim(),
        port: Number(draft.port) || 0,
        tls: draft.tls,
        username: draft.username.trim(),
        hello_name: draft.hello_name.trim(),
        ...(dropPassword ? { password: "" } : password ? { password } : {}),
      },
      http: {
        url: draft.url.trim(),
        ...(dropToken ? { token: "" } : token ? { token } : {}),
      },
    };
  }

  async function run(f: () => Promise<void>) {
    setBusy(true);
    setError("");
    setNote("");
    try {
      await f();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="panel">
      <PanelHeading
        title="Mail settings"
        description="Saved here, applied within a few seconds, with no restart. The password and token are stored encrypted and never shown again."
      />
      <div className="settings-body">
        <ErrorNote error={error} />
        {!canEdit ? <p className="hint">Only an Owner can change these settings.</p> : null}
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault();
            void run(async () => {
              const next = await api<EmailStatus>("/email", {
                method: "PUT",
                body: JSON.stringify(body()),
              });
              setTest(null);
              onSaved(next);
              setNote("Saved.");
            });
          }}
        >
          <label className="checkbox">
            <input
              type="checkbox"
              checked={draft.enabled}
              disabled={disabled}
              onChange={(e) => set({ enabled: e.target.checked })}
            />
            Email is on
          </label>
          <label className="field">
            Sent how
            <select
              value={draft.transport}
              disabled={disabled}
              onChange={(e) => set({ transport: e.target.value as "smtp" | "http" })}
            >
              <option value="smtp">SMTP server</option>
              <option value="http">Company mail API (SRTEmail.API)</option>
            </select>
          </label>
          <label className="field">
            Sender address
            <input
              type="email"
              required
              placeholder="ant@company.com"
              value={draft.from}
              disabled={disabled}
              onChange={(e) => set({ from: e.target.value })}
            />
            <small>
              Every message goes out from this address, such as for reports sent on a schedule. An
              agent cannot choose another.
            </small>
          </label>
          <label className="field">
            Domains that may be mailed
            <textarea
              rows={3}
              spellCheck={false}
              required
              placeholder={"company.com\n*.company.com"}
              value={draft.domains}
              disabled={disabled}
              onChange={(e) => set({ domains: e.target.value })}
            />
            <small>
              One per line. <code>company.com</code> matches that domain only;{" "}
              <code>*.company.com</code> its subdomains. Nothing outside the list can be mailed.
            </small>
          </label>
          <label className="field">
            Most recipients per message
            <input
              type="number"
              inputMode="numeric"
              min={1}
              max={100}
              value={draft.max_recipients}
              disabled={disabled}
              onChange={(e) => set({ max_recipients: e.target.value })}
            />
          </label>

          <div className="option">
            <label className="checkbox">
              <input
                type="checkbox"
                checked={draft.as_user}
                disabled={disabled}
                onChange={(e) => set({ as_user: e.target.checked })}
              />
              Let a person send in their own name
            </label>
            <p className="hint">
              When someone asks for it (for example &quot;send this as me&quot;), the mail goes out
              from their own address, which must be verified by your sign-in provider and in an
              allowed domain. Otherwise it goes out from the sender above. Turn this on only if the
              mail server or API accepts such senders. Every mail ends with a line saying it was
              sent by Ant Code at that person&apos;s request.
            </p>
          </div>

          {draft.as_user ? (
            <label className="field">
              When the request does not say who it is from
              <select
                value={draft.default_sender}
                disabled={disabled}
                onChange={(e) => set({ default_sender: e.target.value as "system" | "user" })}
              >
                <option value="system">Send from the sender address above</option>
                <option value="user">Send in the person&apos;s own name</option>
              </select>
              <small>
                Applies to mail like &quot;send an e-mail to Somchai saying…&quot;. In their own
                name, the mail goes out from the person&apos;s address when that is possible, and
                from the sender address when it is not (for example an address not verified by your
                sign-in provider). The agent can still choose the other one when the request says
                so, such as &quot;send it from the company address&quot;.
              </small>
            </label>
          ) : null}

          {http ? (
            <>
              <label className="field">
                Mail API URL
                <input
                  type="url"
                  required
                  placeholder="http://mail-server:7000/api/email"
                  value={draft.url}
                  disabled={disabled}
                  onChange={(e) => set({ url: e.target.value })}
                />
                <small>
                  The token travels in the request body, and this API is usually plain http inside
                  the network. Use SMTP with encryption where you can.
                </small>
              </label>
              <SecretField
                label="Token"
                configured={saved.http.token_configured}
                value={token}
                drop={dropToken}
                disabled={disabled}
                onValue={setToken}
                onDrop={setDropToken}
                hint="Registered for this application with the mail API."
              />
            </>
          ) : (
            <>
              <div className="form-pair">
                <label className="field">
                  SMTP server
                  <input
                    required
                    placeholder="smtp.company.com"
                    value={draft.host}
                    disabled={disabled}
                    onChange={(e) => set({ host: e.target.value })}
                  />
                </label>
                <label className="field">
                  Port
                  <input
                    type="number"
                    inputMode="numeric"
                    min={1}
                    max={65535}
                    placeholder={String(defaultPort[draft.tls])}
                    value={draft.port}
                    disabled={disabled}
                    onChange={(e) => set({ port: e.target.value })}
                  />
                </label>
              </div>
              <label className="field">
                Encryption
                <select
                  value={draft.tls}
                  disabled={disabled}
                  onChange={(e) => set({ tls: e.target.value as "starttls" | "tls" | "none" })}
                >
                  <option value="starttls">STARTTLS (usually port 587)</option>
                  <option value="tls">TLS from the start (usually port 465)</option>
                  <option value="none">None, an internal relay without a login</option>
                </select>
                <small>
                  The server&apos;s certificate is always checked. A login is never sent without
                  encryption.
                </small>
              </label>
              <div className="form-pair">
                <label className="field">
                  User name
                  <input
                    autoComplete="off"
                    placeholder="Leave empty for no login"
                    value={draft.username}
                    disabled={disabled || draft.tls === "none"}
                    onChange={(e) => set({ username: e.target.value })}
                  />
                </label>
                <SecretField
                  label="Password"
                  configured={saved.smtp.password_configured}
                  value={password}
                  drop={dropPassword}
                  disabled={disabled || draft.tls === "none"}
                  onValue={setPassword}
                  onDrop={setDropPassword}
                />
              </div>
              <label className="field">
                Name the gateway gives in EHLO
                <input
                  placeholder="Default: the sender's domain"
                  value={draft.hello_name}
                  disabled={disabled}
                  onChange={(e) => set({ hello_name: e.target.value })}
                />
              </label>
            </>
          )}

          {canEdit ? (
            <div className="actions">
              <button className="primary" disabled={busy || !unsaved}>
                {busy ? "Working…" : "Save email settings"}
              </button>
              {exists ? (
                <>
                  <button
                    type="button"
                    disabled={busy || unsaved}
                    title={unsaved ? "Save first: the test uses the saved settings." : undefined}
                    onClick={() => void runTest(false)}
                  >
                    Send a test from the sender address
                  </button>
                  {saved.allow_send_as_user ? (
                    <button
                      type="button"
                      disabled={busy || unsaved}
                      title={unsaved ? "Save first: the test uses the saved settings." : undefined}
                      onClick={() => void runTest(true)}
                    >
                      Send a test in my name
                    </button>
                  ) : null}
                  <button
                    type="button"
                    className="danger"
                    disabled={busy}
                    onClick={() => setConfirmRemove(true)}
                  >
                    Remove settings
                  </button>
                </>
              ) : null}
            </div>
          ) : null}
          {note ? (
            <p role="status" className="hint">
              {note}
            </p>
          ) : null}
          {test ? (
            test.ok ? (
              <p role="status">
                Test e-mail sent to {test.to} from {test.from}. Check the inbox.
              </p>
            ) : (
              <p role="alert" className="error">
                The test e-mail was not sent: {test.error}
              </p>
            )
          ) : null}
        </form>
      </div>
      {confirmRemove ? (
        <ConfirmDialog
          title="Remove the email settings?"
          confirmLabel="Remove settings"
          busy={busy}
          onCancel={() => setConfirmRemove(false)}
          onConfirm={() =>
            void run(async () => {
              onSaved(await api<EmailStatus>("/email", { method: "DELETE" }));
              setConfirmRemove(false);
            })
          }
        >
          <p>
            The email tool stops working for everyone, and the saved password and token are deleted.
            Policies and API keys keep the <code>email</code> grant, so it works again once email is
            set up.
          </p>
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

function SecretField({
  label,
  configured,
  value,
  drop,
  disabled,
  hint,
  onValue,
  onDrop,
}: {
  label: string;
  configured: boolean;
  value: string;
  drop: boolean;
  disabled: boolean;
  hint?: string;
  onValue: (v: string) => void;
  onDrop: (v: boolean) => void;
}) {
  return (
    <div className="stack">
      <label className="field">
        {label}
        <input
          type="password"
          autoComplete="new-password"
          disabled={disabled || drop}
          placeholder={configured ? "Leave empty to keep the saved one…" : "Not set"}
          value={value}
          onChange={(e) => onValue(e.target.value)}
        />
      </label>
      {hint ? <small>{hint}</small> : null}
      {configured ? (
        <label className="checkbox">
          <input
            type="checkbox"
            checked={drop}
            disabled={disabled}
            onChange={(e) => {
              onDrop(e.target.checked);
              if (e.target.checked) onValue("");
            }}
          />
          Remove the saved {label.toLowerCase()}
        </label>
      ) : null}
    </div>
  );
}
