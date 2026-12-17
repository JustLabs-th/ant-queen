"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, PanelHeading } from "./ui";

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
type Qualification = {
  pool: string;
  model: string;
  reference_replica: string;
  method: "tokenize" | "render";
  source?: "manual" | "automatic" | "rollout" | "scaling";
  state: "running" | "passed" | "failed" | "incomplete" | "stale";
  reason?: string;
  revision: number;
  started_at: string;
  finished_at?: string;
  cases: string[];
  results: {
    replica: string;
    state: string;
    reason?: string;
    checks: {
      case: string;
      state: string;
      input_tokens?: number;
      reference_tokens?: number;
      context_limit?: number;
      reason?: string;
    }[];
  }[];
};
type Pool = {
  pool: string;
  revision: number;
  tuning: Tuning;
  max_memory_ratio: number;
  max_kv_ratio: number;
  queued: number;
  tokenizing?: number;
  qualification_available?: boolean;
  qualification_busy?: boolean;
  qualification_cooldown_seconds?: number;
  qualification?: Qualification;
  qualification_routing?: {
    require_passed: boolean;
    auto_revalidate: boolean;
    replicas: { replica: string; passed: boolean; reason?: string; valid_until?: string }[];
  };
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
      <PanelHeading
        title="Workload scheduling"
        description="Route requests using operator-defined workload envelopes, live engine pressure and bounded priority queues."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close workload scheduling" : "Open workload scheduling"}
        </button>
      </PanelHeading>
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
  const [qualificationApproval, setQualificationApproval] = useState<{
    pool: string;
    revision: number;
  } | null>(null);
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
          setQualificationApproval(null);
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
  const qualificationApproved =
    !!pool &&
    qualificationApproval !== null &&
    qualificationApproval.pool === pool.pool &&
    qualificationApproval.revision === pool.revision;
  const qualificationBlocked =
    !pool ||
    !pool.qualification_available ||
    !!pool.qualification_busy ||
    (pool.qualification_cooldown_seconds ?? 0) > 0 ||
    (pool.tokenizing ?? 0) > 0 ||
    pool.queued > 0;
  function review(p?: Pool) {
    setSelected(p?.pool ?? "");
    setDraft(p?.tuning ?? null);
    setRevision(p?.revision ?? 0);
    setAck(false);
    setQualificationApproval(null);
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
  async function qualify() {
    if (!owner || !pool || !qualificationApproved || qualificationBlocked || busy) return;
    setBusy(true);
    setQualificationApproval(null);
    setError("");
    setNotice("");
    try {
      const result = await api<{ accepted: boolean }>(
        endpoint + "/" + encodeURIComponent(pool.pool) + "/qualification",
        { method: "POST", body: JSON.stringify({ revision: pool.revision, acknowledge: true }) },
      );
      if (result?.accepted !== true) throw new Error("Qualification was not acknowledged.");
      setNotice("Qualification started. Results refresh automatically.");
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
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        <p className="hint">
          Scheduling requires an explicit output budget. Context is measured in token-aware pools;
          other pools use request bytes as a proxy. Capability and pressure limits are operator
          configuration; queue tuning is runtime-only and resets on restart.
        </p>
        {!owner && (
          <p className="hint">
            Admin observation only. Owner authorization required to change queue tuning or start
            qualification.
          </p>
        )}
        {!pools && <p className="hint">Scheduler unavailable or older controller.</p>}
        {pools?.length === 0 && (
          <p className="hint">
            No scheduler-enabled pools. Configure scheduling_policies in the infrastructure
            controller.
          </p>
        )}
        {!!pools?.length && (
          <label className="field">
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
            {pool.qualification_available && (
              <section className="stack" aria-label="Engine compatibility">
                <h3>Engine compatibility</h3>
                <p className="hint">
                  Compare fixed synthetic prompts against the reference. Evidence expires after 15
                  minutes.{" "}
                  {pool.qualification_routing?.require_passed
                    ? "Routing requires current qualification."
                    : "Results are advisory; routing is not changed."}
                </p>
                {pool.qualification_routing && (
                  <>
                    <p className="hint">
                      Automatic revalidation:{" "}
                      {pool.qualification_routing.auto_revalidate ? "on (idle pools only)" : "off"}
                    </p>
                    <ul aria-label="Qualification gate evidence">
                      {pool.qualification_routing.replicas.map((entry) => (
                        <li key={entry.replica}>
                          {entry.replica}: {entry.passed ? "qualified" : "not qualified"}
                          {entry.reason ? " · " + entry.reason : ""}
                          {entry.valid_until
                            ? " · valid until " + new Date(entry.valid_until).toLocaleString()
                            : ""}
                        </li>
                      ))}
                    </ul>
                  </>
                )}
                {pool.qualification ? (
                  <>
                    <p>
                      Qualification: {pool.qualification.state} · {pool.qualification.method} ·
                      reference {pool.qualification.reference_replica}
                      {pool.qualification.source ? " · " + pool.qualification.source : ""}
                      {pool.qualification.reason ? " · " + pool.qualification.reason : ""}
                    </p>
                    <p>
                      {new Date(pool.qualification.started_at).toLocaleString()} ·{" "}
                      {pool.qualification.results.filter((r) => r.state === "passed").length} /{" "}
                      {pool.qualification.results.length} replicas passed
                    </p>
                    {pool.qualification.results.map((r) => (
                      <details key={r.replica}>
                        <summary>
                          {r.replica} · {r.state}
                          {r.reason ? " · " + r.reason : ""}
                        </summary>
                        {r.checks.length > 0 && (
                          <div className="table-scroll">
                            <table>
                              <thead>
                                <tr>
                                  <th>Fixture</th>
                                  <th>Result</th>
                                  <th>Input / reference tokens</th>
                                  <th>Context limit</th>
                                </tr>
                              </thead>
                              <tbody>
                                {r.checks.map((check) => (
                                  <tr key={check.case}>
                                    <th>{check.case}</th>
                                    <td>
                                      {check.state}
                                      {check.reason ? " · " + check.reason : ""}
                                    </td>
                                    <td>
                                      {check.input_tokens ?? "—"} / {check.reference_tokens ?? "—"}
                                    </td>
                                    <td>
                                      {check.context_limit ?? "—"} (
                                      {pool.qualification?.method === "render"
                                        ? "configured"
                                        : "reported"}
                                      )
                                    </td>
                                  </tr>
                                ))}
                              </tbody>
                            </table>
                          </div>
                        )}
                      </details>
                    ))}
                  </>
                ) : (
                  <p className="hint">No qualification run yet.</p>
                )}
                {pool.qualification_busy && (
                  <p className="notice">A fleet qualification is running.</p>
                )}
                {(pool.qualification_cooldown_seconds ?? 0) > 0 && (
                  <p className="hint">Cooldown: {pool.qualification_cooldown_seconds} s</p>
                )}
                {owner && (
                  <>
                    <label>
                      <input
                        type="checkbox"
                        checked={qualificationApproved}
                        disabled={busy || qualificationBlocked}
                        onChange={(e) =>
                          setQualificationApproval(
                            e.target.checked ? { pool: pool.pool, revision: pool.revision } : null,
                          )
                        }
                      />
                      I approve synthetic probes on idle replicas (requests arriving during a probe
                      may receive 429).
                    </label>
                    <div className="actions">
                      <button
                        type="button"
                        className="primary"
                        disabled={busy || qualificationBlocked || !qualificationApproved}
                        onClick={() => void qualify()}
                      >
                        Run compatibility check
                      </button>
                    </div>
                  </>
                )}
              </section>
            )}
          </>
        )}
      </div>
      {pool && (
        <>
          <div className="table-scroll">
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
          </div>
          <div className="settings-body fill">
            {owner && (
              <>
                <div className="actions">
                  <button type="button" disabled={busy} onClick={() => review(pool)}>
                    Reload current policy
                  </button>
                </div>
                {draft && (
                  <>
                    <fieldset className="stack" disabled={busy || stale}>
                      <legend>Queue tuning</legend>
                      <div className="form-pair">
                        {fields.map((f) => (
                          <label className="field" key={f.key}>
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
                      </div>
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
                    <div className="actions">
                      <button
                        type="button"
                        className="primary"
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
                    </div>
                  </>
                )}
              </>
            )}
            <h3>Recent scheduling decisions</h3>
            {pool.trace.length === 0 && <p className="hint">No decisions yet.</p>}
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
          </div>
        </>
      )}
    </>
  );
}
