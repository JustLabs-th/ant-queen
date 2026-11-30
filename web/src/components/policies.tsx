"use client";
import { useCallback, useEffect, useState } from "react";
import { api, type BuiltinConnector, type Catalog, type Connector, type Policy } from "@/lib/api";
import { formatNumber, money } from "@/lib/format";
import { CloseIcon, ConfirmDialog, Empty, ErrorNote, PanelHeading } from "./ui";

type Editing = { mode: "create" } | { mode: "edit"; policy: Policy } | null;

/** Leading "/" is ignored by the gateway, so strip it here too to show the stored name. */
const normalize = (name: string) => name.trim().replace(/^\//, "");

export function PoliciesPanel({
  catalog,
  ssoOn,
  generation,
}: {
  catalog: Catalog;
  ssoOn: boolean;
  generation: number;
}) {
  const [policies, setPolicies] = useState<Policy[]>([]);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<Editing>(null);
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
    const name = editing?.mode === "edit" ? editing.policy.name : normalize(String(d.get("name")));
    const models = d.getAll("models").map(String);
    const allowedConnectors = d.getAll("connectors").map(String);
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
      await api("/policies", {
        method: "PUT",
        body: JSON.stringify({
          name,
          allowed_models: models,
          allowed_connectors: allowedConnectors,
          groups: String(d.get("groups") ?? "")
            .split("\n")
            .map((g) => g.trim())
            .filter(Boolean),
          rpm: Number(d.get("rpm")),
          concurrency: Number(d.get("concurrency")),
          monthly_budget_microusd: Math.round(Number(d.get("budget") || 0) * 1e6),
        }),
      });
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

  const current = editing?.mode === "edit" ? editing.policy : null;
  return (
    <div className="split">
      <section className="panel split-main" aria-label="Access policies">
        <PanelHeading
          title="Policies"
          description={
            <>
              Name a policy after an IdP group, or <code>client:&lt;client id&gt;</code> for a
              service client. A token that matches several policies gets the most permissive
              combination; a token that matches none is refused.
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
            SSO is off, so no IdP tokens reach the gateway. These policies take effect once
            <code> auth.mode </code> is <code>oidc</code>.
          </p>
        ) : null}
        <ErrorNote error={error} />
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Group or client</th>
                <th>Models</th>
                <th>Connectors</th>
                <th>Rate limits</th>
                <th>Monthly budget, per person</th>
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
                    <small>{p.name.startsWith("client:") ? "Service client" : "IdP group"}</small>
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
                      <button onClick={() => setEditing({ mode: "edit", policy: p })}>Edit</button>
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
          <form onSubmit={save} className="stack" key={current?.name ?? "new"}>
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
            {current ? null : (
              <label className="field">
                Group or client
                <input
                  name="name"
                  required
                  maxLength={200}
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="llm-users or client:ai-service…"
                />
                <small>
                  Match the group name in the token&apos;s groups claim. A leading “/” is ignored.
                </small>
              </label>
            )}
            <label className="field">
              Groups it applies to
              <textarea
                name="groups"
                rows={3}
                spellCheck={false}
                defaultValue={current?.groups?.join("\n") ?? ""}
                placeholder="One per line. Leave empty to use the group named like the policy."
              />
              <small>
                Several groups can share one policy. People in any of them get these models and limits.
              </small>
            </label>
            <fieldset>
              <legend>Models</legend>
              {Object.keys(catalog.models).map((n) => (
                <label className="checkbox" key={n}>
                  <input
                    name="models"
                    type="checkbox"
                    value={n}
                    defaultChecked={current ? current.allowed_models.includes(n) : true}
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
                    defaultChecked={current ? current.allowed_connectors.includes(c.name) : false}
                  />
                  {c.name}
                  <span className="hint">
                    {c.configured ? " (built in)" : " (built in, not set up in the configuration)"}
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
                      defaultChecked={current ? current.allowed_connectors.includes(c.name) : false}
                    />
                    {c.name}
                    {c.enabled ? null : <span className="hint"> (off)</span>}
                  </label>
                ))
              ) : (
                <small className="hint">No connectors yet. An Owner adds them on Connectors.</small>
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
                  defaultValue={current?.rpm ?? 30}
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
                  defaultValue={current?.concurrency ?? 2}
                  required
                />
              </label>
            </div>
            <label className="field">
              Monthly budget per person, USD
              <input
                name="budget"
                type="number"
                inputMode="decimal"
                min="0"
                step="0.01"
                placeholder="No limit"
                defaultValue={
                  current?.monthly_budget_microusd ? current.monthly_budget_microusd / 1e6 : ""
                }
              />
              <small>
                Each person or service client has their own budget. Leave empty for no limit.
              </small>
            </label>
            <div className="actions">
              <button className="primary" disabled={busy}>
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
        <ConfirmDialog
          title={`Delete the policy for ${deleting.name}?`}
          confirmLabel="Delete policy"
          cancelLabel="Keep policy"
          busy={busy}
          onConfirm={remove}
          onCancel={() => setDeleting(null)}
        >
          <p>
            Tokens that only match this policy are refused on their next request. Their request
            history stays in the logs.
          </p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
