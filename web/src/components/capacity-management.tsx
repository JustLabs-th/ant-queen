"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, PanelHeading, StatusPill } from "./ui";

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
type Profile = { id: string; label: string; plan: Plan };
type Measurement = {
  profile: string;
  run_id: string;
  replica: string;
  node: string;
  engine: string;
  pool: string;
  model: string;
  finished_at: string;
  highest_passing: number;
  suggested_concurrency: number;
  samples: number;
  p50_first_output_ms: number;
  p95_first_output_ms: number;
  p95_latency_ms: number;
  output_tokens_per_second: number;
  prompt_tokens_min: number;
  prompt_tokens_max: number;
  output_tokens_min: number;
  output_tokens_max: number;
  scheduler_envelope: string;
  scheduler_class?: string;
};
type Comparison = {
  profile: string;
  pool: string;
  model: string;
  concurrency: number;
  replica_a: string;
  replica_b: string;
  run_a: string;
  run_b: string;
  output_tps_a: number;
  output_tps_b: number;
  p95_first_output_a: number;
  p95_first_output_b: number;
};
type View = {
  enabled: boolean;
  running: boolean;
  cooldown_seconds: number;
  targets: Target[];
  runs: Run[];
  recommendations: Recommendation[];
  profiles?: Profile[];
  performance?: Measurement[];
  comparisons?: Comparison[];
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
  const [profileFilter, setProfileFilter] = useState("");
  const profiles = view?.profiles ?? [];
  const selectedProfile =
    profiles.find(
      (p) =>
        p.plan.prompt_bytes === plan.prompt_bytes &&
        p.plan.output_tokens === plan.output_tokens &&
        p.plan.first_output_target_ms === plan.first_output_target_ms &&
        p.plan.latency_target_ms === plan.latency_target_ms,
    )?.id ?? "";
  const measurements = (view?.performance ?? []).filter(
    (m) => !profileFilter || m.profile === profileFilter,
  );
  const comparisons = (view?.comparisons ?? []).filter(
    (m) => !profileFilter || m.profile === profileFilter,
  );
  const profileLabel = (id: string) => profiles.find((p) => p.id === id)?.label ?? id;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [confirming, setConfirming] = useState<{ requests: number } | null>(null);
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
  function requestStart() {
    if (!canStart) return;
    let requests = plan.max_concurrency * 2;
    for (let n = 1; n < plan.max_concurrency; n *= 2) requests += 2 * n;
    setConfirming({ requests });
  }
  async function start() {
    if (!canStart || !target) return;
    setConfirming(null);
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const result = await api<{ accepted: boolean }>(
        endpoint + "/" + encodeURIComponent(target.replica),
        {
          method: "POST",
          body: JSON.stringify(plan),
        },
      );
      if (result?.accepted !== true) throw new Error("Benchmark was not acknowledged.");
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
      <PanelHeading
        title="Capacity tests"
        description="Short synthetic tests that estimate how much load a replica can take."
        details="Measure bounded concurrent synthetic workloads on an opted-in idle replica. Results are advisory, not automatic routing changes. First streamed output is a TTFT proxy; prompt token counts come from engine usage."
      />
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {!view && (
          <p className="hint">Capacity benchmark controller unavailable or older version.</p>
        )}
        {view && !view.enabled && (
          <p className="hint">Capacity benchmarks are disabled. Operator opt-in is required.</p>
        )}
        {view?.enabled && (
          <>
            {view.running ? (
              <p role="status" className="notice">
                Benchmark running (shared with quick benchmark).
              </p>
            ) : view.cooldown_seconds > 0 ? (
              <p className="hint">Cooldown: {view.cooldown_seconds}s</p>
            ) : null}
            {view.targets.length === 0 && <p className="hint">No opted-in replica targets.</p>}
            {owner && view.targets.length > 0 && (
              <form
                className="stack"
                onSubmit={(e) => {
                  e.preventDefault();
                  requestStart();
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
                    <p className="hint">
                      {target.ready
                        ? "Ready for benchmark"
                        : `Unavailable: ${target.reason ?? "not ready"}`}{" "}
                      · Available slots: {target.available_slots} · Operator limits:{" "}
                      {target.max_concurrency} concurrent, {number(target.max_prompt_bytes)} bytes,{" "}
                      {target.max_output_tokens} output tokens
                    </p>
                    {profiles.length > 0 && (
                      <label className="field">
                        Workload profile
                        <select
                          aria-label="Workload profile"
                          value={selectedProfile}
                          disabled={busy}
                          onChange={(e) => {
                            const profile = profiles.find((p) => p.id === e.target.value);
                            if (profile)
                              setPlan((p) => ({
                                ...profile.plan,
                                max_concurrency: p.max_concurrency,
                              }));
                            else
                              setPlan((p) => ({
                                ...p,
                                prompt_bytes: Math.min(512, target.max_prompt_bytes),
                              }));
                          }}
                        >
                          <option value="">Custom workload</option>
                          {profiles.map((p) => (
                            <option key={p.id} value={p.id}>
                              {p.label} · {number(p.plan.prompt_bytes)} bytes /{" "}
                              {p.plan.output_tokens} output
                            </option>
                          ))}
                        </select>
                      </label>
                    )}
                    <div className="form-pair">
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
                    </div>
                    <div className="actions">
                      <button type="submit" className="primary" disabled={!canStart}>
                        Start capacity benchmark
                      </button>
                    </div>
                    {!valid && (
                      <p className="hint">
                        Choose values within the operator limits and 1 MiB per wave; total latency
                        must be at least the first output target.
                      </p>
                    )}
                  </>
                )}
              </form>
            )}
            {notice && (
              <p role="status" className="notice">
                {notice}
              </p>
            )}
          </>
        )}
      </div>
      {view?.enabled && (
        <>
          {profiles.length > 0 && (
            <section aria-label="Performance optimization">
              <div className="settings-body fill">
                <h3>Workload performance &amp; optimization</h3>
                <p className="hint">
                  Latest fresh passing evidence per replica and exact profile. Small-sample
                  nearest-rank percentiles measure first streamed output, not true token timing.
                  Suggestions use measured headroom only; no policy changes are applied.
                </p>
                <label className="field">
                  Compare workload profile
                  <select
                    aria-label="Compare workload profile"
                    value={profileFilter}
                    onChange={(e) => setProfileFilter(e.target.value)}
                  >
                    <option value="">All profiles</option>
                    {profiles.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.label}
                      </option>
                    ))}
                  </select>
                </label>
                {measurements.length === 0 && (
                  <p className="hint">No current passing profile measurements.</p>
                )}
              </div>
              {measurements.length > 0 && (
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Profile / target</th>
                        <th>Measured headroom</th>
                        <th>First output p50 / p95 (ms)</th>
                        <th>Total p95 (ms)</th>
                        <th>Output tok/s</th>
                        <th>Observed tokens</th>
                        <th>Scheduler envelope</th>
                      </tr>
                    </thead>
                    <tbody>
                      {measurements.map((m) => (
                        <tr key={m.run_id}>
                          <td>
                            {profileLabel(m.profile)} · {m.replica} · {m.engine} / {m.model}
                            <small>
                              {m.node} · {m.samples} samples ·{" "}
                              {new Date(m.finished_at).toLocaleString()}
                            </small>
                          </td>
                          <td>
                            {m.suggested_concurrency} / {m.highest_passing} passing
                          </td>
                          <td>
                            {number(m.p50_first_output_ms)} / {number(m.p95_first_output_ms)}
                          </td>
                          <td>{number(m.p95_latency_ms)}</td>
                          <td>{number(m.output_tokens_per_second)}</td>
                          <td>
                            Input {number(m.prompt_tokens_min)}–{number(m.prompt_tokens_max)};
                            output {number(m.output_tokens_min)}–{number(m.output_tokens_max)}
                          </td>
                          <td>
                            {m.scheduler_envelope === "fits_declared_envelope"
                              ? `Fits declared envelope · ${m.scheduler_class}`
                              : m.scheduler_envelope === "outside_envelope"
                                ? "Outside declared envelope"
                                : "Scheduling not configured"}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              <div className="settings-body fill">
                <h4>Comparable replicas</h4>
                <p className="hint">
                  Same model, pool, exact profile, distinct nodes and a shared passing concurrency,
                  with reported input and output token ranges within 5%. No hardware or
                  model-quality ranking is inferred.
                </p>
                {comparisons.length === 0 && <p className="hint">No comparable replica pairs.</p>}
              </div>
              {comparisons.length > 0 && (
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Profile / pool / model</th>
                        <th>Concurrency</th>
                        <th>Replica A · output tok/s · first output p95 ms</th>
                        <th>Replica B · output tok/s · first output p95 ms</th>
                      </tr>
                    </thead>
                    <tbody>
                      {comparisons.map((c) => (
                        <tr key={c.run_a + ":" + c.run_b}>
                          <td>
                            {profileLabel(c.profile)} · {c.pool} / {c.model}
                          </td>
                          <td>{c.concurrency}</td>
                          <td>
                            {c.replica_a} · {number(c.output_tps_a)} ·{" "}
                            {number(c.p95_first_output_a)}
                          </td>
                          <td>
                            {c.replica_b} · {number(c.output_tps_b)} ·{" "}
                            {number(c.p95_first_output_b)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          )}
          <div className="settings-body fill">
            <h3>Advisory capacity recommendations</h3>
            <p className="hint">
              Latest passing measurements only. Suggested capacity leaves one tested step of
              headroom when available. Weight is relative to the slowest comparable replica; unknown
              means workloads cannot be compared. No configuration is changed.
            </p>
            {view.recommendations.length === 0 && (
              <p className="hint">No current recommendations.</p>
            )}
          </div>
          {view.recommendations.length > 0 && (
            <div className="table-scroll">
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
            </div>
          )}
          <div className="settings-body fill">
            <h3>Recent capacity runs</h3>
            {view.runs.length === 0 && <p className="hint">No capacity runs yet.</p>}
          </div>
          {view.runs.map((r) => (
            <details key={r.id} open={r.id === view.runs[0]?.id ? true : undefined}>
              <summary>
                {r.replica} · {r.state} · {new Date(r.started_at).toLocaleString()}
              </summary>
              <div className="settings-body fill">
                <p className="hint">
                  {r.model} · {number(r.plan.prompt_bytes)} prompt bytes · {r.plan.output_tokens}{" "}
                  output token limit · SLO {r.plan.first_output_target_ms}/
                  {r.plan.latency_target_ms} ms. {r.stop_reason}
                </p>
              </div>
              <div className="table-scroll">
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
                        <td>
                          <StatusPill
                            state={s.passed ? "online" : "offline"}
                            label={s.passed ? "Passed" : (s.reason ?? "Incomplete")}
                          />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </details>
          ))}
        </>
      )}
      {confirming && target && (
        <ConfirmDialog
          title={`Start capacity benchmark on ${target.replica}?`}
          confirmLabel="Start benchmark"
          busy={busy}
          onCancel={() => setConfirming(null)}
          onConfirm={() => void start()}
        >
          <p>
            Run up to {confirming.requests} synthetic generation requests against {target.replica},
            reserving {plan.max_concurrency} slots? Use an idle test window; routing recommendations
            will not be applied automatically.
          </p>
        </ConfirmDialog>
      )}
    </section>
  );
}
