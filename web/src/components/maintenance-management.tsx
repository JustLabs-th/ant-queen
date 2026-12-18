"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, PanelHeading, StatusPill } from "./ui";

type Plan = {
  replicas: string[];
  window_minutes: number;
  drain_timeout_seconds: number;
  ready_timeout_seconds: number;
};
type Candidate = {
  replica: string;
  node: string;
  pool: string;
  engine: string;
  eligible: boolean;
  reason?: string;
  model_count: number;
};
type Step = {
  replica: string;
  state: string;
  message?: string;
  model_count: number;
  started_at?: string;
  finished_at?: string;
};
type Run = {
  id: string;
  plan: Plan;
  state: string;
  created_at: string;
  expires_at: string;
  finished_at?: string;
  current: number;
  steps: Step[];
  cancel_requested: boolean;
  message?: string;
};
type View = {
  enabled: boolean;
  locked: boolean;
  min_ready_replicas: number;
  candidates: Candidate[];
  runs: Run[];
};
const endpoint = "/infrastructure/maintenance";
const terminal = (s: string) => ["completed", "failed", "cancelled", "expired"].includes(s);
const integer = (n: number, lo: number, hi: number) => Number.isInteger(n) && n >= lo && n <= hi;
const label = (s: string) => s.replace(/_/g, " ");
const defaults: Plan = {
  replicas: [],
  window_minutes: 30,
  drain_timeout_seconds: 120,
  ready_timeout_seconds: 180,
};

