"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import {
  GAP_MS,
  axisMax,
  metricValues,
  summarize,
  type HistoryPoint,
  type Metric,
} from "@/lib/history";
import { Empty, ErrorNote, PanelHeading, StatusPill, number } from "./ui";

type Series = { kind: "node" | "replica"; id: string };
type InfraAlert = {
  series: Series;
  rule: string;
  message: string;
  state: string;
  observation?: "unknown" | "breaching" | "cleared";
  updated: string;
  since: string;
};
type Bench = {
  replica: string;
  engine: string;
  model: string;
  state: string;
  started_at: string;
  error?: string;
  samples: {
    latency_ms: number;
    first_output_ms: number | null;
    output_tokens: number | null;
    tokens_per_second: number | null;
    error?: string;
  }[];
};
type Analytics = {
  enabled: boolean;
  benchmark_enabled: boolean;
  persistent: boolean;
  storage_error?: string;
  series: Series[];
  alerts: InfraAlert[];
  benchmarks: Bench[];
};
const metrics: { key: Metric; label: string; unit: string }[] = [
  { key: "cpu_pct", label: "CPU load", unit: "%" },
  { key: "memory_pct", label: "Memory in use", unit: "%" },
  { key: "gpu_pct", label: "GPU load", unit: "%" },
  { key: "temperature_c", label: "GPU temperature", unit: " °C" },
  { key: "running_requests", label: "Requests running", unit: "" },
  { key: "waiting_requests", label: "Requests waiting", unit: "" },
  { key: "kv_cache_ratio", label: "KV cache in use", unit: "%" },
  { key: "generated_tokens_total", label: "Tokens generated (total)", unit: "" },
  { key: "in_flight", label: "Requests through Queen", unit: "" },
];

/** Only what belongs to one machine, for that machine's own page. */
const forMachine = (data: Analytics, id: string): Analytics => {
  const mine = (s: Series) => s.kind === "node" && s.id === id;
  return {
    ...data,
    series: data.series.filter(mine),
    alerts: data.alerts.filter((a) => mine(a.series)),
    benchmarks: [],
  };
};

