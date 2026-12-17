"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, PanelHeading } from "./ui";
import {
  LifecycleQualificationStatus,
  type LifecycleQualification,
} from "./lifecycle-qualification";

type Plan = {
  min_samples: number;
  min_stage_seconds: number;
  max_error_percent: number;
  max_latency_ratio: number;
  window_minutes: number;
};
type Cohort = {
  admitted: number;
  success: number;
  errors: number;
  caller_cancelled: number;
  mean_header_ms?: number;
  error_percent?: number;
  outcomes_per_second?: number;
};
type Stage = {
  percent: number;
  started_at: string;
  elapsed_seconds: number;
  baseline: Cohort;
  canary: Cohort;
};
type Run = {
  id: string;
  model: string;
  state: string;
  message: string;
  qualification?: LifecycleQualification;
  plan: Plan;
  expires_at: string;
  stage_index: number;
  stage: Stage;
  history: Stage[];
  can_advance: boolean;
  can_promote: boolean;
  gate_reason?: string;
};
type Target = {
  id: string;
  node: string;
  pool: string;
  engine: string;
  model: string;
  replica_state: string;
  in_flight: number;
  can_start: boolean;
  reason?: string;
  run?: Run;
};
type View = { schema_version: number; targets: Target[] };
type Action = "start" | "advance" | "promote" | "rollback";
const endpoint = "/infrastructure/rollouts";
const initialPlan: Plan = {
  min_samples: 5,
  min_stage_seconds: 30,
  max_error_percent: 5,
  max_latency_ratio: 1.5,
  window_minutes: 30,
};
const fields: { key: keyof Plan; label: string; min: number; max: number; step: number }[] = [
  {
    key: "min_samples",
    label: "Minimum successful samples per cohort",
    min: 3,
    max: 1000,
    step: 1,
  },
  { key: "min_stage_seconds", label: "Minimum seconds per stage", min: 10, max: 600, step: 1 },
  { key: "max_error_percent", label: "Maximum HTTP header error %", min: 0, max: 25, step: 0.1 },
  {
    key: "max_latency_ratio",
    label: "Maximum canary/baseline header latency ratio",
    min: 1,
    max: 5,
    step: 0.1,
  },
  { key: "window_minutes", label: "Rollout expiry (minutes)", min: 5, max: 120, step: 1 },
];
const metric = (v?: number) => (v === undefined ? "—" : v.toFixed(2));

export function RolloutPanel({ owner, generation }: { owner: boolean; generation: number }) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Model canary rollout">
      <PanelHeading
        title="Model canary rollout"
        description="Test a verified, drained replica at 5%, 10%, 25% and 50% of matching requests. Preserve the baseline; promote to normal routing or safely drain the candidate. Strict qualification pools check the drained replica before starting 5% traffic."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close canary rollout" : "Open canary rollout"}
        </button>
      </PanelHeading>
      {open && <Rollout key={generation} owner={owner} />}
    </section>
  );
}

