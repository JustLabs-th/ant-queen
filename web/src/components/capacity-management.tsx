"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";

type Plan = {
  max_concurrency: number;
  prompt_bytes: number;
  output_tokens: number;
  first_output_target_ms: number;
  latency_target_ms: number;
};
type Target = {
  replica: string;
  node: string;
  pool: string;
  engine: string;
  model: string;
  max_concurrency: number;
  max_prompt_bytes: number;
  max_output_tokens: number;
  available_slots: number;
  ready: boolean;
  reason?: string;
};
type Stage = {
  concurrency: number;
  waves: number;
  succeeded: number;
  samples: unknown[];
  prompt_tokens_min: number | null;
  prompt_tokens_max: number | null;
  worst_first_output_ms: number | null;
  worst_latency_ms: number | null;
  aggregate_tokens_per_second: number | null;
  passed: boolean;
  reason?: string;
};
type Run = {
  id: string;
  replica: string;
  model: string;
  state: string;
  plan: Plan;
  started_at: string;
  finished_at?: string;
  stages: Stage[];
  stop_reason?: string;
};
type Recommendation = {
  run_id: string;
  replica: string;
  pool: string;
  model: string;
  highest_passing: number;
  suggested_max_in_flight: number;
  measured_tokens_per_second: number;
  suggested_weight: number | null;
  comparable_replicas: number;
};
type View = {
  enabled: boolean;
  running: boolean;
  cooldown_seconds: number;
  targets: Target[];
  runs: Run[];
  recommendations: Recommendation[];
};
const endpoint = "/infrastructure/capacity-benchmarks";
const number = (n: number | null | undefined) =>
  n == null ? "Unknown" : n.toLocaleString(undefined, { maximumFractionDigits: 2 });
