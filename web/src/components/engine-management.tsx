"use client";

import { useEffect, useState } from "react";
import { api, type Catalog } from "@/lib/api";
import { ConfirmDialog, Empty, ErrorNote, Modal, PanelHeading, StatusPill } from "./ui";
import {
  EngineCapabilityStatus,
  engineCacheLabel,
  isEngineRegistry,
  type EngineCapabilities,
  type EngineDescriptor,
} from "./engine-capabilities";

type Node = { id: string; host: string; kind: string; cluster?: string };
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
  kinds: EngineDescriptor[];
  inventory_available: boolean;
};
type Observation = {
  ready: boolean;
  engine: string;
  models: string[];
  capabilities: EngineCapabilities;
  metrics: {
    running_requests: number | null;
    waiting_requests: number | null;
    kv_cache_ratio: number | null;
  };
  observed_at: string;
  error?: string;
};
function isObservation(value: Observation | null): value is Observation {
  return (
    !!value &&
    typeof value.ready === "boolean" &&
    typeof value.engine === "string" &&
    typeof value.observed_at === "string" &&
    Array.isArray(value.models) &&
    value.models.every((model) => typeof model === "string") &&
    !!value.capabilities &&
    typeof value.capabilities === "object" &&
    !!value.metrics &&
    typeof value.metrics === "object"
  );
}

const maxInputTokens = 10_000_000;
const maxOutputTokens = 1_000_000;
const maxPrice = 1_000_000;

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
const emptyDraft = (engine: string): Draft => ({
  name: "",
  node: "",
  engine,
  scheme: "http",
  port: 8000,
  api_key: "",
});

