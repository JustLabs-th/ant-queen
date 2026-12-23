"use client";

import { useEffect, useState, type ReactNode } from "react";
import { api } from "@/lib/api";
import { useUrlState } from "@/lib/url-state";
import { PoolPublish } from "./pool-publish";
import { StartReview, StopReview, type ReviewedReplica } from "./service-review";
import { ErrorNote, PanelHeading, StatusPill } from "./ui";

type Run = {
  id: string;
  model: string;
  state: string;
  message: string;
  started_at: string;
  started_by_wizard: boolean;
  verified_at?: string;
  smoke_passed: boolean;
  smoke_latency_ms?: number;
};
type Target = {
  id: string;
  node: string;
  pool: string;
  engine: string;
  model: string;
  replica_state: string;
  ready: boolean;
  observed_at: string;
  exact_model_observed: boolean;
  idle_observed: boolean;
  in_flight: number;
  last_in_pool?: boolean;
  can_start: boolean;
  can_prepare: boolean;
  can_verify: boolean;
  can_activate: boolean;
  can_rollback: boolean;
  can_cancel: boolean;
  reason?: string;
  run?: Run;
};
type View = { schema_version: number; targets: Target[] };
type Action = "start" | "prepare" | "verify" | "activate" | "rollback" | "cancel";
const endpoint = "/infrastructure/activation";

export function ActivationWizardPanel({
  owner,
  generation,
  onCatalogChange,
}: {
  owner: boolean;
  generation: number;
  onCatalogChange: () => void;
}) {
  return (
    <section className="panel" aria-label="Model activation wizard">
      <PanelHeading
        title="Activate a replica"
        description="Bring a prepared replica into service after Queen has checked that it answers."
        details="Start or verify an operator-managed, drained replica; enable routing only after exact model discovery and an isolated synthetic inference pass."
      />
      <ActivationWizard key={generation} owner={owner} onCatalogChange={onCatalogChange} />
    </section>
  );
}

