"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";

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
}: {
  owner: boolean;
  generation: number;
}) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Model activation wizard">
      <div className="side-head">
        <h2>Model activation wizard</h2>
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close activation wizard" : "Open activation wizard"}
        </button>
      </div>
      <p>
        Start or verify an operator-managed, drained replica; enable routing only after exact model
        discovery and an isolated synthetic inference pass.
      </p>
      {open && <ActivationWizard key={generation} owner={owner} />}
    </section>
  );
}

function ActivationWizard({ owner }: { owner: boolean }) {
  const [view, setView] = useState<View | null>(null);
  const [selected, setSelected] = useState("");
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

  const target = view?.targets.find((t) => t.id === selected);
  const run = target?.run;
  // Acknowledge each new action/session revision, not a stale state from a
  // prior poll or a different replica.
  useEffect(() => {
    setAck(false);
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
          body: JSON.stringify({ acknowledge: true, ...(!isNew && run ? { run_id: run.id } : {}) }),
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
          enabled: target.can_rollback,
        },
        { action: "cancel", label: "Cancel wizard (keep drained)", enabled: target.can_cancel },
      ]
    : [];
  return (
    <>
      {!owner && <p>Admin observation only. An Owner must authorize every activation action.</p>}
      <p>
        Requires an existing dedicated profile with analytics benchmark enabled, an exact operator
        benchmark model, a single advertised model and fresh engine idle gauges. The smoke test uses
        a fixed prompt, at most 16 generated tokens, and one isolated admission. No customer prompt
        is used.
      </p>
      {pollError && (
        <p role="alert" className="error">
          {pollError}
        </p>
      )}
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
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
      {view && view.targets.length === 0 && (
        <p>
          No registered deployment profiles. Use the Model deployment wizard to register a drained
          profile first.
        </p>
      )}
      {view && view.targets.length > 0 && (
        <label>
          Activation profile
          <select
            aria-label="Activation profile"
            value={selected}
            disabled={busy}
            onChange={(e) => {
              setSelected(e.target.value);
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
      {target && (
        <section aria-label="Activation review">
          <h3>
            {target.id} · {target.pool}
          </h3>
          <dl>
            <dt>Engine / operator model</dt>
            <dd>
              {target.engine} / {target.model || "Not configured"}
            </dd>
            <dt>Replica lifecycle</dt>
            <dd>
              {target.replica_state} · {target.in_flight} in flight
            </dd>
            <dt>Current health</dt>
            <dd>{target.ready ? "Ready" : "Not ready or stale"}</dd>
            <dt>Exact single-model discovery</dt>
            <dd>{target.exact_model_observed ? "Observed" : "Not confirmed"}</dd>
            <dt>Engine idle</dt>
            <dd>{target.idle_observed ? "Observed idle" : "Busy or unknown"}</dd>
            <dt>Activation session</dt>
            <dd>{run?.state.replaceAll("_", " ") || "Not started"}</dd>
            <dt>Smoke test</dt>
            <dd>
              {run?.smoke_passed ? "Passed" : "Not passed"}
              {run?.smoke_latency_ms != null ? " · " + run.smoke_latency_ms.toFixed(0) + " ms" : ""}
            </dd>
          </dl>
          {run && <p>{run.message}</p>}
          {target.reason && <p>{target.reason}</p>}
          {run?.verified_at && (
            <p>
              Verified at {new Date(run.verified_at).toLocaleTimeString()}. Verification expires
              after 60 seconds; current health, exact model, idle, and routing limits are checked
              again before activation.
            </p>
          )}
          <p>
            Start executes only the operator-owned script. Failed verification keeps the replica
            drained. Before routing, rollback requests the existing idle-guarded stop only for
            engines started by this wizard. After routing, rollback drains admissions and lets
            in-flight traffic finish; it never stops the process automatically.
          </p>
          {owner && actions.some((a) => a.enabled) && (
            <label>
              <input
                type="checkbox"
                checked={ack}
                disabled={busy}
                onChange={(e) => setAck(e.target.checked)}
              />
              I reviewed the current profile and intend to perform the selected action.
            </label>
          )}
          {owner && (
            <div className="actions">
              {actions.map((a) => (
                <button
                  key={a.action}
                  type="button"
                  className={a.action === "activate" ? "primary" : undefined}
                  disabled={busy || !ack || !a.enabled}
                  onClick={() => void execute(a.action)}
                >
                  {a.label}
                </button>
              ))}
            </div>
          )}
        </section>
      )}
    </>
  );
}