function Rollout({ owner }: { owner: boolean }) {
  const [view, setView] = useState<View | null>(null);
  const [selected, setSelected] = useState("");
  const [plan, setPlan] = useState<Plan>(initialPlan);
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [pollError, setPollError] = useState("");
  const [notice, setNotice] = useState("");
  const [reload, setReload] = useState(0);
  useEffect(() => {
    if (busy) return;
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const result = await api<View>(endpoint, { signal: c.signal });
        if (c.signal.aborted) return;
        if (result.schema_version !== 1 || !Array.isArray(result.targets))
          throw new Error("Unsupported rollout inventory.");
        setView(result);
        setPollError("");
      } catch (e) {
        if (!c.signal.aborted) {
          setView(null);
          setPollError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(refresh, 3000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [busy, reload]);
  const target = view?.targets.find((t) => t.id === selected);
  const run = target?.run;
  const running = run?.state === "running";
  useEffect(() => {
    setAck(false);
  }, [selected, run?.id, run?.state, run?.stage_index, plan]);
  const valid =
    fields.every(
      ({ key, min, max, step }) =>
        Number.isFinite(plan[key]) &&
        plan[key] >= min &&
        plan[key] <= max &&
        (step !== 1 || Number.isInteger(plan[key])),
    ) && plan.window_minutes * 60 >= plan.min_stage_seconds * 4;
  async function execute(action: Action) {
    if (!owner || !target || !ack || busy) return;
    if (
      action === "start"
        ? !target.can_start || !valid
        : !running ||
          !run ||
          (action === "advance" && !run.can_advance) ||
          (action === "promote" && !run.can_promote)
    )
      return;
    setBusy(true);
    setAck(false);
    setError("");
    setNotice("");
    try {
      const result = await api<Target>(
        endpoint + "/" + encodeURIComponent(target.id) + "/" + action,
        {
          method: "POST",
          body: JSON.stringify({
            acknowledge: true,
            ...(action === "start" ? { plan } : { run_id: run?.id }),
          }),
        },
      );
      if (result.id !== target.id || !result.run) throw new Error("Rollout result not confirmed.");
      setView((v) =>
        v ? { ...v, targets: v.targets.map((t) => (t.id === target.id ? result : t)) } : null,
      );
      setNotice(result.run.message);
    } catch (e) {
      setError(String(e) + " — refresh current controller state before another action.");
      setView(null);
    } finally {
      setBusy(false);
      setReload((v) => v + 1);
    }
  }
  return (
    <>
      <ErrorNote error={pollError} />
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {!owner && (
          <p className="hint">Admin observation only. An Owner must authorize rollout actions.</p>
        )}
        <p className="hint">
          First verify the dedicated replica in the activation wizard, without enabling normal
          routing. Requires an active matching baseline on another node. Measurements are HTTP
          response-header outcomes, not complete inference, TTFT or tokens/sec.
        </p>
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        <div className="actions">
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setAck(false);
              setReload((v) => v + 1);
            }}
          >
            Refresh rollout status
          </button>
        </div>
        {view && view.targets.length === 0 && (
          <p className="hint">No registered dedicated profiles.</p>
        )}
        {view && view.targets.length > 0 && (
          <label className="field">
            Canary profile
            <select
              aria-label="Canary profile"
              value={selected}
              disabled={busy}
              onChange={(e) => {
                setSelected(e.target.value);
                setNotice("");
                setError("");
                setAck(false);
              }}
            >
              <option value="">Select a verified profile</option>
              {view.targets.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.id} · {t.node} · {t.engine}
                </option>
              ))}
            </select>
          </label>
        )}
      </div>
      {target && (
        <section aria-label="Canary review">
          <div className="settings-body fill">
            <h3>
              {target.id} · {target.pool}
            </h3>
            <p>
              Model: {target.model || "Not configured"} · Replica: {target.replica_state} ·
              In-flight: {target.in_flight}
            </p>
            {!running && target.reason && <p className="hint">{target.reason}</p>}
            {owner && !running && (
              <fieldset className="stack" disabled={busy || !target.can_start}>
                <legend>Rollout thresholds</legend>
                <div className="form-pair">
                  {fields.map(({ key, label, min, max, step }) => (
                    <label className="field" key={key}>
                      {label}
                      <input
                        aria-label={label}
                        type="number"
                        min={min}
                        max={max}
                        step={step}
                        value={Number.isNaN(plan[key]) ? "" : plan[key]}
                        onChange={(e) => setPlan((p) => ({ ...p, [key]: e.target.valueAsNumber }))}
                      />
                    </label>
                  ))}
                </div>
                {!valid && (
                  <p className="hint">
                    Use the allowed ranges and allow a full observation window for all four stages.
                  </p>
                )}
              </fieldset>
            )}
            {run && (
              <>
                <h3>
                  {run.state} ·{" "}
                  {run.stage.percent === 0
                    ? "Pre-traffic qualification"
                    : `Stage ${run.stage_index + 1}/4 · ${run.stage.percent}% cap`}
                </h3>
                <p>{run.message}</p>
                {run.qualification && <LifecycleQualificationStatus value={run.qualification} />}
                <p className="hint">
                  Expires: {new Date(run.expires_at).toLocaleString()} · Observation:{" "}
                  {Math.floor(run.stage.elapsed_seconds)} seconds
                </p>
                <p className="hint">
                  Minimum {run.plan.min_samples} successful samples/cohort,{" "}
                  {run.plan.min_stage_seconds}s/stage; maximum {run.plan.max_error_percent}% errors
                  and {run.plan.max_latency_ratio}× mean header latency.
                </p>
                {running && (
                  <p>{run.gate_reason || "Stage passed; Owner may authorize the next action."}</p>
                )}
              </>
            )}
          </div>
          {run && run.stage.percent > 0 && <StageMetrics stage={run.stage} />}
          {run && run.history.length > 0 && (
            <details>
              <summary>Completed stages ({run.history.length})</summary>
              {run.history.map((stage) => (
                <StageMetrics key={stage.percent} stage={stage} />
              ))}
            </details>
          )}
          {owner && (
            <div className="settings-body fill">
              <label>
                <input
                  type="checkbox"
                  checked={ack}
                  disabled={busy}
                  onChange={(e) => setAck(e.target.checked)}
                />{" "}
                I acknowledge this rollout action and the impact on live routing.
              </label>
              <div className="actions">
                {!running && (
                  <button
                    type="button"
                    className="primary"
                    disabled={!target.can_start || !valid || !ack || busy}
                    onClick={() => void execute("start")}
                  >
                    Start 5% canary
                  </button>
                )}
                {running && (
                  <>
                    <button
                      type="button"
                      disabled={!run?.can_advance || !ack || busy}
                      onClick={() => void execute("advance")}
                    >
                      Advance traffic stage
                    </button>
                    <button
                      type="button"
                      className="primary"
                      disabled={!run?.can_promote || !ack || busy}
                      onClick={() => void execute("promote")}
                    >
                      Promote to normal routing
                    </button>
                    <button
                      type="button"
                      className="danger"
                      disabled={!ack || busy}
                      onClick={() => void execute("rollback")}
                    >
                      Rollback canary (drain)
                    </button>
                  </>
                )}
              </div>
            </div>
          )}
        </section>
      )}
    </>
  );
}
function StageMetrics({ stage }: { stage: Stage }) {
  const total = stage.canary.admitted + stage.baseline.admitted;
  return (
    <section aria-label={stage.percent + "% stage metrics"}>
      <div className="settings-body fill">
        <p>
          Actual canary admissions:{" "}
          {total ? ((stage.canary.admitted / total) * 100).toFixed(1) : "0.0"}% / {stage.percent}%
          cap
        </p>
      </div>
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>Cohort</th>
              <th>Admitted</th>
              <th>Success</th>
              <th>Errors</th>
              <th>Caller cancelled</th>
              <th>Error %</th>
              <th>Mean header ms</th>
              <th>Header outcomes/s</th>
            </tr>
          </thead>
          <tbody>
            {(
              [
                ["Baseline", stage.baseline],
                ["Canary", stage.canary],
              ] as const
            ).map(([label, c]) => (
              <tr key={label}>
                <td>
                  <strong>{label}</strong>
                </td>
                <td>{c.admitted}</td>
                <td>{c.success}</td>
                <td>{c.errors}</td>
                <td>{c.caller_cancelled}</td>
                <td>{metric(c.error_percent)}</td>
                <td>{metric(c.mean_header_ms)}</td>
                <td>{metric(c.outcomes_per_second)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}
