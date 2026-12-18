"use client";

import { useEffect, useState } from "react";
import { api, type Model } from "@/lib/api";
import { aliasesFor, needsAttention, statusLabels, statusTone } from "@/lib/model-inventory";
import { ModelEditor } from "./settings";
import { Empty, ErrorNote, Modal, PanelHeading, StatusPill } from "./ui";

type Pool = { pool: string; registered: number; observed: number };
type PoolModel = {
  pool: string;
  model: string;
  replicas: string[];
  engines: string[];
  eligible_replicas: number;
  eligible_nodes: number;
};
type Provider = {
  name: string;
  kind: "pool" | "registered_engine" | "external" | "invalid_pool";
  pool?: string;
  engine?: string;
  node?: string;
  source: string;
  configured: boolean;
  importable: boolean;
};
type Alias = { name: string; model: Model; status: string; pool?: string };
type View = {
  inventory: {
    schema_version: number;
    observed_at: string;
    available: boolean;
    truncated: boolean;
    pools: Pool[];
    models: PoolModel[];
  };
  providers: Provider[];
  aliases: Alias[];
};
type Observation = { ready: boolean; models: string[]; observed_at: string; error?: string };
type Selection = { provider: string; model: string; kind: "pool" | "registered_engine" };
const endpoint = "/infrastructure/model-inventory";
const capability = (val?: boolean) => (val === undefined ? "Unknown" : val ? "Yes" : "No");

