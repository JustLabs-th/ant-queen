"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, PanelHeading, StatusPill } from "./ui";

type Policy = {
  strategy: "weighted_least_inflight" | "adaptive" | "cache_aware";
  max_in_flight: number;
  max_waiting_requests: number;
  max_kv_cache_ratio: number;
};
type Pool = {
  pool: string;
  policy: Policy;
  revision: string;
  models: string[];
  models_truncated?: boolean;
  registered: number;
  available: number;
  in_flight: number;
  admitted: number;
  rejected: number;
  capacity_rejected: number;
  last_replica?: string;
};
type View = { editable: boolean; pools: Pool[] };
type Candidate = {
  id: string;
  node: string;
  eligible: boolean;
  reason?: string;
  score: number | null;
  in_flight: number;
  weight: number;
  max_in_flight: number;
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  prefix_cache_hit_ratio?: number | null;
  prefix_cache_queried_tokens?: number | null;
  memory_pressure: number | null;
  memory_kind?: string;
  header_latency_ms: number | null;
  latency_samples: number;
  admissions: number;
};
type Decision = {
  pool: string;
  model: string;
  stream: boolean;
  strategy: Policy["strategy"];
  selected?: string;
  signals: string[];
  candidates: Candidate[];
  pool_in_flight: number;
  pool_max_in_flight: number;
  capacity_blocked: boolean;
  observed_at: string;
};
type Draft = {
  pool: string;
  revision: string;
  strategy: Policy["strategy"];
  capacity: string;
  queue: string;
  kv: string;
};
const endpoint = "/infrastructure/routing";
const strategies = {
  weighted_least_inflight: "Weighted least in-flight",
  adaptive: "Adaptive (observed pressure)",
  cache_aware: "Cache-aware adaptive",
};
const reasonLabels: Record<string, string> = {
  not_registered: "Not registered",
  cordoned: "Node cordoned",
  not_active: "Not active",
  benchmarking: "Benchmarking",
  unready_or_stale: "Unready or stale health",
  replica_capacity: "Replica capacity reached",
  queue_unknown: "Required queue gauge unavailable",
  queue_limit: "Queue limit reached",
  kv_unknown: "Required KV gauge unavailable",
  kv_limit: "KV limit reached",
  model_not_advertised: "Model not advertised",
  pool_capacity: "Pool capacity reached",
};
const value = (n: number | null, unit = "") =>
  n == null ? "Unknown" : n.toLocaleString(undefined, { maximumFractionDigits: 2 }) + unit;
const pct = (n: number | null) => (n == null ? "Unknown" : value(n * 100, "%"));
const signalLabels: Record<string, string> = {
  weighted_in_flight: "Weighted in-flight",
  engine_running: "Engine running",
  engine_queue: "Engine queue",
  kv_cache: "KV cache",
  prefix_cache_hit_ratio: "Observed prefix cache hit rate",
  node_memory_pressure: "Node memory pressure",
  header_latency: "Upstream header latency",
};