export function MaintenancePanel({ generation, owner }: { generation: number; owner: boolean }) {
  const [view, setView] = useState<View | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [plan, setPlan] = useState<Plan>(defaults);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [confirmation, setConfirmation] = useState<{
    title: string;
    label: string;
    cancelLabel?: string;
    description: string;
    run: () => void;
  } | null>(null);

  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<View>(endpoint, { signal: c.signal });
        if (!c.signal.aborted)
          setView(
            v &&
              typeof v.enabled === "boolean" &&
              Array.isArray(v.candidates) &&
              Array.isArray(v.runs)
              ? v
              : null,
          );
      } catch {
        if (!c.signal.aborted) setView(null);
      } finally {
        if (!c.signal.aborted) setLoaded(true);
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 2000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);
  const active = view?.runs.find((r) => !terminal(r.state));
  const step = active?.steps[active.current];
  const valid =
    plan.replicas.length > 0 &&
    plan.replicas.length <= 16 &&
    plan.replicas.every((id) => view?.candidates.some((c) => c.replica === id && c.eligible)) &&
    integer(plan.window_minutes, 5, 120) &&
    integer(plan.drain_timeout_seconds, 15, 900) &&
    integer(plan.ready_timeout_seconds, 30, 900);
  async function perform(path: string, noticeText: string, body?: Plan) {
    if (!owner || busy || !view?.enabled) return;
    setBusy(true);
    setNotice("");
    setError("");
    try {
      await api(path, { method: "POST", ...(body ? { body: JSON.stringify(body) } : {}) });
      setNotice(noticeText);
      // Avoid enabling a second action from the old snapshot.
      setView(null);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }
  function choose(id: string) {
    setPlan((p) => ({
      ...p,
      replicas: p.replicas.includes(id) ? p.replicas.filter((v) => v !== id) : [...p.replicas, id],
    }));
  }
  function move(index: number, delta: number) {
    setPlan((p) => {
      const next = [...p.replicas],
        to = index + delta;
      if (to < 0 || to >= next.length) return p;
      [next[index], next[to]] = [next[to], next[index]];
      return { ...p, replicas: next };
    });
  }
  function submit() {
    if (!valid || active || busy) return;
    void perform(
      endpoint,
      "Maintenance window created. Confirm each drain and restart separately.",
      plan,
    );
  }
  function stepAction(action: "drain" | "restart") {
    if (
      !active ||
      !step ||
      busy ||
      (action === "drain" ? active.state !== "awaiting_step" : active.state !== "awaiting_restart")
    )
      return;
    const replica = step.replica;
    const path =
      endpoint +
      "/" +
      encodeURIComponent(active.id) +
      "/steps/" +
      encodeURIComponent(replica) +
      "/" +
      action;
    setConfirmation(
      action === "drain"
        ? {
            title: "Drain " + replica + "?",
            label: "Drain replica",
            description: "Existing requests may finish; no restart is sent yet.",
            run: () => void perform(path, "Drain started. Wait for fresh engine idle."),
          }
        : {
            title: "Restart " + replica + "?",
            label: "Restart replica",
            description:
              "Run its operator-configured stop and start scripts, verify exact model readiness twice, and resume only if safe.",
            run: () =>
              void perform(path, "Restart accepted. Verify readiness before automatic resume."),
          },
    );
  }
  function cancel() {
    if (!active || busy || active.cancel_requested) return;
    setConfirmation({
      title: "Cancel this maintenance window?",
      label: "Cancel maintenance",
      cancelLabel: "Keep window",
      description:
        "Drained replicas stay drained. An already committed lifecycle is allowed to finish without automatic resume.",
      run: () =>
        void perform(
          endpoint + "/" + encodeURIComponent(active.id) + "/cancel",
          "Cancellation accepted. Inspect the final replica state.",
        ),
    });
  }

  return (
    <section className="panel" aria-label="Maintenance and recovery">
      <PanelHeading
        title="Rolling restart"
        description="Restart replicas one at a time. Each drain and restart needs an owner's confirmation."
        details="Supervised rolling restart, one replica at a time. Each drain and restart requires Owner confirmation; no scheduled or automatic remediation."
      />
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        {!view ? (
          <p className="hint">
            {loaded
              ? "Maintenance snapshot unavailable or controller version does not support it."
              : "Loading maintenance…"}
          </p>
        ) : !view.enabled ? (
          <p className="hint">
            Disabled. Enable rolling maintenance in cluster management configuration.
          </p>
        ) : (
          <>
            <p className="hint">
              Safety minimum: {view.min_ready_replicas} eligible matching replica(s) on other nodes.
              Checks repeat at each step and just before stop; this is not an availability
              guarantee.
            </p>
            {view.locked && (
              <p role="status" className="notice">
                A maintenance step owns fleet lifecycle controls. Inference on other eligible
                replicas continues; competing lifecycle, benchmark and routing-policy changes are
                blocked.
              </p>
            )}
          </>
        )}
      </div>
      {view?.enabled && (
        <>
          {active ? (
            <section className="settings-body fill" aria-label="Active maintenance window">
              <h3>Active maintenance window</h3>
              <p>
                <strong>{label(active.state)}</strong> · Expires{" "}
                {new Date(active.expires_at).toLocaleString()}
              </p>
              <p>{active.message}</p>
              <ol>
                {active.steps.map((s, i) => (
                  <li key={s.replica}>
                    <strong>{s.replica}</strong> — {label(s.state)}
                    {i === active.current ? " (current)" : ""}
                    {s.message ? " · " + s.message : ""}
                  </li>
                ))}
              </ol>
              <div className="actions">
                {owner && step && active.state === "awaiting_step" && (
                  <button
                    type="button"
                    className="primary"
                    disabled={busy}
                    onClick={() => stepAction("drain")}
                  >
                    Confirm drain {step.replica}
                  </button>
                )}
                {owner && step && active.state === "awaiting_restart" && (
                  <button
                    type="button"
                    className="primary"
                    disabled={busy}
                    onClick={() => stepAction("restart")}
                  >
                    Confirm restart {step.replica}
                  </button>
                )}
                {owner && (
                  <button
                    type="button"
                    className="danger"
                    disabled={busy || active.cancel_requested}
                    onClick={cancel}
                  >
                    Cancel window
                  </button>
                )}
              </div>
              {active.cancel_requested && (
                <p className="hint">
                  Cancellation requested. Waiting for committed lifecycle to finish.
                </p>
              )}
            </section>
          ) : (
            owner && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  submit();
                }}
              >
                <div className="settings-body fill">
                  <h3>Create maintenance window</h3>
                  <p className="hint">
                    Preflight snapshot: choose active replicas with matching capacity, fresh health,
                    known engine request gauges and configured start/stop scripts.
                  </p>
                  {view.candidates.length === 0 && <p className="hint">No registered replicas.</p>}
                </div>
                {view.candidates.length > 0 && (
                  <div className="table-scroll">
                    <table>
                      <thead>
                        <tr>
                          <th>Select</th>
                          <th>Replica</th>
                          <th>Node / pool</th>
                          <th>Engine</th>
                          <th>Preflight</th>
                        </tr>
                      </thead>
                      <tbody>
                        {view.candidates.map((c) => (
                          <tr key={c.replica}>
                            <td>
                              <input
                                type="checkbox"
                                aria-label={"Select " + c.replica}
                                checked={plan.replicas.includes(c.replica)}
                                disabled={
                                  busy ||
                                  (!c.eligible && !plan.replicas.includes(c.replica)) ||
                                  (!plan.replicas.includes(c.replica) && plan.replicas.length >= 16)
                                }
                                onChange={() => choose(c.replica)}
                              />
                            </td>
                            <td>{c.replica}</td>
                            <td>
                              {c.node} / {c.pool}
                            </td>
                            <td>{c.engine}</td>
                            <td>
                              <StatusPill
                                state={c.eligible ? "online" : "offline"}
                                label={c.eligible ? "Eligible" : (c.reason ?? "Unavailable")}
                              />
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
                <div className="settings-body fill">
                  {plan.replicas.length > 0 && (
                    <>
                      <h4>Restart order</h4>
                      <ol className="order-list">
                        {plan.replicas.map((id, i) => (
                          <li key={id}>
                            <span className="order-name">{id}</span>
                            <span className="actions">
                              <button
                                type="button"
                                aria-label={"Move " + id + " up"}
                                disabled={i === 0 || busy}
                                onClick={() => move(i, -1)}
                              >
                                Up
                              </button>
                              <button
                                type="button"
                                aria-label={"Move " + id + " down"}
                                disabled={i === plan.replicas.length - 1 || busy}
                                onClick={() => move(i, 1)}
                              >
                                Down
                              </button>
                              <button type="button" className="quiet" onClick={() => choose(id)}>
                                Remove
                              </button>
                            </span>
                          </li>
                        ))}
                      </ol>
                    </>
                  )}
                  <div className="stack">
                    <div className="form-pair">
                      {(
                        [
                          { key: "window_minutes", name: "Window (minutes)", min: 5, max: 120 },
                          {
                            key: "drain_timeout_seconds",
                            name: "Drain timeout (seconds)",
                            min: 15,
                            max: 900,
                          },
                          {
                            key: "ready_timeout_seconds",
                            name: "Readiness timeout (seconds)",
                            min: 30,
                            max: 900,
                          },
                        ] as const
                      ).map((f) => (
                        <label className="field" key={f.key}>
                          {f.name}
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
                      <button type="submit" className="primary" disabled={!valid || busy}>
                        Create maintenance window
                      </button>
                    </div>
                  </div>
                </div>
              </form>
            )
          )}
          <div className="settings-body fill">
            <h3>Recent maintenance windows</h3>
            {view.runs.filter((r) => terminal(r.state)).length === 0 ? (
              <p className="hint">No finished maintenance windows.</p>
            ) : (
              view.runs
                .filter((r) => terminal(r.state))
                .map((r) => (
                  <details key={r.id}>
                    <summary>
                      {label(r.state)} · {r.plan.replicas.join(", ")} ·{" "}
                      {new Date(r.created_at).toLocaleString()}
                    </summary>
                    <p>{r.message}</p>
                    <ol>
                      {r.steps.map((s) => (
                        <li key={s.replica}>
                          {s.replica} — {label(s.state)}
                          {s.message ? " · " + s.message : ""}
                        </li>
                      ))}
                    </ol>
                    {r.state !== "completed" && (
                      <p className="hint">
                        Recovery: inspect the actual engine and replica state. Use existing
                        lifecycle controls only after drain, idle and fresh discovery. Do not assume
                        a failed script was rolled back.
                      </p>
                    )}
                  </details>
                ))
            )}
            <p className="hint">
              Window history is controller-memory only. Controller restart does not replay
              unfinished commands; replicas start drained.
            </p>
          </div>
        </>
      )}
      {confirmation && (
        <ConfirmDialog
          title={confirmation.title}
          confirmLabel={confirmation.label}
          cancelLabel={confirmation.cancelLabel}
          busy={busy}
          onCancel={() => setConfirmation(null)}
          onConfirm={() => {
            const run = confirmation.run;
            setConfirmation(null);
            run();
          }}
        >
          <p>{confirmation.description}</p>
        </ConfirmDialog>
      )}
    </section>
  );
}
