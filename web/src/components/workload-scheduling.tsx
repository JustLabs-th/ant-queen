"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";

type Tuning = {
  queue_limit: number;
  wait_ms: number;
  interactive_bytes: number;
  interactive_output_tokens: number;
};
type Capability = {
  model: string;
  max_request_bytes: number;
  max_output_tokens: number;
  context_tokens: number;
};
type Replica = {
  id: string;
  node: string;
  engine: string;
  kind: string;
  state: string;
  capability: Capability;
  memory_ratio?: number;
  kv_ratio?: number;
};
type Trace = {
  at: string;
  model: string;
  request_bytes: number;
  output_tokens: number;
  input_tokens?: number;
  reference_context_limit?: number;
  count_method?: "tokenize" | "render";
  tool_definitions?: number;
  history_tool_calls?: number;
  inline_images?: number;
  class: string;
  outcome: string;
  selected?: string;
  wait_ms: number;
  reasons: string[];
};
type Pool = {
  pool: string;
  revision: number;
  tuning: Tuning;
  max_memory_ratio: number;
  max_kv_ratio: number;
  queued: number;
  tokenizing?: number;
  token_admission?: {
    reference_replica: string;
    same_tokenizer_and_template: boolean;
    timeout_ms: number;
    render_chat?: {
      same_renderer_and_processor: boolean;
      allow_tools: boolean;
      allow_inline_images: boolean;
    };
  };
  admitted: number;
  rejected: number;
  timed_out: number;
  cancelled: number;
  replicas: Replica[];
  trace: Trace[];
};
type View = { schema_version: number; pools: Pool[] };
const endpoint = "/infrastructure/scheduling";
const fields: { key: keyof Tuning; label: string; min: number; max: number }[] = [
  { key: "queue_limit", label: "Queue slots (0 = no waiting)", min: 0, max: 64 },
  { key: "wait_ms", label: "Queue timeout (ms)", min: 10, max: 10000 },
  { key: "interactive_bytes", label: "Interactive request bytes", min: 256, max: 4194304 },
  { key: "interactive_output_tokens", label: "Interactive output tokens", min: 1, max: 32768 },
];
const ratio = (v?: number) => (v === undefined ? "Unknown" : (v * 100).toFixed(1) + "%");