export function RoutingManagementPanel({
  generation,
  owner,
  setupPool,
  onSetupPreview,
}: {
  generation: number;
  owner: boolean;
  setupPool?: string;
  onSetupPreview?: (model: string, selected: string) => void;
}) {
  const [view, setView] = useState<View | null>(null);
  const [pool, setPool] = useState("");
  const [draft, setDraft] = useState<Draft | null>(null);
  const [model, setModel] = useState<string | null>(null);
  const [stream, setStream] = useState(true);
  const [preview, setPreview] = useState<Decision | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const data = await api<View>(endpoint, { signal: c.signal });
        if (!c.signal.aborted) setView(Array.isArray(data.pools) ? data : null);
      } catch {
        if (!c.signal.aborted) setView(null);
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 5000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);

  const selected = setupPool
    ? view?.pools.find((p) => p.pool === setupPool)
    : (view?.pools.find((p) => p.pool === pool) ?? view?.pools[0]);
  const queryModel = model ?? selected?.models[0] ?? "";
  const integer = (s: string, max: number) =>
    s.trim() !== "" && Number.isInteger(Number(s)) && Number(s) >= 0 && Number(s) <= max;
  const validDraft =
    !!draft &&
    integer(draft.capacity, 640000) &&
    integer(draft.queue, 10000) &&
    draft.kv.trim() !== "" &&
    Number.isFinite(Number(draft.kv)) &&
    Number(draft.kv) >= 0 &&
    Number(draft.kv) <= 100;
  async function save() {
    if (!draft || !validDraft) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await api(endpoint + "/" + encodeURIComponent(draft.pool), {
        method: "PUT",
        body: JSON.stringify({
          revision: draft.revision,
          policy: {
            strategy: draft.strategy,
            max_in_flight: Number(draft.capacity),
            max_waiting_requests: Number(draft.queue),
            max_kv_cache_ratio: Number(draft.kv) / 100,
          },
        }),
      });
      setDraft(null);
      setPreview(null);
      setNotice("Routing policy saved. Existing in-flight requests are not interrupted.");
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }
  async function simulate() {
    if (!selected || !queryModel) return;
    setBusy(true);
    setPreview(null);
    setError("");
    try {
      const q = new URLSearchParams({ model: queryModel, stream: String(stream) });
      const d = await api<Decision>(
        endpoint + "/" + encodeURIComponent(selected.pool) + "/preview?" + q.toString(),
      );
      setPreview(d);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="panel" aria-label="Routing and capacity">
      <PanelHeading
        title="Routing"
        description="How requests are shared between the replicas of a pool, and a preview of where one would go."
        details="Weighted least in-flight is the default. Adaptive routing uses fresh comparable observations without sending extra generation requests. A preview is a snapshot, not a reservation."
      />
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {setupPool && view && !selected && (
          <p className="hint">Selected pool is no longer available. Return to the replica step.</p>
        )}
        {!view && (
          <p className="hint">
            Routing controller unavailable or older version. Existing routing is unchanged.
          </p>
        )}
        {view?.pools.length === 0 && <p className="hint">No configured replica pools.</p>}
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        {selected && (
          <>
            <label className="field">
              Routing pool
              <select
                value={selected.pool}
                disabled={busy || !!draft || !!setupPool}
                onChange={(e) => {
                  setPool(e.target.value);
                  setModel(null);
                  setPreview(null);
                  setError("");
                  setNotice("");
                }}
              >
                {view?.pools
                  .filter((p) => !setupPool || p.pool === setupPool)
                  .map((p) => (
                    <option key={p.pool}>{p.pool}</option>
                  ))}
              </select>
            </label>
            <p>
              <strong>{strategies[selected.policy.strategy]}</strong> · {selected.available}{" "}
              available / {selected.registered} registered · {selected.in_flight} in-flight /{" "}
              {selected.policy.max_in_flight || "unlimited"} pool capacity
            </p>
            <p className="hint">
              Admitted: {selected.admitted} · Rejected: {selected.rejected} · Pool capacity rejects:{" "}
              {selected.capacity_rejected} · Last selected: {selected.last_replica || "None"}
            </p>
            <p className="hint">
              Queue limit: {selected.policy.max_waiting_requests || "Off"} · KV limit:{" "}
              {selected.policy.max_kv_cache_ratio ? pct(selected.policy.max_kv_cache_ratio) : "Off"}
            </p>
            {owner && view?.editable && !draft && (
              <div className="actions">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => {
                    setDraft({
                      pool: selected.pool,
                      revision: selected.revision,
                      strategy: selected.policy.strategy,
                      capacity: String(selected.policy.max_in_flight),
                      queue: String(selected.policy.max_waiting_requests),
                      kv: String(selected.policy.max_kv_cache_ratio * 100),
                    });
                    setError("");
                    setNotice("");
                  }}
                >
                  Edit routing policy
                </button>
              </div>
            )}
            {!view?.editable && (
              <p className="hint">
                Policy is operator-configured and read-only. Enable routing_policy_path for
                persisted edits.
              </p>
            )}
            {draft && owner && (
              <form
                className="stack"
                onSubmit={(e) => {
                  e.preventDefault();
                  void save();
                }}
              >
                <h3>Edit {draft.pool} routing policy</h3>
                <fieldset className="stack" disabled={busy}>
                  <label className="field">
                    Strategy
                    <select
                      value={draft.strategy}
                      onChange={(e) =>
                        setDraft({ ...draft, strategy: e.target.value as Policy["strategy"] })
                      }
                    >
                      <option value="weighted_least_inflight">Weighted least in-flight</option>
                      <option value="adaptive">Adaptive (observed pressure)</option>
                      <option value="cache_aware">Cache-aware adaptive</option>
                    </select>
                  </label>
                  <div className="form-pair">
                    <label className="field">
                      Max pool in-flight
                      <input
                        type="number"
                        min={0}
                        max={640000}
                        step={1}
                        required
                        value={draft.capacity}
                        onChange={(e) => setDraft({ ...draft, capacity: e.target.value })}
                      />
                    </label>
                    <label className="field">
                      Max engine waiting requests
                      <input
                        type="number"
                        min={0}
                        max={10000}
                        step={1}
                        required
                        value={draft.queue}
                        onChange={(e) => setDraft({ ...draft, queue: e.target.value })}
                      />
                    </label>
                  </div>
                  <label className="field">
                    Max KV cache percent
                    <input
                      type="number"
                      min={0}
                      max={100}
                      step="any"
                      required
                      value={draft.kv}
                      onChange={(e) => setDraft({ ...draft, kv: e.target.value })}
                    />
                  </label>
                </fieldset>
                <p className="hint">
                  Zero disables a limit. Enabled queue or KV gates reject replicas without a fresh
                  gauge; all candidates may temporarily become unavailable. Lowering capacity does
                  not cancel requests.
                </p>
                <ErrorNote
                  error={
                    draft.revision !== selected.revision
                      ? "Policy changed since editing began. Cancel and reopen before saving."
                      : ""
                  }
                />
                <div className="actions">
                  <button
                    type="submit"
                    className="primary"
                    disabled={busy || !validDraft || draft.revision !== selected.revision}
                  >
                    Save routing policy
                  </button>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      setDraft(null);
                      setError("");
                    }}
                  >
                    Cancel
                  </button>
                </div>
              </form>
            )}
            <h3>Routing preview</h3>
            <label className="field">
              Exact model ID
              <input
                list="queen-routing-models"
                maxLength={512}
                disabled={busy}
                value={queryModel}
                onChange={(e) => {
                  setModel(e.target.value);
                  setPreview(null);
                }}
              />
              <datalist id="queen-routing-models">
                {selected.models.map((id) => (
                  <option key={id} value={id} />
                ))}
              </datalist>
            </label>
            {selected.models_truncated && (
              <p className="hint">
                Model suggestions truncated; enter the complete advertised model ID manually.
              </p>
            )}
            <label>
              <input
                type="checkbox"
                checked={stream}
                disabled={busy}
                onChange={(e) => {
                  setStream(e.target.checked);
                  setPreview(null);
                }}
              />{" "}
              Streaming request
            </label>
            <div className="actions">
              <button type="button" disabled={busy || !queryModel} onClick={() => void simulate()}>
                Preview routing
              </button>
            </div>
            {preview && (
              <>
                <p role="status" className="notice">
                  {preview.selected ? "Would select: " + preview.selected : "No eligible replica"} ·{" "}
                  {new Date(preview.observed_at).toLocaleString()}
                </p>
                {onSetupPreview && preview.selected && !draft && preview.pool === selected.pool && (
                  <div className="actions">
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => onSetupPreview(preview.model, preview.selected!)}
                    >
                      Use this routing preview
                    </button>
                  </div>
                )}
                <p>Signals used: {preview.signals.map((s) => signalLabels[s] || s).join(" · ")}</p>
                <p className="hint">
                  Latency is observed upstream response-header latency, not time to first token.
                  Unknown or stale measurements are not treated as zero.
                </p>
                <p className="hint">
                  Prefix hit rate is observed, not a prediction for the next request.
                </p>
              </>
            )}
          </>
        )}
      </div>
      {selected && preview && (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Replica</th>
                <th>Eligibility / score</th>
                <th>In-flight</th>
                <th>Running / queue</th>
                <th>KV cache</th>
                <th>Memory pressure</th>
                <th>Header latency</th>
              </tr>
            </thead>
            <tbody>
              {preview.candidates.map((c) => (
                <tr key={c.id}>
                  <td>
                    {c.id}
                    <small>{c.node}</small>
                  </td>
                  <td>
                    {c.eligible ? (
                      value(c.score)
                    ) : (
                      <StatusPill
                        state="offline"
                        label={reasonLabels[c.reason || ""] || c.reason}
                      />
                    )}
                  </td>
                  <td>
                    {c.in_flight} / {c.max_in_flight || "∞"}
                    <small>
                      Weight {c.weight} · admitted {c.admissions}
                    </small>
                  </td>
                  <td>
                    {value(c.running_requests)} / {value(c.waiting_requests)}
                  </td>
                  <td>
                    {pct(c.kv_cache_ratio)}
                    <small>Prefix hit: {pct(c.prefix_cache_hit_ratio ?? null)}</small>
                    <small>Queried tokens: {value(c.prefix_cache_queried_tokens ?? null)}</small>
                  </td>
                  <td>
                    {pct(c.memory_pressure)}
                    <small>
                      {c.memory_kind === "unified_host"
                        ? "Unified host"
                        : c.memory_kind === "peak_gpu"
                          ? "Peak GPU"
                          : ""}
                    </small>
                  </td>
                  <td>
                    {value(c.header_latency_ms, " ms")}
                    <small>{c.latency_samples} samples</small>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
