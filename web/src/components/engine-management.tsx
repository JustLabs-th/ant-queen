"use client";

import { useEffect, useState } from "react";
import { api, type Catalog } from "@/lib/api";

type Node = { id: string; host: string; kind: string; cluster?: string };
type Kind = { name: string; protocol: string; metric_contract: boolean };
type Registered = {
  name: string;
  node: string;
  engine: string;
  base_url: string;
  configured: boolean;
  node_current: boolean;
  shadowed: boolean;
  updated_at: string;
};
type View = {
  engines: Registered[];
  nodes: Node[];
  kinds: Kind[];
  inventory_available: boolean;
};
type Observation = {
  ready: boolean;
  engine: string;
  models: string[];
  capabilities: {
    health: boolean;
    discovery: boolean;
    metrics: boolean;
    idle_metrics: boolean;
    kv_cache: boolean;
    generated_tokens: boolean;
  };
  metrics: {
    running_requests: number | null;
    waiting_requests: number | null;
    kv_cache_ratio: number | null;
  };
  observed_at: string;
  error?: string;
};
type Draft = {
  name: string;
  node: string;
  engine: string;
  scheme: string;
  port: number;
  api_key: string;
};
type ImportDraft = {
  provider: string;
  model: string;
  alias: string;
  input: string;
  output: string;
  inputPrice: string;
  outputPrice: string;
};

const endpoint = "/infrastructure/engine-providers";
const emptyDraft = (): Draft => ({
  name: "",
  node: "",
  engine: "vllm",
  scheme: "http",
  port: 8000,
  api_key: "",
});

