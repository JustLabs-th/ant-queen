"use client";

import { useEffect, useState } from "react";
import { api, type Model } from "@/lib/api";
import { ModelEditor } from "./settings";
import { ErrorNote, PanelHeading, StatusPill } from "./ui";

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
const labels: Record<string, string> = {
  eligible: "Eligible pool replica",
  not_eligible: "No eligible replica",
  not_advertised: "Not advertised",
  unknown: "Unknown evidence",
  pool_missing: "Pool not registered",
  invalid_provider: "Invalid or missing provider",
  credential_missing: "Credential missing",
  route_unverified: "Route configuration unverified",
  unverified: "Outside pool evidence",
};

export function ModelManagementPanel({
  generation,
  owner,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Model management center">
      <PanelHeading
        title="Model management center"
        description="Discover exact model IDs, inspect pool availability, and create aliases with explicit deployment metadata."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close model center" : "Open model center"}
        </button>
      </PanelHeading>
      {open && (
        <ModelCenter generation={generation} owner={owner} onCatalogChange={onCatalogChange} />
      )}
    </section>
  );
}

function ModelCenter({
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
  const [direct, setDirect] = useState("");
  const [obs, setObs] = useState<Observation | null>(null);
  const [selected, setSelected] = useState<Selection | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const c = new AbortController();
    setView(null);
    setObs(null);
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
  const directProvider = engineProviders.find((p) => p.name === direct);

  async function discover() {
    if (!owner || !directProvider?.importable || busy) return;
    setError("");
    setMessage("");
    setObs(null);
    setSelected(null);
    setBusy(true);
    try {
      const result = await api<Observation>(
        "/infrastructure/engine-providers/" + encodeURIComponent(directProvider.name) + "/discover",
        { method: "POST" },
      );
      setObs(result);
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

  const aliasMatches = (a: Alias) =>
    (!status || a.status === status) &&
    matches(a.name, a.model.model, a.model.provider, a.pool ?? "");
  const poolModelMatches = (m: PoolModel) =>
    (!pool || m.pool === pool) && matches(m.pool, m.model, ...m.engines);
  return (
    <>
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {message && (
          <p role="status" className="notice">
            {message}
          </p>
        )}
        <div className="actions">
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setMessage("");
              setReload((n) => n + 1);
            }}
          >
            Refresh model inventory
          </button>
          <a href="?view=models">Edit existing aliases in Models</a>
        </div>
        {!view && !error && (
          <p role="status" className="hint">
            Loading model inventory…
          </p>
        )}
        {view && (
          <>
            <p>
              <strong>{view.aliases.length}</strong> Queen aliases ·{" "}
              <strong>{view.inventory.models.length}</strong> observed pool/model pairs
            </p>
            {view.inventory.available ? (
              <p className="hint">
                Pool snapshot: {new Date(view.inventory.observed_at).toLocaleString()}. Eligibility
                is point-in-time admission evidence, not a live inference test or credential check.
              </p>
            ) : (
              <p className="hint">
                Controller model inventory unavailable. Catalog remains visible; pool availability
                is unknown.
              </p>
            )}
            {view.inventory.truncated && (
              <p className="hint">Model inventory truncated; absent models may still exist.</p>
            )}
            <label className="field">
              Search models and aliases
              <input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Alias, exact ID, provider or engine"
              />
            </label>
            <h3>Managed pool inventory</h3>
            <label className="field">
              Pool filter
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
            </label>
          </>
        )}
      </div>
      {view && (
        <>
          <div className="table-scroll">
            <table aria-label="Discovered pool models">
              <thead>
                <tr>
                  <th>Pool / exact model ID</th>
                  <th>Engine / replicas</th>
                  <th>Eligible now</th>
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
                        {m.eligible_replicas} / {m.replicas.length} replicas · {m.eligible_nodes}{" "}
                        nodes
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
                                    onClick={() => {
                                      setSelected({
                                        provider: p.name,
                                        model: m.model,
                                        kind: "pool",
                                      });
                                      setError("");
                                      setMessage("");
                                    }}
                                  >
                                    Import {m.model} via {p.name}
                                  </button>
                                )}
                                {!p.importable && <small>Route configuration unverified</small>}
                              </div>
                            ))}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="settings-body fill">
            {!view.inventory.models.some(poolModelMatches) && (
              <p className="hint">No matching observed pool models.</p>
            )}
            <h3>Registered direct engines</h3>
            <p className="hint">
              Discover through the existing registered engine interface. Owner only; no inference is
              sent. Other providers remain unverified.
            </p>
            {engineProviders.length > 0 ? (
              <>
                <label className="field">
                  Registered engine
                  <select
                    aria-label="Registered engine"
                    value={direct}
                    disabled={busy || !!selected}
                    onChange={(e) => {
                      setDirect(e.target.value);
                      setObs(null);
                      setError("");
                    }}
                  >
                    <option value="">Select engine</option>
                    {engineProviders.map((p) => (
                      <option key={p.name} value={p.name}>
                        {p.name} · {p.engine} · {p.node}
                      </option>
                    ))}
                  </select>
                </label>
                {owner && (
                  <div className="actions">
                    <button
                      type="button"
                      disabled={busy || !!selected || !directProvider?.importable}
                      onClick={() => void discover()}
                    >
                      Discover registered engine models
                    </button>
                  </div>
                )}
                {obs?.ready && (
                  <div>
                    <p className="hint">Observed {new Date(obs.observed_at).toLocaleString()}</p>
                    <ul>
                      {obs.models
                        .filter((id) => matches(id, direct))
                        .map((id) => (
                          <li key={id}>
                            <span className="actions">
                              <code className="mono">{id}</code>
                              {owner && (
                                <button
                                  type="button"
                                  disabled={busy || !!selected}
                                  onClick={() => {
                                    setSelected({
                                      provider: direct,
                                      model: id,
                                      kind: "registered_engine",
                                    });
                                    setError("");
                                    setMessage("");
                                  }}
                                >
                                  Import {id} via {direct}
                                </button>
                              )}
                            </span>
                          </li>
                        ))}
                    </ul>
                  </div>
                )}
              </>
            ) : (
              <p className="hint">No registered direct engines.</p>
            )}
            {selected && owner && (
              <aside className="panel" aria-label="Import model alias">
                <div className="settings-body">
                  <p>
                    Import a new alias for {selected.provider} → {selected.model}. Enter explicit
                    limits and optional metadata; Queen will recheck the exact model and target
                    before saving.
                  </p>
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
                    onCancel={() => {
                      if (!busy) setSelected(null);
                    }}
                    onSave={save}
                  />
                </div>
              </aside>
            )}
            <h3>Queen aliases and metadata</h3>
            <label className="field">
              Alias mapping status
              <select
                aria-label="Alias mapping status"
                value={status}
                onChange={(e) => setStatus(e.target.value)}
              >
                <option value="">All statuses</option>
                {Object.entries(labels).map(([value, label]) => (
                  <option value={value} key={value}>
                    {label}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <div className="table-scroll">
            <table aria-label="Queen model aliases">
              <thead>
                <tr>
                  <th>Alias / exact model</th>
                  <th>Provider / pool</th>
                  <th>Mapping evidence</th>
                  <th>Declared metadata</th>
                </tr>
              </thead>
              <tbody>
                {view.aliases.filter(aliasMatches).map((a) => (
                  <tr key={a.name}>
                    <td>
                      <strong>{a.name}</strong>
                      <small className="mono">{a.model.model}</small>
                    </td>
                    <td>
                      {a.model.provider}
                      <small>{a.pool || "Direct / external"}</small>
                    </td>
                    <td>
                      <StatusPill
                        state={statusTone[a.status] ?? "pending"}
                        label={labels[a.status] ?? "Unknown evidence"}
                      />
                    </td>
                    <td>
                      <div>
                        Context: {a.model.context_window_tokens?.toLocaleString() ?? "Unknown"}
                      </div>
                      <div>Quantization: {a.model.quantization || "Unknown"}</div>
                      <div>
                        Limits: {a.model.max_input_tokens.toLocaleString()} in /{" "}
                        {a.model.max_output_tokens.toLocaleString()} out
                      </div>
                      <small>
                        Images: {capability(a.model.images)} · PDF: {capability(a.model.pdf)} ·
                        Thinking: {capability(a.model.thinking)}
                      </small>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="settings-body fill">
            {!view.aliases.some(aliasMatches) && <p className="hint">No matching Queen aliases.</p>}
            <p className="hint">
              Context, quantization and model-level capabilities are operator declarations.
              Inventory never infers them from a model name.
            </p>
          </div>
        </>
      )}
    </>
  );
}
const capability = (val?: boolean) => (val === undefined ? "Unknown" : val ? "Yes" : "No");
const statusTone: Record<string, string> = {
  eligible: "online",
  not_eligible: "offline",
  not_advertised: "offline",
  pool_missing: "offline",
  invalid_provider: "offline",
  credential_missing: "offline",
  route_unverified: "degraded",
  unknown: "pending",
  unverified: "pending",
};
