"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, PanelHeading, StatusPill, sentence } from "./ui";

type Latest = {
  status: string;
  at: string;
  temperature_c: number | null;
  memory_pressure_ratio?: number | null;
  memory_pressure_kind?: string;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  in_flight: number | null;
};
type Incident = {
  incident_id: string;
  series: { kind: string; id: string };
  severity: "critical" | "warning";
  rule: string;
  message: string;
  state: "firing" | "resolved";
  observation: "breaching" | "unknown" | "cleared";
  since: string;
  updated: string;
  evaluated_at: string;
  acknowledged_at?: string;
  latest?: Latest;
  threshold?: number;
  unit?: string;
  runbook: string[];
};
type Pool = {
  pool: string;
  in_flight: number;
  admitted: number;
  rejected: number;
  capacity_rejected: number;
  successful_headers: number;
  rate_limited: number;
  client_errors: number;
  server_errors: number;
  other_headers: number;
  transport_errors: number;
  caller_ended: number;
  latency_samples: number;
  p50_header_ms: number | null;
  p95_header_ms: number | null;
};
type View = {
  enabled: boolean;
  observed_at: string;
  last_sample_at?: string;
  sampling_stale: boolean;
  history_storage_error?: string;
  incidents: Incident[];
  pools: Pool[];
  active: number;
  critical: number;
  unacknowledged: number;
  header_window_seconds: number;
  header_sample_limit: number;
};
const endpoint = "/infrastructure/operations";
const fmt = (n: number | null | undefined) =>
  n == null ? "Unknown" : n.toLocaleString(undefined, { maximumFractionDigits: 2 });
const date = (s: string | undefined) => (s ? new Date(s).toLocaleString() : "Not sampled yet");
const ratio = (n: number | null | undefined) => (n == null ? "Unknown" : fmt(n * 100) + "%");
const validView = (v: View) =>
  v && typeof v.enabled === "boolean" && Array.isArray(v.incidents) && Array.isArray(v.pools);