function ProbeResult({ result }: { result: Observation }) {
  return (
    <div role="status">
      <p>
        <StatusPill
          state={result.ready ? "online" : "offline"}
          label={result.ready ? "Connection ready" : "Connection not ready"}
        />{" "}
        · {result.engine} · {new Date(result.observed_at).toLocaleString()}
      </p>
      <ErrorNote error={result.error ?? ""} />
      <EngineCapabilityStatus capabilities={result.capabilities} />
      <p>
        Running: {result.metrics.running_requests ?? "—"} · Waiting:{" "}
        {result.metrics.waiting_requests ?? "—"} · {engineCacheLabel(result.engine)}:{" "}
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
  node,
  onSetupAlias,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  setupNode?: string;
  /** Show only this machine's engines and add new ones to it; unlike setupNode, keeps remove and key rotation. */
  node?: string;
  onSetupAlias?: (provider: string, model: string, alias: string) => void;
}) {
  const [view, setView] = useState<View | null>(null);
  const [catalog, setCatalog] = useState<Catalog | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [tested, setTested] = useState<Observation | null>(null);
  const [observations, setObservations] = useState<Record<string, Observation>>({});
  const [importing, setImporting] = useState<ImportDraft | null>(null);
  const [busy, setBusy] = useState(false);
  const [removeTarget, setRemoveTarget] = useState<Registered | null>(null);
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
          !isEngineRegistry(next.kinds)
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
      const result = await api<Observation | null>(
        save ? endpoint + "/" + encodeURIComponent(draft.name) : endpoint + "/test",
        { method: save ? "PUT" : "POST", body: JSON.stringify(draft) },
      );
      if (save) {
        if (isObservation(result)) setObservations((old) => ({ ...old, [draft.name]: result }));
        else
          setActionError(
            "Registration returned an invalid observation. Use Discover models to check the saved engine.",
          );
        setNotice(`${draft.name} registered in the Queen provider catalog.`);
        setDraft(null);
        setTested(null);
        setRefresh((n) => n + 1);
        onCatalogChange();
      } else {
        if (!isObservation(result)) throw new Error("Invalid engine observation response");
        setTested(result);
      }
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
      const result = await api<Observation | null>(
        endpoint + "/" + encodeURIComponent(engine.name) + "/discover",
        {
          method: "POST",
        },
      );
      if (!isObservation(result)) throw new Error("Invalid engine observation response");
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

  function cancelImport() {
    setImporting(null);
    setActionError("");
  }

  function cancelDraft() {
    setDraft(null);
    setTested(null);
    setActionError("");
  }

  const scope = setupNode ?? node;
  const visibleNodes = view?.nodes.filter((n) => !scope || n.id === scope) ?? [];
  const visibleEngines = view?.engines.filter((e) => !scope || e.node === scope) ?? [];
  const engineKinds = view?.kinds ?? [];
  const defaultEngine = engineKinds.find((kind) => kind.name === "vllm") ?? engineKinds[0];
  const selectedEngine = engineKinds.find((kind) => kind.name === draft?.engine);
  const selected = visibleNodes.find((node) => node.id === draft?.node);
  const valid =
    !!draft &&
    !!selected &&
    !!selectedEngine &&
    /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(draft.name) &&
    draft.port >= 1 &&
    draft.port <= 65535 &&
    Number.isInteger(draft.port) &&
    draft.api_key.length > 0 &&
    draft.api_key === draft.api_key.trim();
  const validAlias =
    !!importing &&
    importing.alias.trim() !== "" &&
    importing.alias === importing.alias.trim() &&
    !catalog?.models[importing.alias] &&
    [
      [importing.input, maxInputTokens],
      [importing.output, maxOutputTokens],
    ].every(([text, limit]) => {
      const value = Number(text);
      return Number.isInteger(value) && value >= 1 && value <= Number(limit);
    }) &&
    [importing.inputPrice, importing.outputPrice].every((text) => {
      const value = Number(text);
      return text.trim() !== "" && Number.isFinite(value) && value >= 0 && value <= maxPrice;
    });

  return (
    <section className="panel" aria-label="Engine and model management">
      <PanelHeading
        title="Inference engines & models"
        description="Register a running OpenAI-compatible engine and discover its models."
      >
        {owner &&
          view?.inventory_available &&
          defaultEngine &&
          visibleNodes.length > 0 &&
          !error &&
          !draft &&
          !importing && (
            <button
              type="button"
              className="primary"
              disabled={busy}
              onClick={() => {
                setDraft({ ...emptyDraft(defaultEngine.name), node: scope ?? "" });
                setTested(null);
                setActionError("");
                setNotice("");
              }}
            >
              Add engine
            </button>
          )}
      </PanelHeading>
      <ErrorNote error={error} />
      {!draft && !importing && <ErrorNote error={actionError} />}
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      <div className="settings-body fill">
        {!view && !error && <p role="status">Loading engine inventory...</p>}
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
          <Modal
            title="Add inference engine"
            description="Queen tests the connection first. No model requests or server commands are sent."
            busy={busy}
            onClose={cancelDraft}
            footer={
              <>
                <button type="button" disabled={busy} onClick={cancelDraft}>
                  Cancel
                </button>
                <button type="button" disabled={!valid || busy} onClick={() => void onboard(false)}>
                  Test engine connection
                </button>
                <button
                  type="submit"
                  form="engine-form"
                  className="primary"
                  disabled={busy || !tested?.ready || !valid}
                >
                  Register engine
                </button>
              </>
            }
          >
            <ErrorNote error={actionError} />
            <form
              id="engine-form"
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                if (!busy && valid && tested?.ready) void onboard(true);
              }}
            >
              <fieldset className="form-pair" disabled={busy}>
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
                    disabled={!!scope}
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
                  <select
                    value={selectedEngine?.name ?? ""}
                    onChange={(e) => change({ engine: e.target.value })}
                  >
                    <option value="" disabled>
                      Select engine type
                    </option>
                    {engineKinds.map((kind) => (
                      <option key={kind.name} value={kind.name}>
                        {kind.name}
                        {kind.metric_contract ? "" : " (health and discovery only)"}
                      </option>
                    ))}
                  </select>
                </label>
                {selectedEngine && !selectedEngine.metric_contract && (
                  <p className="hint">
                    This adapter has no verified metrics for managed stop or restart.
                  </p>
                )}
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
                    required
                  />
                  <small>
                    Enter <code>none</code> if the engine does not require authentication.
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
            </form>
            {tested && <ProbeResult result={tested} />}
            <p>
              {busy
                ? "Running bounded read-only checks…"
                : "Registration repeats the test; no model requests or server commands are sent."}
            </p>
          </Modal>
        )}
        {view && visibleEngines.length === 0 && <Empty title="No registered engines" />}
        {visibleEngines.map((engine) => {
          const obs = observations[engine.name];
          const aliases = Object.entries(catalog?.models ?? {}).filter(
            ([, model]) => model.provider === engine.name,
          );
          const available = engine.node_current && !engine.shadowed && engine.configured;
          return (
            <article className="resource" key={engine.name} aria-label={engine.name}>
              <header className="resource-head">
                <h3>{engine.name}</h3>
                <span className="chip">{engine.engine}</span>
              </header>
              <dl className="facts">
                <div>
                  <dt>Machine</dt>
                  <dd>{engine.node}</dd>
                </div>
                <div>
                  <dt>Endpoint</dt>
                  <dd>
                    <code>{engine.base_url}</code>
                  </dd>
                </div>
                <div>
                  <dt>API key</dt>
                  <dd>{engine.configured ? "Saved" : "Missing"}</dd>
                </div>
                <div>
                  <dt>Queen aliases</dt>
                  <dd>
                    {aliases.length ? (
                      <span className="chips">
                        {aliases.map(([alias, model]) => (
                          <span className="chip" key={alias}>
                            {alias} → {model.model}
                          </span>
                        ))}
                      </span>
                    ) : (
                      "None yet"
                    )}
                  </dd>
                </div>
              </dl>
              {engine.shadowed ? (
                <p className="error">
                  Shadowed by operator config; manage the config entry instead.
                </p>
              ) : !engine.node_current ? (
                <p className="error">
                  Node identity unavailable or changed. Verify the node before new discovery or
                  import. Existing provider routing is unchanged.
                </p>
              ) : null}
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
                      onClick={() => setRemoveTarget(engine)}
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
            </article>
          );
        })}
        {importing && owner && (
          <Modal
            title="Create Queen model alias"
            description={`${importing.provider} → ${importing.model}`}
            busy={busy}
            onClose={cancelImport}
            footer={
              <>
                <button type="button" disabled={busy} onClick={cancelImport}>
                  Cancel
                </button>
                <button
                  type="submit"
                  form="alias-form"
                  className="primary"
                  disabled={busy || !validAlias}
                >
                  Create alias
                </button>
              </>
            }
          >
            <ErrorNote error={actionError} />
            <form
              id="alias-form"
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                if (!busy && validAlias) void saveAlias();
              }}
            >
              <fieldset className="form-pair" disabled={busy}>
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
                    max={maxInputTokens}
                    value={importing.input}
                    onChange={(e) => setImporting({ ...importing, input: e.target.value })}
                  />
                </label>
                <label className="field">
                  Max output tokens
                  <input
                    type="number"
                    min={1}
                    max={maxOutputTokens}
                    value={importing.output}
                    onChange={(e) => setImporting({ ...importing, output: e.target.value })}
                  />
                </label>
                <label className="field">
                  Input USD per million tokens
                  <input
                    type="number"
                    min={0}
                    max={maxPrice}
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
                    max={maxPrice}
                    step="any"
                    value={importing.outputPrice}
                    onChange={(e) => setImporting({ ...importing, outputPrice: e.target.value })}
                  />
                </label>
              </fieldset>
            </form>
            <p>
              Use explicit measured limits and cost policy. Zero price is allowed but budget-limited
              keys require nonzero calculated pricing. Policies are not modified.
            </p>
          </Modal>
        )}
      </div>
      {removeTarget && (
        <ConfirmDialog
          title={`Remove provider ${removeTarget.name}?`}
          confirmLabel="Remove provider"
          onConfirm={() => {
            setRemoveTarget(null);
            void remove(removeTarget);
          }}
          onCancel={() => setRemoveTarget(null)}
        >
          <p>The provider will be removed from Queen. The inference engine will keep running.</p>
        </ConfirmDialog>
      )}
    </section>
  );
}