function ActivationWizard({
  owner,
  onCatalogChange,
}: {
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [view, setView] = useState<View | null>(null);
  // In the address, so that a machine can link to its profile and Back returns to it.
  const [params, setParams] = useUrlState();
  const selected = params.profile ?? "";
  const [replicas, setReplicas] = useState<ReviewedReplica[]>([]);
  const [ack, setAck] = useState(false);
  const [downtimeAccepted, setDowntimeAccepted] = useState(false);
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
          throw new Error("Activation inventory unavailable or unsupported.");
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

  useEffect(() => {
    if (!selected) return;
    const c = new AbortController();
    api<ReviewedReplica[]>("/infrastructure/replicas", { signal: c.signal })
      .then((next) => {
        if (!c.signal.aborted) setReplicas(Array.isArray(next) ? next : []);
      })
      // The review is extra detail; the controller checks the profile again whatever it shows.
      .catch(() => {
        if (!c.signal.aborted) setReplicas([]);
      });
    return () => c.abort();
  }, [selected, reload]);

  const target = view?.targets.find((t) => t.id === selected);
  const replica = replicas.find((r) => r.id === selected);
  const run = target?.run;
  // Drains the only replica that can serve this model, so it needs a yes of its own.
  const rollbackMeansDowntime = run?.state === "activated" && !!target?.last_in_pool;
  // Acknowledge each new action/session revision, not a stale state from a
  // prior poll or a different replica.
  useEffect(() => {
    setAck(false);
    setDowntimeAccepted(false);
  }, [selected, run?.id, run?.state, run?.verified_at, target?.can_activate]);
  async function execute(action: Action) {
    if (!owner || !target || busy || !ack) return;
    const isNew = action === "start" || action === "prepare";
    if (!isNew && !run) return;
    const enabled = {
      start: target.can_start,
      prepare: target.can_prepare,
      verify: target.can_verify,
      activate: target.can_activate,
      rollback: target.can_rollback,
      cancel: target.can_cancel,
    }[action];
    if (!enabled) return;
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
            ...(!isNew && run ? { run_id: run.id } : {}),
            ...(action === "rollback" && rollbackMeansDowntime ? { accept_downtime: true } : {}),
          }),
        },
      );
      if (result.id !== target.id || !result.run)
        throw new Error("Activation result not confirmed.");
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
  const actions: { action: Action; label: string; enabled: boolean }[] = target
    ? [
        { action: "start", label: "Start model (keep drained)", enabled: target.can_start },
        { action: "prepare", label: "Use existing drained engine", enabled: target.can_prepare },
        { action: "verify", label: "Verify health and run smoke test", enabled: target.can_verify },
        { action: "activate", label: "Enable verified routing", enabled: target.can_activate },
        {
          action: "rollback",
          label:
            run?.state === "activated"
              ? "Rollback routing (drain)"
              : "Rollback safely (stop wizard-started engine)",
          enabled: target.can_rollback && (!rollbackMeansDowntime || downtimeAccepted),
        },
        { action: "cancel", label: "Cancel wizard (keep drained)", enabled: target.can_cancel },
      ]
    : [];
  const sessionState = run?.state.replaceAll("_", " ") || "Not started";
  const sessionTone = !run
    ? "pending"
    : ["verified", "activated"].includes(run.state)
      ? "online"
      : run.state.includes("failed")
        ? "offline"
        : "degraded";
  const rows: [string, ReactNode][] = target
    ? [
        ["Engine / operator model", `${target.engine} / ${target.model || "Not configured"}`],
        ["Replica lifecycle", `${target.replica_state} · ${target.in_flight} in flight`],
        ["Current health", target.ready ? "Ready" : "Not ready or stale"],
        [
          "Exact single-model discovery",
          target.exact_model_observed ? "Observed" : "Not confirmed",
        ],
        ["Engine idle", target.idle_observed ? "Observed idle" : "Busy or unknown"],
        ["Activation session", <StatusPill key="s" state={sessionTone} label={sessionState} />],
        [
          "Smoke test",
          (run?.smoke_passed ? "Passed" : "Not passed") +
            (run?.smoke_latency_ms != null ? " · " + run.smoke_latency_ms.toFixed(0) + " ms" : ""),
        ],
      ]
    : [];
  return (
    <>
      <ErrorNote error={pollError} />
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {!owner && (
          <p className="hint">
            Admin observation only. An Owner must authorize every activation action.
          </p>
        )}
        <p className="hint">
          Requires an existing dedicated profile with analytics benchmark enabled, an exact operator
          benchmark model, a single advertised model and fresh engine idle gauges. The smoke test
          uses a fixed prompt, at most 16 generated tokens, and one isolated admission. No customer
          prompt is used.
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
            Refresh activation status
          </button>
        </div>
        {view && view.targets.length === 0 && (
          <p className="hint">
            No registered deployment profiles. Use the Model deployment wizard to register a drained
            profile first.
          </p>
        )}
        {view && view.targets.length > 0 && (
          <label className="field">
            Activation profile
            <select
              aria-label="Activation profile"
              value={selected}
              disabled={busy}
              onChange={(e) => {
                setParams({ profile: e.target.value });
                setAck(false);
                setNotice("");
                setError("");
              }}
            >
              <option value="">Select a registered profile</option>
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
        <section aria-label="Activation review">
          <div className="settings-body fill">
            <h3>
              {target.id} · {target.pool}
            </h3>
          </div>
          <div className="table-scroll">
            <table aria-label="Activation status">
              <tbody>
                {rows.map(([label, value]) => (
                  <tr key={label}>
                    <td>{label}</td>
                    <td>{typeof value === "string" ? <strong>{value}</strong> : value}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="settings-body fill">
            {run && <p>{run.message}</p>}
            {target.reason && <p className="hint">{target.reason}</p>}
            {run?.verified_at && (
              <p className="hint">
                Verified at {new Date(run.verified_at).toLocaleTimeString()}. Verification expires
                after 60 seconds; current health, exact model, idle, and routing limits are checked
                again before activation.
              </p>
            )}
            <p className="hint">
              Start executes only the operator-owned script. Failed verification keeps the replica
              drained. Before routing, rollback requests the existing idle-guarded stop only for
              engines started by this wizard. After routing, rollback drains admissions and lets
              in-flight traffic finish; it never stops the process automatically.
            </p>
            {target.can_start && replica && <StartReview replica={replica} replicas={replicas} />}
            {run?.state === "activated" && replica && (
              <StopReview replica={replica} replicas={replicas} />
            )}
            {owner && target.can_rollback && rollbackMeansDowntime && (
              <label>
                <input
                  type="checkbox"
                  checked={downtimeAccepted}
                  disabled={busy}
                  onChange={(e) => setDowntimeAccepted(e.target.checked)}
                />{" "}
                No other replica in {target.pool} can serve this model. Requests for it will fail
                after a rollback until one is ready.
              </label>
            )}
            {owner && actions.some((a) => a.enabled) && (
              <label>
                <input
                  type="checkbox"
                  checked={ack}
                  disabled={busy}
                  onChange={(e) => setAck(e.target.checked)}
                />{" "}
                I reviewed the current profile and intend to perform the selected action.
              </label>
            )}
            {owner && (
              <div className="actions">
                {actions.map((a) => (
                  <button
                    key={a.action}
                    type="button"
                    className={
                      a.action === "activate"
                        ? "primary"
                        : a.action === "rollback"
                          ? "danger"
                          : undefined
                    }
                    disabled={busy || !ack || !a.enabled}
                    onClick={() => void execute(a.action)}
                  >
                    {a.label}
                  </button>
                ))}
              </div>
            )}
          </div>
          {target.replica_state === "active" && (
            <PoolPublish
              pool={target.pool}
              model={target.model}
              owner={owner}
              onCatalogChange={onCatalogChange}
            />
          )}
        </section>
      )}
    </>
  );
}