/** Model management: which names clients can call, and which engine models still have no name. */
export function ModelManagementPanel({
  generation,
  owner,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [view, setView] = useState<View | null>(null);
  const [reload, setReload] = useState(0);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [query, setQuery] = useState("");
  const [pool, setPool] = useState("");
  const [status, setStatus] = useState("");
  const [seen, setSeen] = useState<Record<string, Observation>>({});
  const [selected, setSelected] = useState<Selection | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const c = new AbortController();
    setView(null);
    setSeen({});
    setSelected(null);
    setError("");
    void api<View>(endpoint, { signal: c.signal })
      .then((next) => {
        if (c.signal.aborted) return;
        if (
          next.inventory?.schema_version !== 1 ||
          !Array.isArray(next.inventory.models) ||
          !Array.isArray(next.inventory.pools) ||
          !Array.isArray(next.providers) ||
          !Array.isArray(next.aliases)
        ) {
          throw new Error("Model inventory is unavailable or unsupported.");
        }
        setView(next);
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation, reload]);

  const matches = (...values: string[]) =>
    values.some((value) => value.toLowerCase().includes(query.trim().toLowerCase()));
  const engineProviders = view?.providers.filter((p) => p.kind === "registered_engine") ?? [];

  async function checkModels(provider: Provider) {
    if (!owner || !provider.importable || busy) return;
    setError("");
    setMessage("");
    setBusy(true);
    try {
      const result = await api<Observation>(
        "/infrastructure/engine-providers/" + encodeURIComponent(provider.name) + "/discover",
        { method: "POST" },
      );
      setSeen((old) => ({ ...old, [provider.name]: result }));
      if (!result.ready) setError(result.error ?? "Discovery not ready.");
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function save(alias: string, model: Model) {
    if (!owner || !selected || busy) return;
    if (view?.aliases.some((a) => a.name === alias)) {
      setError(
        "Alias already exists. Choose a new name; existing aliases are never replaced here.",
      );
      return;
    }
    if (model.provider !== selected.provider || model.model !== selected.model) {
      setError("Model selection changed. Refresh and select again.");
      return;
    }
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const path =
        selected.kind === "pool"
          ? "/infrastructure/pool-model-aliases"
          : "/infrastructure/engine-providers/" +
            encodeURIComponent(selected.provider) +
            "/aliases";
      await api(path, { method: "POST", body: JSON.stringify({ alias, model }) });
      setSelected(null);
      setMessage(
        "Alias " + alias + " created. Review existing policy or API key grants before use.",
      );
      setReload((n) => n + 1);
      onCatalogChange();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  function choose(next: Selection) {
    setSelected(next);
    setError("");
    setMessage("");
  }

  const aliasMatches = (a: Alias) =>
    (!status || a.status === status) &&
    matches(a.name, a.model.model, a.model.provider, a.pool ?? "");
  const poolModelMatches = (m: PoolModel) =>
    (!pool || m.pool === pool) && matches(m.pool, m.model, ...m.engines);
  const showPools = !!view && (view.inventory.models.length > 0 || view.inventory.pools.length > 0);

  return (
    <div className="stack-panels" role="region" aria-label="Model management">
      {!selected && <ErrorNote error={error} />}
      {message && (
        <p role="status" className="notice">
          {message}
        </p>
      )}
      {!view && !error && (
        <p role="status" className="hint">
          Loading models…
        </p>
      )}
      {view && (
        <>
          <section className="panel" aria-label="Summary">
            <div className="metric-picker tiles">
              <div className="stat">
                <span className="stat-label">Queen aliases</span>
                <strong>{view.aliases.length}</strong>
                <small>Names clients can use</small>
              </div>
              <div className="stat">
                <span className="stat-label">Need attention</span>
                <strong>{view.aliases.filter((a) => needsAttention(a.status)).length}</strong>
                <small>Aliases that do not map to a working model</small>
              </div>
              <div className="stat">
                <span className="stat-label">Direct engines</span>
                <strong>{engineProviders.length}</strong>
                <small>Registered with Queen</small>
              </div>
              <div className="stat">
                <span className="stat-label">Pool models ready</span>
                <strong>
                  {view.inventory.available
                    ? view.inventory.models.filter((m) => m.eligible_replicas > 0).length
                    : "—"}
                </strong>
                <small>
                  {view.inventory.available
                    ? `Read ${new Date(view.inventory.observed_at).toLocaleTimeString()}`
                    : "Pool availability is unknown"}
                </small>
              </div>
            </div>
            {!view.inventory.available && (
              <div className="settings-body fill">
                <p className="hint">
                  Controller model inventory unavailable. Catalog remains visible; pool availability
                  is unknown.
                </p>
              </div>
            )}
            {view.inventory.truncated && (
              <div className="settings-body fill">
                <p className="hint">Model inventory truncated; absent models may still exist.</p>
              </div>
            )}
          </section>

          <section className="panel" aria-label="Queen aliases">
            <PanelHeading
              title="Aliases"
              description="The model names clients put in their requests, and what each one points at. Context and capabilities are what the operator declared, never guessed from a model name."
            >
              <a className="button" href="?view=models">
                Edit aliases in Models
              </a>
            </PanelHeading>
            <div className="settings-body fill">
              <div className="toolbar">
                <label className="field">
                  Search models and aliases
                  <input
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                    placeholder="Alias, exact ID, provider or engine"
                  />
                </label>
                <label className="field">
                  Mapping status
                  <select
                    aria-label="Mapping status"
                    value={status}
                    onChange={(e) => setStatus(e.target.value)}
                  >
                    <option value="">All statuses</option>
                    {Object.entries(statusLabels).map(([value, label]) => (
                      <option value={value} key={value}>
                        {label}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
              {view.aliases.filter(aliasMatches).length > 0 ? (
                <div className="alias-grid">
                  {view.aliases.filter(aliasMatches).map((a) => (
                    <article className="resource" key={a.name} aria-label={a.name}>
                      <header className="resource-head">
                        <h3>{a.name}</h3>
                        <StatusPill
                          state={statusTone[a.status] ?? "pending"}
                          label={statusLabels[a.status] ?? "Not checked"}
                        />
                      </header>
                      <p className="mono alias-target">{a.model.model}</p>
                      <p className="hint">
                        via {a.model.provider} · {a.pool || "direct engine or external"}
                      </p>
                      <dl className="facts compact">
                        <div>
                          <dt>Context</dt>
                          <dd>{a.model.context_window_tokens?.toLocaleString() ?? "Unknown"}</dd>
                        </div>
                        <div>
                          <dt>Quantization</dt>
                          <dd>{a.model.quantization || "Unknown"}</dd>
                        </div>
                        <div>
                          <dt>Max input</dt>
                          <dd>{a.model.max_input_tokens.toLocaleString()}</dd>
                        </div>
                        <div>
                          <dt>Max output</dt>
                          <dd>{a.model.max_output_tokens.toLocaleString()}</dd>
                        </div>
                      </dl>
                      <p className="chips">
                        <span className="chip">Images: {capability(a.model.images)}</span>
                        <span className="chip">PDF: {capability(a.model.pdf)}</span>
                        <span className="chip">Thinking: {capability(a.model.thinking)}</span>
                      </p>
                    </article>
                  ))}
                </div>
              ) : (
                <Empty title={view.aliases.length ? "No matching aliases" : "No aliases yet"}>
                  {view.aliases.length
                    ? "Try a different search or status."
                    : "Add one from a model your engines serve, below."}
                </Empty>
              )}
            </div>
          </section>

          <section className="panel" aria-label="Models on your engines">
            <PanelHeading
              title="Give an engine's model a name"
              description="Ask an engine which models it serves, then add an alias clients can use. Nothing is sent to the model, and no existing alias is replaced."
            />
            <div className="settings-body fill">
              {engineProviders.length === 0 ? (
                <Empty title="No direct engines registered">
                  Register an engine on a machine first, under Machines &amp; engines.
                </Empty>
              ) : (
                engineProviders.map((p) => {
                  const result = seen[p.name];
                  return (
                    <article className="resource" key={p.name} aria-label={`Engine ${p.name}`}>
                      <header className="resource-head">
                        <h3>{p.name}</h3>
                        {p.engine && <span className="chip">{p.engine}</span>}
                        {owner && (
                          <button
                            type="button"
                            disabled={busy || !!selected || !p.importable}
                            onClick={() => void checkModels(p)}
                          >
                            Check models
                          </button>
                        )}
                      </header>
                      <p className="hint">
                        on {p.node ?? "an unknown machine"}
                        {!owner && " · only owners can check an engine"}
                      </p>
                      {result?.ready && (
                        <ul className="model-list" aria-label={`Models on ${p.name}`}>
                          {result.models
                            .filter((id) => matches(id, p.name))
                            .map((id) => {
                              const named = aliasesFor(view.aliases, p.name, id);
                              return (
                                <li key={id}>
                                  <code className="mono">{id}</code>
                                  {named.length > 0 && (
                                    <span className="hint">Already named {named.join(", ")}</span>
                                  )}
                                  {owner && (
                                    <button
                                      type="button"
                                      disabled={busy || !!selected}
                                      aria-label={`Add alias for ${id} via ${p.name}`}
                                      onClick={() =>
                                        choose({
                                          provider: p.name,
                                          model: id,
                                          kind: "registered_engine",
                                        })
                                      }
                                    >
                                      Add alias
                                    </button>
                                  )}
                                </li>
                              );
                            })}
                        </ul>
                      )}
                    </article>
                  );
                })
              )}
            </div>
          </section>

          {showPools && (
            <section className="panel" aria-label="Managed pool models">
              <PanelHeading
                title="Managed pools"
                description="Models seen on pool replicas. Ready is what the controller observed a moment ago, not a live test or a credential check."
              >
                {view.inventory.pools.length > 1 && (
                  <select
                    aria-label="Pool filter"
                    value={pool}
                    onChange={(e) => setPool(e.target.value)}
                  >
                    <option value="">All pools</option>
                    {view.inventory.pools.map((p) => (
                      <option key={p.pool} value={p.pool}>
                        {p.pool} ({p.observed}/{p.registered} observed)
                      </option>
                    ))}
                  </select>
                )}
              </PanelHeading>
              {view.inventory.models.some(poolModelMatches) ? (
                <div className="table-scroll">
                  <table aria-label="Discovered pool models">
                    <thead>
                      <tr>
                        <th>Pool / exact model ID</th>
                        <th>Engine / replicas</th>
                        <th>Ready now</th>
                        <th>Pool providers</th>
                      </tr>
                    </thead>
                    <tbody>
                      {view.inventory.models.filter(poolModelMatches).map((m) => {
                        const providers = view.providers.filter(
                          (p) => p.kind === "pool" && p.pool === m.pool,
                        );
                        return (
                          <tr key={JSON.stringify([m.pool, m.model])}>
                            <td>
                              <strong>{m.pool}</strong>
                              <small className="mono">{m.model}</small>
                            </td>
                            <td>
                              {m.engines.join(", ")}
                              <small>{m.replicas.join(", ")}</small>
                            </td>
                            <td>
                              {m.eligible_replicas} / {m.replicas.length} replicas ·{" "}
                              {m.eligible_nodes} machines
                            </td>
                            <td>
                              {!providers.length
                                ? "Create a pool provider in deployment management first."
                                : providers.map((p) => (
                                    <div key={p.name} className="actions">
                                      {p.name}
                                      {owner && p.importable && m.eligible_replicas > 0 && (
                                        <button
                                          type="button"
                                          disabled={busy || !!selected}
                                          aria-label={`Add alias for ${m.model} via ${p.name}`}
                                          onClick={() =>
                                            choose({
                                              provider: p.name,
                                              model: m.model,
                                              kind: "pool",
                                            })
                                          }
                                        >
                                          Add alias
                                        </button>
                                      )}
                                      {!p.importable && (
                                        <small>Route configuration unverified</small>
                                      )}
                                    </div>
                                  ))}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div className="settings-body fill">
                  <p className="hint">No matching observed pool models.</p>
                </div>
              )}
            </section>
          )}
        </>
      )}
      {selected && owner && (
        <Modal
          title="Add alias"
          description={`${selected.provider} → ${selected.model}`}
          busy={busy}
          onClose={() => setSelected(null)}
        >
          <p>
            Enter explicit limits and any metadata you know; Queen rechecks the exact model and
            target before saving.
          </p>
          <ErrorNote error={error} />
          <ModelEditor
            key={JSON.stringify(selected)}
            name=""
            providers={[selected.provider]}
            model={{
              provider: selected.provider,
              model: selected.model,
              max_input_tokens: 0,
              max_output_tokens: 0,
              input_usd_per_million: 0,
              output_usd_per_million: 0,
            }}
            fixedMapping
            bare
            onCancel={() => {
              if (!busy) setSelected(null);
            }}
            onSave={save}
          />
        </Modal>
      )}
    </div>
  );
}
