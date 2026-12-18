"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { Empty, ErrorNote, PanelHeading, StatusPill, sentence } from "./ui";

type Forecast = {
  state: "insufficient" | "steady" | "rising" | "falling";
  samples: number;
  slope_percent_per_minute: number;
  current_percent: number;
  projected_percent: number;
  horizon_minutes: number;
};
type Pool = {
  pool: string;
  active: number;
  standby_ready: number;
  strict_qualification: boolean;
  forecast: Forecast;
  standby: { replica: string; node: string; ready: boolean; reason?: string }[];
};

const endpoint = "/infrastructure/warm-standby";
// Only a rising load deserves attention; too little data is neither good nor bad.
const forecastTone: Record<Forecast["state"], string> = {
  insufficient: "incomplete",
  steady: "online",
  falling: "online",
  rising: "degraded",
};

function forecastSummary(f: Forecast) {
  if (f.state === "insufficient") return `Not enough recent load samples yet (${f.samples})`;
  return `${f.current_percent.toFixed(0)}% now, ${f.projected_percent.toFixed(0)}% expected in ${f.horizon_minutes} min (${f.slope_percent_per_minute >= 0 ? "+" : ""}${f.slope_percent_per_minute.toFixed(1)} points/min)`;
}

// Read-only: it never resumes, drains or probes a replica.
export function WarmStandbyPanel() {
  const [pools, setPools] = useState<Pool[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<{ pools: Pool[] }>(endpoint, { signal: c.signal });
        if (c.signal.aborted) return;
        if (Array.isArray(v?.pools)) {
          setPools(v.pools);
          setError("");
        } else {
          setPools(null);
          setError("Warm standby inventory is unavailable.");
        }
      } catch {
        if (!c.signal.aborted) {
          setPools(null);
          setError("Warm standby inventory is unavailable.");
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 10000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, []);
  return (
    <section className="panel" aria-label="Warm standby inventory">
      <PanelHeading
        title="Warm standby"
        description="Which standby replicas could take traffic now, and where each pool's load is heading."
        details="Which drained replicas could take traffic now, and where each pool's load is heading. Read-only: nothing is resumed, drained or probed from here."
      />
      <ErrorNote error={error} />
      {pools && pools.length === 0 && <Empty title="No pools to report" />}
      {pools?.map((pool) => (
        <div className="settings-body fill" key={pool.pool}>
          <div className="stack">
            <h3>{pool.pool}</h3>
            <p>
              {pool.active} active · {pool.standby_ready} standby ready
              {pool.strict_qualification
                ? " · standby still needs compatibility qualification before routing"
                : ""}
            </p>
            <p>
              <StatusPill
                state={forecastTone[pool.forecast.state]}
                label={sentence(pool.forecast.state)}
              />{" "}
              {forecastSummary(pool.forecast)}
            </p>
          </div>
          {pool.standby.length === 0 ? (
            <p className="hint">No drained replicas in this pool.</p>
          ) : (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>Standby replica</th>
                    <th>Node</th>
                    <th>Status</th>
                  </tr>
                </thead>
                <tbody>
                  {pool.standby.map((s) => (
                    <tr key={s.replica}>
                      <td className="mono">{s.replica}</td>
                      <td>{s.node}</td>
                      <td>
                        <StatusPill
                          state={s.ready ? "online" : "offline"}
                          label={s.ready ? "Ready" : sentence(s.reason ?? "not ready")}
                        />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      ))}
    </section>
  );
}
