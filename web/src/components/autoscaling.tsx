"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, PanelHeading } from "./ui";
import {
  LifecycleQualificationStatus,
  type LifecycleQualification,
} from "./lifecycle-qualification";

type Plan = {
  min_replicas: number;
  max_replicas: number;
  high_percent: number;
  low_percent: number;
  cooldown_seconds: number;
  window_minutes: number;
};
type Run = {
  id: string;
  state: string;
  message: string;
  qualification?: LifecycleQualification;
  active: number;
  capacity: number;
  in_flight: number;
  waiting: number;
  utilization_percent: number;
  expires_at: string;
  events: { at: string; action: string; replica: string }[];
};
type Pool = { pool: string; replicas: number; active: number; run?: Run };
const endpoint = "/infrastructure/autoscaling";
const defaults: Plan = {
  min_replicas: 1,
  max_replicas: 2,
  high_percent: 80,
  low_percent: 30,
  cooldown_seconds: 60,
  window_minutes: 30,
};
const fields: { key: keyof Plan; label: string }[] = [
  { key: "min_replicas", label: "Minimum active replicas" },
  { key: "max_replicas", label: "Maximum active replicas" },
  { key: "high_percent", label: "Scale-out utilization (%)" },
  { key: "low_percent", label: "Scale-in utilization (%)" },
  { key: "cooldown_seconds", label: "Cooldown (seconds)" },
  { key: "window_minutes", label: "Authorization window (minutes)" },
];

export function AutoscalingPanel({ generation, owner }: { generation: number; owner: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Auto scaling and capacity">
      <PanelHeading
        title="Auto scaling and capacity"
        description="Adjust routing membership of dedicated warm replicas. No engine start, stop, provisioning or routing-limit changes. Original active replicas are never automatically drained."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close autoscaling" : "Open autoscaling"}
        </button>
      </PanelHeading>
      {open && <AutoscalingControls generation={generation} owner={owner} />}
    </section>
  );
}
function AutoscalingControls({ generation, owner }: { generation: number; owner: boolean }) {
  const [pools, setPools] = useState<Pool[] | null>(null);
  const [selected, setSelected] = useState("");
  const [plan, setPlan] = useState<Plan>(defaults);
  const [ack, setAck] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    if (busy) return;
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<{ pools: Pool[] }>(endpoint, { signal: c.signal });
        if (!c.signal.aborted) {
          if (Array.isArray(v?.pools)) setPools(v.pools);
          else {
            setPools(null);
            setAck("");
          }
        }
      } catch {
        if (!c.signal.aborted) {
          setPools(null);
          setAck("");
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 5000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh, busy]);
  const pool = pools?.find((p) => p.pool === selected);
  const run = pool?.run;
  const running = run?.state === "running";
  const confirmation = JSON.stringify([
    generation,
    selected,
    run?.id,
    run?.state,
    pool?.active,
    pool?.replicas,
    plan,
  ]);
  const acknowledged = ack === confirmation;
  const valid =
    !!pool &&
    Object.values(plan).every(Number.isInteger) &&
    plan.min_replicas >= 1 &&
    plan.min_replicas <= pool.active &&
    plan.max_replicas >= pool.active &&
    plan.max_replicas <= Math.min(64, pool.replicas) &&
    plan.high_percent >= 50 &&
    plan.high_percent <= 100 &&
    plan.low_percent >= 0 &&
    plan.low_percent <= plan.high_percent - 20 &&
    plan.cooldown_seconds >= 30 &&
    plan.cooldown_seconds <= 600 &&
    plan.window_minutes >= 5 &&
    plan.window_minutes <= 120;
  async function act(action: "start" | "stop") {
    const allowed = action === "start" ? valid && !running : running;
    if (!owner || !pool || busy || !acknowledged || !allowed) return;
    setBusy(true);
    setAck("");
    setError("");
    try {
      const path = endpoint + "/" + encodeURIComponent(pool.pool) + "/" + action;
      const v = await api<{ pools: Pool[] }>(path, {
        method: "POST",
        body: JSON.stringify(
          action === "start" ? { acknowledge: true, plan } : { acknowledge: true, run_id: run?.id },
        ),
      });
      if (!Array.isArray(v?.pools)) throw new Error("Scaling action result not confirmed.");
      setPools(v.pools);
    } catch (e) {
      setError(String(e));
      setPools(null);
    } finally {
      setAck("");
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }
  return (
    <>
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {!pools && <p className="hint">Scaling controller unavailable or older version.</p>}
        {pools?.length === 0 && <p className="hint">No configured replica pools.</p>}
        {!!pools?.length && (
          <label className="field">
            Scaling pool
            <select
              aria-label="Scaling pool"
              value={selected}
              disabled={busy}
              onChange={(e) => {
                const p = pools.find((item) => item.pool === e.target.value);
                setSelected(e.target.value);
                setPlan({
                  ...defaults,
                  min_replicas: Math.max(1, p?.active ?? 1),
                  max_replicas: Math.min(p?.replicas ?? 2, (p?.active ?? 1) + 1),
                });
                setAck("");
              }}
            >
              <option value="">Select pool</option>
              {pools.map((p) => (
                <option key={p.pool} value={p.pool}>
                  {p.pool} · {p.active}/{p.replicas} active
                </option>
              ))}
            </select>
          </label>
        )}
        {run && (
          <>
            <h3>Scaling window: {run.state}</h3>
            <p>{run.message}</p>
            {run.qualification && <LifecycleQualificationStatus value={run.qualification} />}
            <p>
              {run.active} active · {run.capacity} slots · {run.in_flight} in-flight
            </p>
            <p>
              {run.waiting} waiting · {run.utilization_percent.toFixed(1)}% load
            </p>
            <p className="hint">Expires: {new Date(run.expires_at).toLocaleString()}</p>
            {run.events.length > 0 && (
              <ul>
                {run.events.map((event, index) => (
                  <li key={index}>
                    {new Date(event.at).toLocaleTimeString()} · {event.action} {event.replica}
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
        {pool && !owner && (
          <p className="hint">Admin observation only; Owner authorization required.</p>
        )}
        {pool && owner && (
          <>
            {!running && (
              <div className="form-pair">
                {fields.map((f) => (
                  <label className="field" key={f.key}>
                    {f.label}
                    <input
                      type="number"
                      value={Number.isNaN(plan[f.key]) ? "" : plan[f.key]}
                      disabled={busy}
                      onChange={(e) => {
                        setPlan((p) => ({ ...p, [f.key]: e.target.valueAsNumber }));
                        setAck("");
                      }}
                    />
                  </label>
                ))}
              </div>
            )}
            <label>
              <input
                type="checkbox"
                checked={acknowledged}
                disabled={busy}
                onChange={(e) => setAck(e.target.checked ? confirmation : "")}
              />{" "}
              I authorize {running ? "stopping automation" : "bounded automatic routing changes"}.
            </label>
            <div className="actions">
              <button
                type="button"
                className={running ? "danger" : "primary"}
                disabled={!acknowledged || busy || (!running && !valid)}
                onClick={() => void act(running ? "stop" : "start")}
              >
                {running ? "Stop autoscaling" : "Enable autoscaling"}
              </button>
            </div>
          </>
        )}
      </div>
    </>
  );
}