const defaults = (t?: Target): Plan => ({
  max_concurrency: 1,
  prompt_bytes: Math.min(1024, t?.max_prompt_bytes ?? 1024),
  output_tokens: Math.min(64, t?.max_output_tokens ?? 64),
  first_output_target_ms: 5000,
  latency_target_ms: 30000,
});
const integer = (n: number, lo: number, hi: number) => Number.isInteger(n) && n >= lo && n <= hi;
export function CapacityManagementPanel({
  generation,
  owner,
}: {
  generation: number;
  owner: boolean;
}) {
  const [view, setView] = useState<View | null>(null);
  const [targetID, setTargetID] = useState("");
  const [plan, setPlan] = useState<Plan>(defaults());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<View>(endpoint, { signal: c.signal });
        if (!c.signal.aborted)
          setView(
            v &&
              Array.isArray(v.targets) &&
              Array.isArray(v.runs) &&
              Array.isArray(v.recommendations)
              ? v
              : null,
          );
      } catch {
        if (!c.signal.aborted) setView(null);
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 3000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);
  const target = view?.targets.find((t) => t.replica === targetID);
  const valid =
    !!target &&
    integer(plan.max_concurrency, 1, Math.min(8, target.max_concurrency, target.available_slots)) &&
    integer(plan.prompt_bytes, 256, Math.min(262144, target.max_prompt_bytes)) &&
    integer(plan.output_tokens, 16, Math.min(512, target.max_output_tokens)) &&
    plan.max_concurrency * plan.prompt_bytes <= 1048576 &&
    integer(plan.first_output_target_ms, 100, 60000) &&
    integer(plan.latency_target_ms, plan.first_output_target_ms, 60000);
  const canStart =
    owner &&
    view?.enabled &&
    !view.running &&
    view.cooldown_seconds === 0 &&
    target?.ready &&
    valid &&
    !busy;
  async function start() {
    if (!canStart || !target) return;
    let requests = plan.max_concurrency * 2;
    for (let n = 1; n < plan.max_concurrency; n *= 2) requests += 2 * n;
    if (
      !window.confirm(
        `Run up to ${requests} synthetic generation requests against ${target.replica}, reserving ${plan.max_concurrency} slots? Use an idle test window; routing recommendations will not be applied automatically.`,
      )
    )
      return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await api(endpoint + "/" + encodeURIComponent(target.replica), {
        method: "POST",
        body: JSON.stringify(plan),
      });
      setNotice("Capacity benchmark accepted. Monitor results below.");
      setView((v) => (v ? { ...v, running: true } : v));
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }
  const fields: { key: keyof Plan; label: string; min: number; max: number }[] = [
    {
      key: "max_concurrency",
      label: "Maximum concurrency",
      min: 1,
      max: Math.min(8, target?.available_slots ?? 8),
    },
    {
      key: "prompt_bytes",
      label: "Synthetic prompt bytes",
      min: 256,
      max: target?.max_prompt_bytes ?? 262144,
    },
    {
      key: "output_tokens",
      label: "Output token limit",
      min: 16,
      max: target?.max_output_tokens ?? 512,
    },
    { key: "first_output_target_ms", label: "First output target (ms)", min: 100, max: 60000 },
    { key: "latency_target_ms", label: "Total latency target (ms)", min: 100, max: 60000 },
  ];
  return (
    <section className="panel" aria-label="Capacity benchmark">
      <h2>Capacity benchmark</h2>
      <p>
        Measure bounded concurrent synthetic workloads on an opted-in idle replica. Results are
        advisory, not automatic routing changes. First streamed output is a TTFT proxy; prompt token
        counts come from engine usage.
      </p>
      {!view && <p>Capacity benchmark controller unavailable or older version.</p>}
      {view && !view.enabled && (
        <p>Capacity benchmarks are disabled. Operator opt-in is required.</p>
      )}
      {view?.enabled && (
        <>
          {view.running ? (
            <p role="status">Benchmark running (shared with quick benchmark).</p>
          ) : view.cooldown_seconds > 0 ? (
            <p>Cooldown: {view.cooldown_seconds}s</p>
          ) : null}
          {view.targets.length === 0 && <p>No opted-in replica targets.</p>}
          {owner && view.targets.length > 0 && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void start();
              }}
            >
              <label className="field">
                Benchmark replica
                <select
                  value={targetID}
                  disabled={busy}
                  onChange={(e) => {
                    setTargetID(e.target.value);
                    setPlan(defaults(view.targets.find((t) => t.replica === e.target.value)));
                  }}
                >
                  <option value="">Select an idle replica</option>
                  {view.targets.map((t) => (
                    <option key={t.replica} value={t.replica}>
                      {t.replica} · {t.engine} · {t.model}
                    </option>
                  ))}
                </select>
              </label>
              {target && (
                <>
                  <p>
                    {target.ready
                      ? "Ready for benchmark"
                      : `Unavailable: ${target.reason ?? "not ready"}`}{" "}
                    · Available slots: {target.available_slots} · Operator limits:{" "}
                    {target.max_concurrency} concurrent, {number(target.max_prompt_bytes)} bytes,{" "}
                    {target.max_output_tokens} output tokens
                  </p>
                  {fields.map((f) => (
                    <label className="field" key={f.key}>
                      {f.label}
                      <input
                        type="number"
                        min={f.min}
                        max={f.max}
                        step={1}
                        required
                        value={Number.isFinite(plan[f.key]) ? plan[f.key] : ""}
                        onChange={(e) =>
                          setPlan((p) => ({
                            ...p,
                            [f.key]: e.target.value === "" ? NaN : Number(e.target.value),
                          }))
                        }
                      />
                    </label>
                  ))}
                  <button type="submit" disabled={!canStart}>
                    Start capacity benchmark
                  </button>
                  {!valid && (
                    <p>
                      Choose values within the operator limits and 1 MiB per wave; total latency
                      must be at least the first output target.
                    </p>
                  )}
                </>
              )}
            </form>
          )}
          {notice && <p role="status">{notice}</p>}
          {error && (
            <p className="error" role="alert">
              {error}
            </p>
          )}
          <h3>Advisory capacity recommendations</h3>
          <p>
            Latest passing measurements only. Suggested capacity leaves one tested step of headroom
            when available. Weight is relative to the slowest comparable replica; unknown means
            workloads cannot be compared. No configuration is changed.
          </p>
          {view.recommendations.length === 0 ? (
            <p>No current recommendations.</p>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>Replica / model</th>
                  <th>Highest passing</th>
                  <th>Suggested max in-flight</th>
                  <th>Measured output tok/s</th>
                  <th>Suggested weight</th>
                </tr>
              </thead>
              <tbody>
                {view.recommendations.map((r) => (
                  <tr key={r.replica}>
                    <td>
                      {r.replica} / {r.model}
                    </td>
                    <td>{r.highest_passing}</td>
                    <td>{r.suggested_max_in_flight}</td>
                    <td>{number(r.measured_tokens_per_second)}</td>
                    <td>{number(r.suggested_weight)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <h3>Recent capacity runs</h3>
          {view.runs.length === 0 && <p>No capacity runs yet.</p>}
          {view.runs.map((r) => (
            <details key={r.id} open={r.id === view.runs[0]?.id ? true : undefined}>
              <summary>
                {r.replica} · {r.state} · {new Date(r.started_at).toLocaleString()}
              </summary>
              <p>
                {r.model} · {number(r.plan.prompt_bytes)} prompt bytes · {r.plan.output_tokens}{" "}
                output token limit · SLO {r.plan.first_output_target_ms}/{r.plan.latency_target_ms}{" "}
                ms. {r.stop_reason}
              </p>
              <table>
                <thead>
                  <tr>
                    <th>Concurrency</th>
                    <th>Successful / sent</th>
                    <th>Prompt tokens (min–max)</th>
                    <th>Worst first output ms</th>
                    <th>Worst latency ms</th>
                    <th>Output tok/s</th>
                    <th>Result</th>
                  </tr>
                </thead>
                <tbody>
                  {r.stages.map((s) => (
                    <tr key={s.concurrency}>
                      <td>{s.concurrency}</td>
                      <td>
                        {s.succeeded}/{s.samples.length}
                      </td>
                      <td>
                        {number(s.prompt_tokens_min)}–{number(s.prompt_tokens_max)}
                      </td>
                      <td>{number(s.worst_first_output_ms)}</td>
                      <td>{number(s.worst_latency_ms)}</td>
                      <td>{number(s.aggregate_tokens_per_second)}</td>
                      <td>{s.passed ? "Passed" : (s.reason ?? "Incomplete")}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </details>
          ))}
        </>
      )}
    </section>
  );
}