export function WorkloadSchedulingPanel({
  generation,
  owner,
}: {
  generation: number;
  owner: boolean;
}) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Workload scheduling">
      <div className="side-head">
        <h2>Workload scheduling</h2>
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close workload scheduling" : "Open workload scheduling"}
        </button>
      </div>
      <p>
        Route requests using operator-defined workload envelopes, live engine pressure and bounded
        priority queues.
      </p>
      {open && <SchedulingControls key={generation} owner={owner} />}
    </section>
  );
}
function SchedulingControls({ owner }: { owner: boolean }) {
  const [pools, setPools] = useState<Pool[] | null>(null);
  const [selected, setSelected] = useState("");
  const [draft, setDraft] = useState<Tuning | null>(null);
  const [revision, setRevision] = useState(0);
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    if (busy) return;
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<View>(endpoint, { signal: c.signal });
        if (c.signal.aborted) return;
        if (v.schema_version !== 1 || !Array.isArray(v.pools))
          throw new Error("Unsupported scheduler inventory");
        setPools(v.pools);
      } catch {
        if (!c.signal.aborted) {
          setPools(null);
          setAck(false);
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 3000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [busy, refresh]);
  const pool = pools?.find((p) => p.pool === selected);
  const valid =
    !!draft &&
    fields.every(
      (f) => Number.isInteger(draft[f.key]) && draft[f.key] >= f.min && draft[f.key] <= f.max,
    );
  const stale = !!pool && pool.revision !== revision;
  function review(p?: Pool) {
    setSelected(p?.pool ?? "");
    setDraft(p?.tuning ?? null);
    setRevision(p?.revision ?? 0);
    setAck(false);
    setError("");
    setNotice("");
  }
  async function apply() {
    if (
      !owner ||
      !pool ||
      !draft ||
      !valid ||
      stale ||
      pool.queued !== 0 ||
      (pool.tokenizing ?? 0) > 0 ||
      !ack ||
      busy
    )
      return;
    setBusy(true);
    setAck(false);
    setError("");
    setNotice("");
    try {
      const result = await api<{ accepted: boolean }>(
        endpoint + "/" + encodeURIComponent(pool.pool),
        {
          method: "PUT",
          body: JSON.stringify({ revision, acknowledge: true, tuning: draft }),
        },
      );
      if (result?.accepted !== true) throw new Error("Queue tuning was not acknowledged.");
      setNotice("Queue tuning accepted. Reload current policy before another change.");
      setDraft(null);
    } catch (e) {
      setError(String(e));
      setPools(null);
    } finally {
      setBusy(false);
      setRefresh((v) => v + 1);
    }
  }
  return (
    <>
      <p>
        Text-only scheduling requires an explicit output budget. Context is measured in token-aware
        pools; other pools use request bytes as a proxy. Capability and pressure limits are operator
        configuration; queue tuning is runtime-only and resets on restart.
      </p>
      {!owner && (
        <p>Admin observation only. Owner authorization required to change queue tuning.</p>
      )}
      {!pools && <p>Scheduler unavailable or older controller.</p>}
      {pools?.length === 0 && (
        <p>
          No scheduler-enabled pools. Configure scheduling_policies in the infrastructure
          controller.
        </p>
      )}
      {!!pools?.length && (
        <label>
          Scheduling pool
          <select
            aria-label="Scheduling pool"
            value={selected}
            disabled={busy}
            onChange={(e) => review(pools.find((p) => p.pool === e.target.value))}
          >
            <option value="">Select pool</option>
            {pools.map((p) => (
              <option key={p.pool} value={p.pool}>
                {p.pool}
              </option>
            ))}
          </select>
        </label>
      )}
      {pool && (
        <>
          <h3>{pool.pool}</h3>
          <p>
            {pool.queued} queued · {pool.admitted} admitted · {pool.rejected} rejected ·{" "}
            {pool.timed_out} timed out · {pool.cancelled} cancelled
          </p>
          <p>
            Memory gate: {pool.max_memory_ratio ? ratio(pool.max_memory_ratio) : "Off"} · KV gate:{" "}
            {pool.max_kv_ratio ? ratio(pool.max_kv_ratio) : "Off"}
          </p>
          <p>
            Current queue: {pool.tuning.queue_limit} slots · {pool.tuning.wait_ms} ms deadline. Up
            to three interactive requests before one waiting bulk request.
          </p>
          {pool.token_admission ? (
            <p>
              Token-aware context · reference {pool.token_admission.reference_replica} ·{" "}
              {pool.tokenizing ?? 0} tokenizing · {pool.token_admission.timeout_ms} ms timeout.
              {pool.token_admission.render_chat
                ? " Full-chat render admission; tools " +
                  (pool.token_admission.render_chat.allow_tools ? "enabled" : "off") +
                  " · inline PNG/JPEG " +
                  (pool.token_admission.render_chat.allow_inline_images
                    ? "enabled (max 2)"
                    : "off") +
                  ". Renderer failure rejects requests."
                : " Plain text only; unavailable tokenizer rejects requests."}
            </p>
          ) : (
            <p>Context uses the legacy request-byte proxy.</p>
          )}
          <table>
            <thead>
              <tr>
                <th>Replica</th>
                <th>Engine / hardware</th>
                <th>Model</th>
                <th>Max request bytes</th>
                <th>Output / context budget</th>
                <th>Memory / KV</th>
              </tr>
            </thead>
            <tbody>
              {pool.replicas.map((r) => (
                <tr key={r.id}>
                  <th>
                    {r.id} · {r.state}
                  </th>
                  <td>
                    {r.engine} / {r.kind}
                  </td>
                  <td>{r.capability.model}</td>
                  <td>{r.capability.max_request_bytes}</td>
                  <td>
                    {r.capability.max_output_tokens} / {r.capability.context_tokens}
                  </td>
                  <td>
                    {ratio(r.memory_ratio)} / {ratio(r.kv_ratio)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {owner && (
            <>
              <button type="button" disabled={busy} onClick={() => review(pool)}>
                Reload current policy
              </button>
              {draft && (
                <>
                  <fieldset disabled={busy || stale}>
                    <legend>Queue tuning</legend>
                    {fields.map((f) => (
                      <label key={f.key}>
                        {f.label}
                        <input
                          aria-label={f.label}
                          type="number"
                          value={Number.isNaN(draft[f.key]) ? "" : draft[f.key]}
                          min={f.min}
                          max={f.max}
                          onChange={(e) => {
                            setDraft({ ...draft, [f.key]: e.target.valueAsNumber });
                            setAck(false);
                          }}
                        />
                      </label>
                    ))}
                  </fieldset>
                  {stale && <p>Policy changed. Reload before applying.</p>}
                  {(pool.queued > 0 || (pool.tokenizing ?? 0) > 0) && (
                    <p>Wait for the queue and tokenizer to be idle before applying tuning.</p>
                  )}
                  <label>
                    <input
                      type="checkbox"
                      checked={ack && !stale}
                      disabled={busy || stale}
                      onChange={(e) => setAck(e.target.checked)}
                    />{" "}
                    I authorize this runtime queue policy change.
                  </label>
                  <button
                    type="button"
                    disabled={
                      busy ||
                      !valid ||
                      stale ||
                      !ack ||
                      pool.queued !== 0 ||
                      (pool.tokenizing ?? 0) > 0
                    }
                    onClick={() => void apply()}
                  >
                    Apply queue tuning
                  </button>
                </>
              )}
            </>
          )}
          <h3>Recent scheduling decisions</h3>
          {pool.trace.length === 0 && <p>No decisions yet.</p>}
          {pool.trace
            .slice()
            .reverse()
            .map((t, i) => (
              <div key={i}>
                <p>
                  {new Date(t.at).toLocaleTimeString()} · {t.class} · {t.outcome} ·{" "}
                  {t.selected || "No replica"} · {t.wait_ms} ms
                </p>
                <p>
                  {t.model} · {t.request_bytes} bytes · {t.output_tokens} output tokens
                  {t.input_tokens !== undefined &&
                    ` · ${t.input_tokens} measured input tokens · ${t.input_tokens + t.output_tokens} total / ${t.reference_context_limit} reference limit`}
                  {t.count_method === "render" &&
                    `${t.input_tokens === undefined ? "" : " (configured)"} · render admission · ${t.tool_definitions ?? 0} tool definitions · ${t.history_tool_calls ?? 0} history tool calls · ${t.inline_images ?? 0} inline images`}
                  {t.reasons.length > 0 ? " · " + t.reasons.join("; ") : ""}
                </p>
              </div>
            ))}
        </>
      )}
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
    </>
  );
}