/** History, alerts and speed tests for everything, or history and alerts of one `machine`. */
export function AnalyticsPanel({ generation, machine }: { generation: number; machine?: string }) {
  const [data, setData] = useState<Analytics | null>(null);
  const [error, setError] = useState("");
  const [series, setSeries] = useState("");
  const [metric, setMetric] = useState<Metric>("gpu_pct");
  const [history, setHistory] = useState<{ key: string; points: HistoryPoint[] }>();
  const [historyError, setHistoryError] = useState<{ key: string; message: string }>();
  const selected = data?.series.find((s) => `${s.kind}/${s.id}` === series) ?? data?.series[0];
  const key = selected ? `${selected.kind}/${selected.id}` : "";
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const result = await api<Analytics>("/infrastructure/analytics", { signal: c.signal });
        if (!c.signal.aborted) {
          if (
            !Array.isArray(result?.series) ||
            !Array.isArray(result.alerts) ||
            !Array.isArray(result.benchmarks)
          ) {
            throw new Error("Invalid infrastructure analytics response");
          }
          setData(machine ? forMachine(result, machine) : result);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setData(null);
          setError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 5000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, machine]);
  useEffect(() => {
    const c = new AbortController();
    if (!key) return () => c.abort();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const [kind, id] = key.split("/");
        const result = await api<HistoryPoint[]>(
          `/infrastructure/history/${kind}/${encodeURIComponent(id)}`,
          { signal: c.signal },
        );
        if (!c.signal.aborted) {
          if (!Array.isArray(result)) throw new Error("Invalid metrics history response");
          setHistory({ key, points: result });
          setHistoryError(undefined);
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setHistory(undefined);
          setHistoryError({ key, message: String(e) });
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 30000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [key, generation]);
  if (!data?.enabled)
    return (
      <section className="panel" aria-label="Hardware history">
        <PanelHeading title="Hardware history" />
        <ErrorNote error={error} />
        {!error && (
          <div className="settings-body">
            {data ? (
              <Empty title="History is switched off">
                Add an <code>analytics</code> block to the infrastructure controller&apos;s
                configuration and restart it. Queen then records one reading a minute for each
                machine.
              </Empty>
            ) : (
              <p role="status">Loading history…</p>
            )}
          </div>
        )}
      </section>
    );
  const options =
    selected?.kind === "node"
      ? metrics.filter((m) => m.key !== "in_flight")
      : metrics.filter(
          (m) => !["cpu_pct", "memory_pct", "gpu_pct", "temperature_c"].includes(m.key),
        );
  const activeMetric = options.find((m) => m.key === metric) ?? options[0];
  const points = history?.key === key ? history.points : undefined;
  const firing = data.alerts.filter((a) => a.state === "firing");
  return (
    <div className="stack-panels">
      <section className="panel" aria-label="Hardware history">
        <PanelHeading
          title="Hardware history"
          description={
            machine
              ? "One reading a minute for the last 24 hours."
              : "One reading a minute for the last 24 hours. Pick a machine, then what to look at."
          }
        >
          {data.series.length > 1 && (
            <select aria-label="Machine" value={key} onChange={(e) => setSeries(e.target.value)}>
              {data.series.map((s) => (
                <option key={`${s.kind}/${s.id}`} value={`${s.kind}/${s.id}`}>
                  {s.id} ({s.kind === "node" ? "machine" : "model replica"})
                </option>
              ))}
            </select>
          )}
        </PanelHeading>
        <ErrorNote error={data.storage_error ?? ""} />
        {key ? (
          <>
            <div className="metric-picker tiles" role="group" aria-label="What to chart">
              {options.map((m) => {
                const summary = points ? summarize(metricValues(points, m.key)) : undefined;
                return (
                  <button
                    type="button"
                    className="stat"
                    key={m.key}
                    aria-pressed={m.key === activeMetric.key}
                    onClick={() => setMetric(m.key)}
                  >
                    <span className="stat-label">{m.label}</span>
                    <strong>{summary ? number(summary.latest, m.unit) : "—"}</strong>
                    <small>
                      {summary?.peak != null
                        ? `Highest ${number(summary.peak, m.unit)}`
                        : "No readings yet"}
                    </small>
                  </button>
                );
              })}
            </div>
            <div className="chart-body">
              {historyError?.key === key ? (
                <ErrorNote error={historyError.message} />
              ) : points ? (
                <HistoryChart points={points} metric={activeMetric} />
              ) : (
                <p role="status">Loading readings…</p>
              )}
            </div>
          </>
        ) : (
          <Empty
            title={machine ? "No history for this machine yet" : "Nothing is being monitored yet"}
          >
            {machine ? "" : "Add a machine under Machines & engines. "}The first readings appear a
            minute or two after a machine is added.
          </Empty>
        )}
      </section>
      <section className="panel" aria-label="Alerts">
        <PanelHeading
          title="Alerts"
          description={
            firing.length
              ? `${firing.length} need attention.`
              : "Nothing is over its limits right now."
          }
        >
          <StatusPill
            state={firing.length ? "failed" : "completed"}
            label={firing.length ? "Needs attention" : "All clear"}
          />
        </PanelHeading>
        <div className="settings-body fill">
          <p className="hint">
            An alert opens after two bad readings in a row and closes on the first good one. Queen
            does not send email or chat messages, so check this page.
          </p>
        </div>
        {data.alerts.length > 0 && (
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th>Machine or replica</th>
                  <th>What happened</th>
                  <th>Status</th>
                  <th>Last change</th>
                </tr>
              </thead>
              <tbody>
                {data.alerts.map((a) => (
                  <tr key={`${a.series.kind}/${a.series.id}/${a.rule}/${a.since}`}>
                    <td>{a.series.id}</td>
                    <td>{a.message}</td>
                    <td>
                      <StatusPill
                        state={a.state === "firing" ? "failed" : "completed"}
                        label={a.state === "firing" ? "Firing" : "Resolved"}
                      />
                      {a.observation === "unknown" && <small>Latest reading unknown</small>}
                    </td>
                    <td>{new Date(a.updated).toLocaleString()}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      {!machine && (
        <section className="panel" aria-label="Speed test">
          <PanelHeading
            title="Speed test"
            description={
              data.benchmark_enabled
                ? "Owners can run a short synthetic test from a replica that opted in."
                : "Off. To use it, set benchmark to true under analytics in the controller configuration and name a test model on a replica."
            }
          />
          {data.benchmarks.map((b) => (
            <div className="settings-body fill" key={b.started_at}>
              <h3>
                {b.replica} / {b.engine} <StatusPill state={b.state} />
              </h3>
              <p>
                {b.model} · {new Date(b.started_at).toLocaleString()}
              </p>
              <ErrorNote error={b.error ?? ""} />
              {b.samples.length > 0 && (
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Sample</th>
                        <th>Latency</th>
                        <th>First output</th>
                        <th>Output tokens</th>
                        <th>Tokens/s (total time)</th>
                      </tr>
                    </thead>
                    <tbody>
                      {b.samples.map((s, i) => (
                        <tr key={i}>
                          <td>
                            {i + 1}
                            {s.error ? " (failed)" : ""}
                          </td>
                          <td>{number(s.latency_ms, " ms")}</td>
                          <td>{number(s.first_output_ms, " ms")}</td>
                          <td>{number(s.output_tokens)}</td>
                          <td>{number(s.tokens_per_second)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          ))}
        </section>
      )}
    </div>
  );
}

const clock = (ms: number) =>
  new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });

/** A line chart of one metric; readings further apart than a missed sample are left as a gap. */
function HistoryChart({
  points,
  metric,
}: {
  points: HistoryPoint[];
  metric: { key: Metric; label: string; unit: string };
}) {
  const values = metricValues(points, metric.key);
  const { latest, peak, readings } = summarize(values);
  if (peak === null) return <Empty title="No readings for this yet" />;
  const top = axisMax(peak);
  const left = 44,
    right = 620,
    base = 190,
    height = 170;
  const start = Date.parse(points[0].at),
    end = Date.parse(points[points.length - 1].at);
  const coords = values.map((value, i) =>
    value === null
      ? null
      : [
          left + ((right - left) * (Date.parse(points[i].at) - start)) / Math.max(1, end - start),
          base - (height * value) / top,
        ],
  );
  function connected(from: number, to: number) {
    return (
      !!coords[from] &&
      !!coords[to] &&
      Date.parse(points[to].at) - Date.parse(points[from].at) <= GAP_MS
    );
  }
  const path = coords
    .map((point, index) =>
      point ? `${connected(index - 1, index) ? "L" : "M"}${point[0]},${point[1]}` : "",
    )
    .join(" ");
  const ticks = [0, top / 2, top];
  return (
    <figure className="history-chart">
      <figcaption>
        <strong>{metric.label}</strong> is {number(latest, metric.unit)} now, and reached{" "}
        {number(peak, metric.unit)} at most.
      </figcaption>
      <svg viewBox="0 0 640 220" role="img" aria-label={`${metric.label} over time`}>
        {ticks.map((tick) => {
          const y = base - (height * tick) / top;
          return (
            <g key={tick}>
              <line x1={left} x2={right} y1={y} y2={y} className="chart-grid" />
              <text x={left - 8} y={y + 4} textAnchor="end" className="chart-label">
                {number(tick)}
              </text>
            </g>
          );
        })}
        <path d={path} className="chart-line" />
        {coords.map((p, i) =>
          p && !connected(i - 1, i) && !connected(i, i + 1) ? (
            <circle key={i} cx={p[0]} cy={p[1]} r={3} className="chart-dot" />
          ) : null,
        )}
        <text x={left} y={212} className="chart-label">
          {clock(start)}
        </text>
        <text x={right} y={212} textAnchor="end" className="chart-label">
          {clock(end)}
        </text>
      </svg>
      <p className="hint">
        {readings} readings, {new Date(start).toLocaleDateString()}. A break in the line means the
        value was not reported.
      </p>
    </figure>
  );
}
