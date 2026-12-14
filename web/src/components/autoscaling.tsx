"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";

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
  const [pools, setPools] = useState<Pool[] | null>(null);
  const [selected, setSelected] = useState("");
  const [plan, setPlan] = useState<Plan>(defaults);
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<{ pools: Pool[] }>(endpoint, { signal: c.signal });
        if (!c.signal.aborted) setPools(Array.isArray(v?.pools) ? v.pools : null);
      } catch {
        if (!c.signal.aborted) setPools(null);
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 5000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);
  const pool = pools?.find((p) => p.pool === selected);
  const run = pool?.run;
  const running = run?.state === "running";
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
    if (!owner || !pool || busy || !ack || (action === "start" ? !valid || running : !running))
      return;
    setBusy(true);
    setError("");
    try {
      const path = endpoint + "/" + encodeURIComponent(pool.pool) + "/" + action;
      const v = await api<{ pools: Pool[] }>(path, {
        method: "POST",
        body: JSON.stringify(
          action === "start" ? { acknowledge: true, plan } : { acknowledge: true, run_id: run?.id },
        ),
      });
      setPools(v.pools);
    } catch (e) {
      setError(String(e));
    } finally {
      setAck(false);
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }
  return (
    <section className="panel" aria-label="Auto scaling and capacity">
      <h2>Auto scaling and capacity</h2>
      <p>
        Adjust routing membership of already running, dedicated single-model replicas. No engine
        start, stop, provisioning or routing-limit changes. The original active replicas are never
        automatically drained.
      </p>
      {!pools && <p>Scaling controller unavailable or older version.</p>}
      {pools?.length === 0 && <p>No configured replica pools.</p>}
      {!!pools?.length && (
        <label className="field">
          Scaling pool
          <select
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
              setAck(false);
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
          <p>
            {run.active} active · {run.capacity} effective slots · {run.in_flight} in-flight ·{" "}
            {run.waiting} waiting · {run.utilization_percent.toFixed(1)}% load
          </p>
          <p>Expires: {new Date(run.expires_at).toLocaleString()}</p>
          <ul>
            {run.events.map((event, index) => (
              <li key={index}>
                {new Date(event.at).toLocaleTimeString()} · {event.action} {event.replica}
              </li>
            ))}
          </ul>
        </>
      )}
      {pool && !owner && <p>Admin observation only; Owner authorization required.</p>}
      {pool && owner && (
        <>
          {!running &&
            fields.map((f) => (
              <label className="field" key={f.key}>
                {f.label}
                <input
                  type="number"
                  value={plan[f.key]}
                  disabled={busy}
                  onChange={(e) => {
                    setPlan((p) => ({ ...p, [f.key]: Number(e.target.value) }));
                    setAck(false);
                  }}
                />
              </label>
            ))}
          <label>
            <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} />
            I authorize {running ? "stopping automation" : "bounded automatic routing changes"}.
          </label>
          <button
            type="button"
            disabled={!ack || busy || (!running && !valid)}
            onClick={() => void act(running ? "stop" : "start")}
          >
            {running ? "Stop autoscaling" : "Enable autoscaling"}
          </button>
        </>
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
    </section>
  );
}
