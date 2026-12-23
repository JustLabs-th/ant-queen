"use client";
import { useCallback, useEffect, useState } from "react";
import { api, type BuiltinConnector, type Catalog, type Connector, type Policy } from "@/lib/api";
import type { NextStep } from "./first-steps";
import { PricingWarning, missingPrices } from "./pricing";
import { PolicySummary } from "./policy-summary";
import { formatNumber, money } from "@/lib/format";
import { ImpactDialog, useImpact } from "./change-impact";
import { CloseIcon, Empty, ErrorNote, PanelHeading } from "./ui";

type Editing = { mode: "create"; template?: Policy } | { mode: "edit"; policy: Policy } | null;

/** Leading "/" is ignored by the gateway, so strip it here too to show the stored name. */
const normalize = (name: string) => name.trim().replace(/^\//, "");

export function PoliciesPanel({
  catalog,
  ssoOn,
  begin,
  initialAlias,
  next,
  onUpdated,
  generation,
}: {
  catalog: Catalog;
  ssoOn: boolean;
  begin: boolean;
  initialAlias?: string;
  next: NextStep;
  onUpdated: () => void;
  generation: number;
}) {
  const [policies, setPolicies] = useState<Policy[]>([]);
  const [error, setError] = useState("");
  const [editing, changeEditor] = useState<Editing>(begin ? { mode: "create" } : null);
  const [alias, setAlias] = useState(initialAlias);
  const [saved, setSaved] = useState("");
  const [selection, setSelection] = useState<{ names: string[]; budget: number }>({
    names: [],
    budget: 0,
  });
  const missing = missingPrices(catalog, selection.names, selection.budget);
  type Preview = { effective: Policy; sources: Policy[] };
  const [preview, setPreview] = useState<Preview | null>(null);
  const [client, setClient] = useState(false);
  function setEditing(next: Editing) {
    changeEditor(next);
    setAlias(undefined);
    const base = next?.mode === "edit" ? next.policy : next?.template;
    setSelection({ names: base?.allowed_models ?? [], budget: base?.monthly_budget_microusd ?? 0 });
    setClient(false);
    setPreview(null);
    setError("");
  }
  const [busy, setBusy] = useState(false);
  const [deleting, setDeleting] = useState<Policy | null>(null);
  const [connectors, setConnectors] = useState<Connector[]>([]);
  const [builtin, setBuiltin] = useState<BuiltinConnector[]>([]);
  const load = useCallback(async () => setPolicies(await api<Policy[]>("/policies")), []);
  useEffect(() => {
    const c = new AbortController();
    api<Policy[]>("/policies", { signal: c.signal })
      .then(setPolicies)
      .catch((e) => !c.signal.aborted && setError(String(e)));
    api<Connector[]>("/connectors", { signal: c.signal })
      .then(setConnectors)
      .catch((e) => !c.signal.aborted && setError(String(e)));
    api<BuiltinConnector[]>("/builtin-connectors", { signal: c.signal })
      .then(setBuiltin)
      .catch((e) => !c.signal.aborted && setError(String(e)));
    return () => c.abort();
  }, [generation]);

  async function save(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const d = new FormData(e.currentTarget);
    const name =
      editing?.mode === "edit"
        ? editing.policy.name
        : (client ? "client:" : "") + normalize(String(d.get("name")));
    const models = d.getAll("models").map(String);
    const allowedConnectors = d.getAll("connectors").map(String);
    if (
      editing?.mode === "create" &&
      (!normalize(String(d.get("name"))) || normalize(String(d.get("name"))).startsWith("client:"))
    ) {
      setError(
        "Enter a name without the client: prefix. Select Service client for an application.",
      );
      return;
    }
    if (models.length === 0) {
      setError("Pick at least one model.");
      return;
    }
    if (editing?.mode === "create" && policies.some((p) => p.name === name)) {
      setError(`${name} already has a policy. Edit it in the list instead.`);
      return;
    }
    setBusy(true);
    setError("");
    try {
      const draft: Policy = {
        name,
        allowed_models: models,
        allowed_connectors: allowedConnectors,
        rpm: Number(d.get("rpm")),
        concurrency: Number(d.get("concurrency")),
        monthly_budget_microusd: Math.round(Number(d.get("budget") || 0) * 1e6),
      };
      if ((e.nativeEvent as SubmitEvent).submitter?.getAttribute("value") === "preview") {
        setPreview(
          await api<Preview>("/policies/preview", {
            method: "POST",
            body: JSON.stringify({ draft, include: d.getAll("include") }),
          }),
        );
        return;
      }
      if (impact.disabled || missing.length) return;
      await api("/policies", { method: "PUT", body: JSON.stringify(draft) });
      setSaved(client || current ? "" : name);
      setEditing(null);
      await load();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!deleting) return;
    setBusy(true);
    try {
      await api(`/policies?name=${encodeURIComponent(deleting.name)}`, { method: "DELETE" });
      setError("");
      await load();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setDeleting(null);
    }
  }

  const defaults = editing?.mode === "edit" ? editing.policy : editing?.template;
  const impact = useImpact("policy", editing?.mode === "edit" ? editing.policy.name : "");
  const current = editing?.mode === "edit" ? editing.policy : null;
  return (
    <div className="split">
      <section className="panel split-main" aria-label="Access policies">
        <PanelHeading
          title="Policies"
          description={
            <>
              Set limits once and reuse them on API keys or in Settings → Roles. A service client
              uses its client ID. Changes apply to all linked keys.
            </>
          }
        >
          {editing?.mode !== "create" ? (
            <button className="primary" onClick={() => setEditing({ mode: "create" })}>
              Create policy
            </button>
          ) : null}
        </PanelHeading>
        {!ssoOn ? (
          <p className="notice" role="note">
            SSO is off. Policies still work for linked API keys.
          </p>
        ) : null}
        <ErrorNote error={error} />
        {saved && !editing && policies.some((p) => p.name === saved) && (
          <div className="notice actions">
            Policy {saved} saved.{" "}
            <button onClick={() => next("keys", saved)}>Create key for {saved}</button>
          </div>
        )}
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Policy</th>
                <th>Models</th>
                <th>Connectors</th>
                <th>Rate limits</th>
                <th>Monthly budget per identity</th>
                <th>
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {policies.map((p) => (
                <tr key={p.name}>
                  <td>
                    <strong className="mono">{p.name}</strong>
                    <small>
                      {p.name.startsWith("client:") ? "Service client" : "API keys or roles"}
                    </small>
                  </td>
                  <td>
                    <span className="chips">
                      {p.allowed_models.map((m) => (
                        <span className={`chip ${catalog.models[m] ? "" : "warn-text"}`} key={m}>
                          {m}
                        </span>
                      ))}
                    </span>
                  </td>
                  <td>
                    {p.allowed_connectors.length ? (
                      <span className="chips">
                        {p.allowed_connectors.map((c) => (
                          <span
                            className={`chip ${connectors.some((x) => x.name === c) || builtin.some((x) => x.name === c) ? "" : "warn-text"}`}
                            key={c}
                          >
                            {c}
                          </span>
                        ))}
                      </span>
                    ) : (
                      <span className="hint">None</span>
                    )}
                  </td>
                  <td>
                    {formatNumber(p.rpm)} per minute
                    <small>{formatNumber(p.concurrency)} at once</small>
                  </td>
                  <td>
                    {p.monthly_budget_microusd ? money(p.monthly_budget_microusd) : "No limit"}
                  </td>
                  <td>
                    <div className="actions end">
                      <button
                        disabled={busy}
                        onClick={() => setEditing({ mode: "edit", policy: p })}
                      >
                        Edit
                      </button>
                      <button
                        disabled={busy}
                        onClick={() => setEditing({ mode: "create", template: p })}
                      >
                        Use as template
                      </button>
                      <button onClick={() => setDeleting(p)}>Delete</button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {policies.length === 0 && !error ? (
          <Empty title="No policies yet.">
            <p>
              Until a policy matches, every IdP token is refused on <code>/v1</code> with{" "}
              <code>no_access_policy</code>. Gateway API keys are not affected.
            </p>
          </Empty>
        ) : null}
      </section>
      {editing ? (
        <aside className="panel side-panel" aria-labelledby="policy-form-title">
          <form
            onSubmit={save}
            onChange={(e) => {
              setPreview(null);
              const d = new FormData(e.currentTarget);
              setSelection({
                names: d.getAll("models").map(String),
                budget: Number(d.get("budget")),
              });
            }}
            className="stack"
            key={JSON.stringify([editing.mode, defaults?.name])}
          >
            <div className="side-head">
              <h2 id="policy-form-title">{current ? `Edit ${current.name}` : "Create policy"}</h2>
              <button
                type="button"
                className="icon"
                aria-label="Close"
                onClick={() => setEditing(null)}
              >
                <CloseIcon />
              </button>
            </div>
            <fieldset
              disabled={busy}
              className="stack"
              style={{ border: 0, padding: 0, minWidth: 0 }}
            >
              {!current && defaults && (
                <small>
                  Copied from {defaults.name}. Changes to this new policy are independent.
                </small>
              )}
              {current ? null : (
                <>
                  <label className="field">
                    Use for
                    <select
                      value={client ? "client" : "shared"}
                      onChange={(e) => setClient(e.target.value === "client")}
                    >
                      <option value="shared">API keys or roles</option>
                      <option value="client">Service client</option>
                    </select>
                  </label>
                  <label className="field">
                    {client ? "Client ID" : "Policy name"}
                    <input
                      name="name"
                      required
                      maxLength={client ? 193 : 200}
                      autoComplete="off"
                      spellCheck={false}
                      placeholder={client ? "ai-service" : "Engineering"}
                    />
                    <small>
                      {client
                        ? "Enter the application ID. The client: prefix is added automatically."
                        : "Assign this policy when creating an API key or in Settings → Roles."}
                    </small>
                  </label>
                </>
              )}
              <fieldset>
                <legend>Models</legend>
                {Object.keys(catalog.models).map((n) => (
                  <label className="checkbox" key={n}>
                    <input
                      name="models"
                      type="checkbox"
                      value={n}
                      defaultChecked={defaults ? defaults.allowed_models.includes(n) : alias === n}
                    />
                    {n}
                  </label>
                ))}
              </fieldset>
              <fieldset>
                <legend>Connectors</legend>
                {builtin.map((c) => (
                  <label className="checkbox" key={c.name}>
                    <input
                      name="connectors"
                      type="checkbox"
                      value={c.name}
                      defaultChecked={
                        defaults ? defaults.allowed_connectors.includes(c.name) : false
                      }
                    />
                    {c.name}
                    <span className="hint">
                      {c.configured
                        ? " (built in)"
                        : " (built in, not set up in the configuration)"}
                    </span>
                  </label>
                ))}
                {connectors.length ? (
                  connectors.map((c) => (
                    <label className="checkbox" key={c.name}>
                      <input
                        name="connectors"
                        type="checkbox"
                        value={c.name}
                        defaultChecked={
                          defaults ? defaults.allowed_connectors.includes(c.name) : false
                        }
                      />
                      {c.name}
                      {c.enabled ? null : <span className="hint"> (off)</span>}
                    </label>
                  ))
                ) : (
                  <small className="hint">
                    No connectors yet. An Owner adds them on Connectors.
                  </small>
                )}
              </fieldset>
              <div className="form-pair">
                <label className="field">
                  Requests per minute
                  <input
                    name="rpm"
                    type="number"
                    inputMode="numeric"
                    min="1"
                    max="100000"
                    defaultValue={defaults?.rpm ?? 30}
                    required
                  />
                </label>
                <label className="field">
                  Requests at once
                  <input
                    name="concurrency"
                    type="number"
                    inputMode="numeric"
                    min="1"
                    max="10000"
                    defaultValue={defaults?.concurrency ?? 2}
                    required
                  />
                </label>
              </div>
              <label className="field">
                Monthly budget per identity, USD
                <input
                  name="budget"
                  type="number"
                  inputMode="decimal"
                  min="0"
                  step="0.01"
                  placeholder="No limit"
                  defaultValue={
                    defaults?.monthly_budget_microusd ? defaults.monthly_budget_microusd / 1e6 : ""
                  }
                />
                <small>
                  Each person, client or key has a separate budget. Leave empty for no limit.
                </small>
              </label>
              {!client &&
                !current?.name.startsWith("client:") &&
                policies.some((p) => p.name !== current?.name && !p.name.startsWith("client:")) && (
                  <details>
                    <summary>Simulate overlapping role policies</summary>
                    <small>Only affects the preview. Linked keys use this policy alone.</small>
                    {policies
                      .filter((p) => p.name !== current?.name && !p.name.startsWith("client:"))
                      .map((p) => (
                        <label className="checkbox" key={p.name}>
                          <input type="checkbox" name="include" value={p.name} />
                          {p.name}
                        </label>
                      ))}
                  </details>
                )}
              {preview && (
                <>
                  <strong>
                    Effective access · {preview.sources.map((p) => p.name).join(" + ")}
                  </strong>
                  <PolicySummary policy={preview.effective} sources={preview.sources} />
                </>
              )}
              <button type="submit" value="preview">
                Preview access
              </button>
            </fieldset>
            <PricingWarning names={missing} catalog={catalog} onUpdated={onUpdated} />
            {impact.panel}
            <div className="actions">
              <button className="primary" disabled={busy || impact.disabled || missing.length > 0}>
                {busy ? "Saving…" : current ? "Save policy" : "Create policy"}
              </button>
              <button type="button" onClick={() => setEditing(null)}>
                Cancel
              </button>
            </div>
          </form>
        </aside>
      ) : null}
      {deleting ? (
        <ImpactDialog
          kind="policy"
          name={deleting.name}
          title={`Delete the policy for ${deleting.name}?`}
          confirmLabel="Delete policy"
          cancelLabel="Keep policy"
          busy={busy}
          onConfirm={remove}
          onCancel={() => setDeleting(null)}
        >
          <p>
            Active linked API keys prevent deletion. Tokens that only match this policy lose access.
            Their request history stays in the logs.
          </p>
        </ImpactDialog>
      ) : null}
    </div>
  );
}