export function OperationsPanel({ generation, owner }: { generation: number; owner: boolean }) {
  const [view, setView] = useState<View | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [status, setStatus] = useState("active");
  const [severity, setSeverity] = useState("all");
  const [query, setQuery] = useState("");
  const [selectedID, setSelectedID] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);

  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const v = await api<View>(endpoint, { signal: c.signal });
        if (!c.signal.aborted) setView(validView(v) ? v : null);
      } catch {
        if (!c.signal.aborted) setView(null);
      } finally {
        if (!c.signal.aborted) setLoaded(true);
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 5000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);
  const filtered =
    view?.incidents.filter(
      (i) =>
        (status === "all" ||
          (status === "active" && i.state === "firing") ||
          (status === "unacknowledged" && i.state === "firing" && !i.acknowledged_at) ||
          (status === "resolved" && i.state === "resolved")) &&
        (severity === "all" || i.severity === severity) &&
        (i.series.id + " " + i.message).toLowerCase().includes(query.trim().toLowerCase()),
    ) ?? [];
  const selected = view?.incidents.find((i) => i.incident_id === selectedID);

  async function acknowledge(i: Incident) {
    if (!owner || busy || !view?.enabled || i.state !== "firing" || i.acknowledged_at) return;
    setBusy(true);
    setNotice("");
    setError("");
    try {
      await api("/infrastructure/incidents/" + encodeURIComponent(i.incident_id) + "/acknowledge", {
        method: "POST",
      });
      setNotice("Incident acknowledged. It remains active until observations clear.");
      // Wait for the controller's authoritative timestamp on the next poll.
      // Remove the stale snapshot to avoid re-acknowledging the old state.
      setView(null);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setRefresh((n) => n + 1);
    }
  }

  return (
    <section className="panel" aria-label="Infrastructure operations">
      <PanelHeading
        title="Operations"
        description="Incidents and routing health."
        details="Incident triage and passive routing telemetry. No automatic restart, drain, or policy change."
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
              ? "Operations snapshot unavailable or controller version does not support it."
              : "Loading operations…"}
          </p>
        ) : !view.enabled ? (
          <p className="hint">
            Operations disabled. Enable controller analytics to use incident management.
          </p>
        ) : (
          <>
            <p>
              <strong>{view.active} active incidents</strong> · {view.critical} critical ·{" "}
              {view.unacknowledged} unacknowledged
            </p>
            <p className="hint">
              Last analytics sample: {date(view.last_sample_at)} · Snapshot:{" "}
              {date(view.observed_at)}
            </p>
            <ErrorNote
              error={
                view.sampling_stale
                  ? "Analytics observations are stale or not yet sampled. An empty incident list does not confirm health."
                  : ""
              }
            />
            <ErrorNote error={view.history_storage_error ?? ""} />
            <h3>Incident center</h3>
            <div className="toolbar">
              <label className="field">
                Incident status
                <select value={status} onChange={(e) => setStatus(e.target.value)}>
                  <option value="active">Active</option>
                  <option value="unacknowledged">Unacknowledged</option>
                  <option value="resolved">Resolved</option>
                  <option value="all">All</option>
                </select>
              </label>
              <label className="field">
                Severity
                <select value={severity} onChange={(e) => setSeverity(e.target.value)}>
                  <option value="all">All severities</option>
                  <option value="critical">Critical</option>
                  <option value="warning">Warning</option>
                </select>
              </label>
              <label className="field">
                Find incident
                <input
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder="Resource or symptom"
                />
              </label>
            </div>
            {filtered.length === 0 && <p className="hint">No matching incidents.</p>}
          </>
        )}
      </div>
      {view?.enabled && (
        <>
          {filtered.length > 0 && (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>Resource</th>
                    <th>Symptom</th>
                    <th>Severity</th>
                    <th>State</th>
                    <th>Since</th>
                    <th>
                      <span className="visually-hidden">Details</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((i) => (
                    <tr key={i.incident_id}>
                      <td>
                        {i.series.kind}: {i.series.id}
                      </td>
                      <td>{i.message}</td>
                      <td>
                        <StatusPill
                          state={i.severity === "critical" ? "offline" : "degraded"}
                          label={sentence(i.severity)}
                        />
                      </td>
                      <td>
                        <StatusPill
                          state={
                            i.state === "resolved"
                              ? "online"
                              : i.acknowledged_at
                                ? "degraded"
                                : "offline"
                          }
                          label={
                            i.state === "resolved"
                              ? "Resolved"
                              : i.acknowledged_at
                                ? "Acknowledged (active)"
                                : "Unacknowledged (active)"
                          }
                        />
                        {i.state === "firing" && i.observation === "unknown" && (
                          <small>Observation unknown</small>
                        )}
                      </td>
                      <td>{date(i.since)}</td>
                      <td>
                        <div className="actions end">
                          <button
                            type="button"
                            onClick={() => setSelectedID(i.incident_id)}
                            aria-label={"Inspect " + i.series.id + ": " + i.message}
                          >
                            Inspect
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {selected && (
            <section className="settings-body fill" aria-label="Incident details">
              <h3>
                {selected.series.id}: {selected.message}
              </h3>
              <p>
                {selected.severity} · {selected.state === "firing" ? "Active" : "Resolved"} ·
                Observation: {selected.observation}
                {" · "}Last evaluated: {date(selected.evaluated_at)}
              </p>
              <p>
                Acknowledged:{" "}
                {selected.acknowledged_at ? date(selected.acknowledged_at) : "Not acknowledged"}
              </p>
              {selected.threshold != null && (
                <p>
                  Operator threshold:{" "}
                  {selected.unit === "ratio"
                    ? ratio(selected.threshold)
                    : fmt(selected.threshold) + " " + (selected.unit ?? "")}
                </p>
              )}
              {selected.latest && selected.observation !== "unknown" && (
                <p className="hint">
                  Last sample: {date(selected.latest.at)} · {selected.latest.status}
                  {" · "}GPU temp: {fmt(selected.latest.temperature_c)} °C
                  {" · "}Memory pressure: {ratio(selected.latest.memory_pressure_ratio)}{" "}
                  {selected.latest.memory_pressure_kind ?? ""}
                  {" · "}KV: {ratio(selected.latest.kv_cache_ratio)}
                  {" · "}Waiting: {fmt(selected.latest.waiting_requests)}
                  {" · "}Queen in-flight: {fmt(selected.latest.in_flight)}
                </p>
              )}
              <h4>Suggested checks (runbook)</h4>
              <ol>
                {selected.runbook.map((step) => (
                  <li key={step}>{step}</li>
                ))}
              </ol>
              <div className="actions">
                {owner && selected.state === "firing" && !selected.acknowledged_at && (
                  <button
                    type="button"
                    className="primary"
                    disabled={busy}
                    onClick={() => void acknowledge(selected)}
                  >
                    Acknowledge incident
                  </button>
                )}
                <button type="button" onClick={() => setSelectedID("")}>
                  Close details
                </button>
              </div>
            </section>
          )}
          <div className="settings-body fill">
            <h3>Inference pool outcomes</h3>
            <p className="hint">
              Counters since controller start. HTTP 2xx counts headers, not completed generation
              streams. Header latency uses at most {view.header_sample_limit} successful samples in
              the last {view.header_window_seconds / 60} minutes; p95 requires at least 20 samples.
              Synthetic benchmarks do not contribute.
            </p>
            {view.pools.length === 0 && <p className="hint">No configured inference pools.</p>}
          </div>
          {view.pools.length > 0 && (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>Pool</th>
                    <th>In-flight</th>
                    <th>Admitted</th>
                    <th>Rejected (pool cap)</th>
                    <th>2xx headers</th>
                    <th>429</th>
                    <th>Other 4xx</th>
                    <th>5xx</th>
                    <th>Other headers</th>
                    <th>Transport errors</th>
                    <th>Caller ended</th>
                    <th>Latency samples</th>
                    <th>p50 headers (ms)</th>
                    <th>p95 headers (ms)</th>
                  </tr>
                </thead>
                <tbody>
                  {view.pools.map((p) => (
                    <tr key={p.pool}>
                      <th scope="row">{p.pool}</th>
                      <td>{fmt(p.in_flight)}</td>
                      <td>{fmt(p.admitted)}</td>
                      <td>
                        {fmt(p.rejected)} ({fmt(p.capacity_rejected)})
                      </td>
                      <td>{fmt(p.successful_headers)}</td>
                      <td>{fmt(p.rate_limited)}</td>
                      <td>{fmt(p.client_errors)}</td>
                      <td>{fmt(p.server_errors)}</td>
                      <td>{fmt(p.other_headers)}</td>
                      <td>{fmt(p.transport_errors)}</td>
                      <td>{fmt(p.caller_ended)}</td>
                      <td>{fmt(p.latency_samples)}</td>
                      <td>{fmt(p.p50_header_ms)}</td>
                      <td>{fmt(p.p95_header_ms)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </section>
  );
}