function ProbeResult({ result }: { result: Observation }) {
  return (
    <div role="status">
      <p>
        <strong>{result.ready ? "Connection ready" : "Connection not ready"}</strong> ·{" "}
        {result.engine} · {new Date(result.observed_at).toLocaleString()}
      </p>
      {result.error && <p className="error">{result.error}</p>}
      <p>
        Health: {result.capabilities.health ? "OK" : "Unavailable"} · Discovery:{" "}
        {result.capabilities.discovery ? "OK" : "Unavailable"} · Metrics:{" "}
        {result.capabilities.metrics ? "Available" : "Unavailable"} · Idle gauges:{" "}
        {result.capabilities.idle_metrics ? "Observed" : "Unknown"}
      </p>
      <p>
        Running: {result.metrics.running_requests ?? "—"} · Waiting:{" "}
        {result.metrics.waiting_requests ?? "—"} · KV cache:{" "}
        {result.metrics.kv_cache_ratio == null
          ? "—"
          : (100 * result.metrics.kv_cache_ratio).toFixed(1) + "%"}
      </p>
      <p>Discovered models: {result.models.length || 0}</p>
      {result.models.length > 0 && (
        <ul>
          {result.models.map((model) => (
            <li key={model}>{model}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function EngineManagementPanel({
  generation,
  owner,
  onCatalogChange,
  setupNode,
  onSetupAlias,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  setupNode?: string;
  onSetupAlias?: (provider: string, model: string, alias: string) => void;
}) {
  const [view, setView] = useState<View | null>(null);
  const [catalog, setCatalog] = useState<Catalog | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [tested, setTested] = useState<Observation | null>(null);
  const [observations, setObservations] = useState<Record<string, Observation>>({});
  const [importing, setImporting] = useState<ImportDraft | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [refresh, setRefresh] = useState(0);

  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const [next, models] = await Promise.all([
          api<View>(endpoint, { signal: c.signal }),
          api<Catalog>("/models", { signal: c.signal }),
        ]);
        if (
          !Array.isArray(next.engines) ||
          !Array.isArray(next.nodes) ||
          !Array.isArray(next.kinds)
        ) {
          throw new Error("Invalid engine inventory response");
        }
        if (!c.signal.aborted) {
          setView(next);
          setCatalog(models);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) setError(String(e));
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 10000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);

  function change(patch: Partial<Draft>) {
    setDraft((old) => old && { ...old, ...patch });
    setTested(null);
    setActionError("");
  }

  async function onboard(save: boolean) {
    if (!draft) return;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      const result = await api<Observation>(
        save ? endpoint + "/" + encodeURIComponent(draft.name) : endpoint + "/test",
        { method: save ? "PUT" : "POST", body: JSON.stringify(draft) },
      );
      if (save) {
        setObservations((old) => ({ ...old, [draft.name]: result }));
        setNotice(`${draft.name} registered in the Queen provider catalog.`);
        setDraft(null);
        setTested(null);
        setRefresh((n) => n + 1);
        onCatalogChange();
      } else setTested(result);
    } catch (e) {
      setActionError(String(e));
      setTested(null);
    } finally {
      setBusy(false);
    }
  }

  async function discover(engine: Registered) {
    setBusy(true);
    setActionError("");
    setObservations((old) => {
      const next = { ...old };
      delete next[engine.name];
      return next;
    });
    try {
      const result = await api<Observation>(
        endpoint + "/" + encodeURIComponent(engine.name) + "/discover",
        {
          method: "POST",
        },
      );
      setObservations((old) => ({ ...old, [engine.name]: result }));
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function saveAlias() {
    if (!importing) return;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await api(endpoint + "/" + encodeURIComponent(importing.provider) + "/aliases", {
        method: "POST",
        body: JSON.stringify({
          alias: importing.alias,
          model: {
            provider: importing.provider,
            model: importing.model,
            max_input_tokens: Number(importing.input),
            max_output_tokens: Number(importing.output),
            input_usd_per_million: Number(importing.inputPrice),
            output_usd_per_million: Number(importing.outputPrice),
          },
        }),
      });
      setNotice(
        `Alias ${importing.alias} created. Configure existing policies or API keys to grant access.`,
      );
      setImporting(null);
      setRefresh((n) => n + 1);
      onCatalogChange();
      onSetupAlias?.(importing.provider, importing.model, importing.alias);
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function remove(engine: Registered) {
    if (
      !window.confirm(
        `Remove Queen provider ${engine.name}? This does not stop or uninstall the engine.`,
      )
    )
      return;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await api("/providers/" + encodeURIComponent(engine.name), { method: "DELETE" });
      setObservations((old) => {
        const next = { ...old };
        delete next[engine.name];
        return next;
      });
      setNotice(`${engine.name} removed from the provider catalog.`);
      setRefresh((n) => n + 1);
      onCatalogChange();
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
    }
  }

  const visibleNodes = view?.nodes.filter((n) => !setupNode || n.id === setupNode) ?? [];
  const visibleEngines = view?.engines.filter((e) => !setupNode || e.node === setupNode) ?? [];
  const selected = visibleNodes.find((node) => node.id === draft?.node);
  const valid =
    !!draft &&
    !!selected &&
    /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(draft.name) &&
    draft.port >= 1 &&
    draft.port <= 65535 &&
    Number.isInteger(draft.port) &&
    draft.api_key.length > 0;
  const validAlias =
    !!importing &&
    importing.alias.trim() !== "" &&
    importing.alias === importing.alias.trim() &&
    !catalog?.models[importing.alias] &&
    [importing.input, importing.output].every(
      (x) => x !== "" && Number.isInteger(Number(x)) && Number(x) > 0,
    ) &&
    [importing.inputPrice, importing.outputPrice].every(
      (x) => x.trim() !== "" && Number.isFinite(Number(x)) && Number(x) >= 0,
    );

  return (
    <section className="panel" aria-label="Engine and model management">
      <div className="side-head">
        <h2>Inference engines &amp; models</h2>
        {owner &&
          view?.inventory_available &&
          visibleNodes.length > 0 &&
          !error &&
          !draft &&
          !importing && (
            <button
              type="button"
              className="primary"
              disabled={busy}
              onClick={() => {
                setDraft({ ...emptyDraft(), node: setupNode ?? "" });
                setTested(null);
                setActionError("");
                setNotice("");
              }}
            >
              Add engine
            </button>
          )}
      </div>
      <p>
        Register an already-running, OpenAI-compatible engine on a compute node. Queen uses its
        existing provider catalog and encrypted API keys. Engine type is selected explicitly;
        capabilities are observed.
      </p>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {actionError && (
        <p className="error" role="alert">
          {actionError}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
      {view && !view.inventory_available && (
        <p>
          Compute inventory is unavailable. Registered providers still appear; probing and
          onboarding require the controller.
        </p>
      )}
      {view?.inventory_available && !visibleNodes.length && (
        <p>Add a compute node with an eligible literal IP first.</p>
      )}
      {draft && owner && (
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault();
            if (tested?.ready) void onboard(true);
          }}
        >
          <h3>Register inference engine</h3>
          <fieldset disabled={busy}>
            <label className="field">
              Provider name
              <input
                value={draft.name}
                onChange={(e) => change({ name: e.target.value })}
                placeholder="spark-coding"
                maxLength={64}
              />
            </label>
            <label className="field">
              Compute node
              <select
                disabled={!!setupNode}
                value={draft.node}
                onChange={(e) => change({ node: e.target.value })}
              >
                <option value="">Select compute node…</option>
                {visibleNodes.map((node) => (
                  <option key={node.id} value={node.id}>
                    {node.id} — {node.host}
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Engine type
              <select value={draft.engine} onChange={(e) => change({ engine: e.target.value })}>
                {view?.kinds.map((kind) => (
                  <option key={kind.name} value={kind.name}>
                    {kind.name}
                    {kind.metric_contract ? "" : " (generic compatible)"}
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Protocol
              <select value={draft.scheme} onChange={(e) => change({ scheme: e.target.value })}>
                <option value="http">HTTP</option>
                <option value="https">HTTPS</option>
              </select>
            </label>
            <label className="field">
              Engine port
              <input
                type="number"
                value={draft.port || ""}
                min={1}
                max={65535}
                onChange={(e) => change({ port: Number(e.target.value) })}
              />
            </label>
            <label className="field">
              Engine API key
              <input
                type="password"
                value={draft.api_key}
                autoComplete="new-password"
                onChange={(e) => change({ api_key: e.target.value })}
                placeholder="Enter none for unauthenticated engine"
              />
              <small>
                API key is encrypted in the existing Queen provider catalog on save. Use HTTPS on
                untrusted networks.
              </small>
            </label>
          </fieldset>
          {selected && (
            <p>
              Provider endpoint:{" "}
              <code>
                {draft.scheme}://
                {selected.host.includes(":") ? "[" + selected.host + "]" : selected.host}:
                {draft.port}/v1
              </code>
            </p>
          )}
          <div className="actions">
            <button type="button" disabled={!valid || busy} onClick={() => void onboard(false)}>
              Test engine connection
            </button>
            <button type="submit" className="primary" disabled={busy || !tested?.ready || !valid}>
              Register engine
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                setDraft(null);
                setTested(null);
                setActionError("");
              }}
            >
              Cancel
            </button>
          </div>
          {tested && <ProbeResult result={tested} />}
          <p>
            {busy
              ? "Running bounded read-only checks…"
              : "Registration repeats the test; no model requests or server commands are sent."}
          </p>
        </form>
      )}
      {view && visibleEngines.length === 0 && (
        <p>
          No UI-registered engines. Existing providers and configured Fleet replicas continue to
          work.
        </p>
      )}
      {visibleEngines.map((engine) => {
        const obs = observations[engine.name];
        const aliases = Object.entries(catalog?.models ?? {}).filter(
          ([, model]) => model.provider === engine.name,
        );
        const available = engine.node_current && !engine.shadowed && engine.configured;
        return (
          <div key={engine.name}>
            <h3>
              {engine.name} · {engine.engine}
            </h3>
            <p>
              {engine.node} · <code>{engine.base_url}</code> ·{" "}
              {engine.configured ? "API key saved" : "No key"}
            </p>
            {engine.shadowed ? (
              <p className="error">Shadowed by operator config; manage the config entry instead.</p>
            ) : !engine.node_current ? (
              <p className="error">
                Node identity unavailable or changed. Verify the node before new discovery or
                import. Existing provider routing is unchanged.
              </p>
            ) : null}
            <p>
              Queen aliases:{" "}
              {aliases.map(([alias, model]) => `${alias} → ${model.model}`).join(" · ") || "None"}
            </p>
            {owner && !engine.shadowed && (
              <div className="actions">
                <button
                  type="button"
                  disabled={busy || !available || !!draft || !!importing}
                  onClick={() => void discover(engine)}
                >
                  Discover models
                </button>
                {!setupNode && <a href="/admin?view=providers">Rotate key in Providers</a>}
                {!setupNode && (
                  <button
                    type="button"
                    disabled={busy || !catalog || aliases.length > 0 || !!draft || !!importing}
                    onClick={() => void remove(engine)}
                  >
                    Remove engine
                  </button>
                )}
              </div>
            )}
            {obs && <ProbeResult result={obs} />}
            {owner && available && !draft && !importing && obs?.ready && (
              <div>
                <p>
                  Select a discovered model to create an alias. Limits and pricing are
                  operator-entered, not guessed.
                </p>
                {onSetupAlias &&
                  aliases
                    .filter(([, m]) => obs.models.includes(m.model))
                    .map(([alias, m]) => (
                      <button
                        type="button"
                        key={alias}
                        disabled={busy}
                        onClick={() => onSetupAlias(engine.name, m.model, alias)}
                      >
                        Use existing alias {alias}
                      </button>
                    ))}
                {obs.models.map((model) => (
                  <button
                    type="button"
                    key={model}
                    disabled={busy}
                    onClick={() => {
                      setImporting({
                        provider: engine.name,
                        model,
                        alias: "",
                        input: "",
                        output: "",
                        inputPrice: "",
                        outputPrice: "",
                      });
                      setActionError("");
                      setNotice("");
                    }}
                  >
                    Create alias for {model}
                  </button>
                ))}
              </div>
            )}
          </div>
        );
      })}
      {importing && owner && (
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault();
            if (validAlias) void saveAlias();
          }}
        >
          <h3>Create Queen model alias</h3>
          <p>
            {importing.provider} → {importing.model}
          </p>
          <fieldset disabled={busy}>
            <label className="field">
              Alias
              <input
                value={importing.alias}
                maxLength={120}
                onChange={(e) => setImporting({ ...importing, alias: e.target.value })}
                placeholder="coding-local"
              />
            </label>
            <label className="field">
              Max input tokens
              <input
                type="number"
                min={1}
                max={10000000}
                value={importing.input}
                onChange={(e) => setImporting({ ...importing, input: e.target.value })}
              />
            </label>
            <label className="field">
              Max output tokens
              <input
                type="number"
                min={1}
                max={1000000}
                value={importing.output}
                onChange={(e) => setImporting({ ...importing, output: e.target.value })}
              />
            </label>
            <label className="field">
              Input USD per million tokens
              <input
                type="number"
                min={0}
                max={1000000}
                step="any"
                value={importing.inputPrice}
                onChange={(e) => setImporting({ ...importing, inputPrice: e.target.value })}
              />
            </label>
            <label className="field">
              Output USD per million tokens
              <input
                type="number"
                min={0}
                max={1000000}
                step="any"
                value={importing.outputPrice}
                onChange={(e) => setImporting({ ...importing, outputPrice: e.target.value })}
              />
            </label>
          </fieldset>
          <p>
            Use explicit measured limits and cost policy. Zero price is allowed but budget-limited
            keys require nonzero calculated pricing. Policies are not modified.
          </p>
          <button type="submit" className="primary" disabled={busy || !validAlias}>
            Create alias
          </button>{" "}
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setImporting(null);
              setActionError("");
            }}
          >
            Cancel
          </button>
        </form>
      )}
    </section>
  );
}
