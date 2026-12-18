"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { Empty, ErrorNote, PanelHeading, StatusPill, number, sentence } from "./ui";

type HistoryPoint = {
  at: string;
  status: string;
  cpu_pct: number | null;
  memory_pct: number | null;
  gpu_pct: number | null;
  temperature_c: number | null;
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  generated_tokens_total: number | null;
  in_flight: number | null;
};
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
type Metric = Exclude<keyof HistoryPoint, "at" | "status">;
const metrics: { key: Metric; label: string; unit: string }[] = [
  { key: "cpu_pct", label: "CPU utilization", unit: "%" },
  { key: "memory_pct", label: "Memory utilization", unit: "%" },
  { key: "gpu_pct", label: "Peak GPU utilization", unit: "%" },
  { key: "temperature_c", label: "Peak GPU temperature", unit: " °C" },
  { key: "running_requests", label: "Engine running requests", unit: "" },
  { key: "waiting_requests", label: "Engine waiting requests", unit: "" },
  { key: "kv_cache_ratio", label: "KV cache", unit: "%" },
  { key: "generated_tokens_total", label: "Generated tokens (cumulative)", unit: "" },
  { key: "in_flight", label: "Queen in-flight requests", unit: "" },
];

export function AnalyticsPanel({ generation }: { generation: number }) {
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
          setData(result);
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
  }, [generation]);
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
      <section className="panel" aria-label="Infrastructure analytics">
        <PanelHeading title="Infrastructure analytics" />
        <ErrorNote error={error} />
        {!error && (
          <div className="settings-body">
            {data ? (
              <Empty title="Analytics disabled">
                Enable analytics in the controller configuration.
              </Empty>
            ) : (
              <p role="status">Loading analytics...</p>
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
  return (
    <section className="panel" aria-label="Infrastructure analytics">
      <PanelHeading
        title="Historical metrics"
        description={`24-hour retention, one-minute samples. ${data.persistent ? "Local file storage." : "In-memory history."}`}
      />
      <ErrorNote error={data.storage_error ?? ""} />
      <div className="settings-body">
        {key ? (
          <>
            <div className="form-pair">
              <label className="field">
                Series
                <select value={key} onChange={(e) => setSeries(e.target.value)}>
                  {data.series.map((s) => (
                    <option key={`${s.kind}/${s.id}`} value={`${s.kind}/${s.id}`}>
                      {s.kind}: {s.id}
                    </option>
                  ))}
                </select>
              </label>
              <label className="field">
                Metric
                <select
                  value={activeMetric.key}
                  onChange={(e) => setMetric(e.target.value as Metric)}
                >
                  {options.map((m) => (
                    <option key={m.key} value={m.key}>
                      {m.label}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            {historyError?.key === key ? (
              <ErrorNote error={historyError.message} />
            ) : history?.key === key ? (
              <HistoryChart points={history.points} metric={activeMetric} />
            ) : (
              <p role="status">Loading metric samples...</p>
            )}
          </>
        ) : (
          <Empty title="No monitored resources" />
        )}
      </div>
      <PanelHeading
        title="Alerts"
        level={3}
        description={`${data.alerts.filter((a) => a.state === "firing").length} active. Thresholds require two consecutive samples.`}
      />
      {data.alerts.length === 0 ? (
        <Empty title="No alerts" />
      ) : (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Resource</th>
                <th>Alert</th>
                <th>State</th>
                <th>Latest observation</th>
                <th>Updated</th>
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
                      label={sentence(a.state)}
                    />
                  </td>
                  <td>{sentence(a.observation ?? "unknown")}</td>
                  <td>{new Date(a.updated).toLocaleString()}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <PanelHeading
        title="Quick benchmarks"
        level={3}
        description={
          data.benchmark_enabled
            ? "Owners can run synthetic benchmarks from an opted-in replica."
            : "Benchmarks are disabled in the controller configuration."
        }
      />
      {data.benchmarks.length === 0 && <Empty title="No benchmark results" />}
      {data.benchmarks.map((b) => (
        <div className="settings-body" key={b.started_at}>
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
  );
}

function HistoryChart({
  points,
  metric,
}: {
  points: HistoryPoint[];
  metric: { key: Metric; label: string; unit: string };
}) {
  const values = points.map((p) =>
    p[metric.key] == null
      ? null
      : Number(p[metric.key]) * (metric.key === "kv_cache_ratio" ? 100 : 1),
  );
  const known = values.filter((v): v is number => v !== null);
  if (!known.length) return <Empty title="No metric samples available" />;
  const max = Math.max(1, ...known);
  const start = Date.parse(points[0].at),
    end = Date.parse(points[points.length - 1].at);
  const coords = values.map((value, i) =>
    value === null
      ? null
      : [
          20 + (560 * (Date.parse(points[i].at) - start)) / Math.max(1, end - start),
          150 - (130 * value) / max,
        ],
  );
  function connected(left: number, right: number) {
    return (
      !!coords[left] &&
      !!coords[right] &&
      Date.parse(points[right].at) - Date.parse(points[left].at) <= 120000
    );
  }
  const path = coords
    .map((point, index) =>
      point ? `${connected(index - 1, index) ? "L" : "M"}${point[0]},${point[1]}` : "",
    )
    .join(" ");
  return (
    <div>
      <p>
        {metric.label} · Latest: {number(values[values.length - 1], metric.unit)} · Peak:{" "}
        {number(Math.max(...known), metric.unit)}
      </p>
      <svg
        viewBox="0 0 600 170"
        role="img"
        aria-label={`${metric.label} over time`}
        style={{ width: "100%", maxHeight: 220 }}
      >
        <path d="M20 20 V150 H580" stroke="currentColor" opacity={0.3} fill="none" />
        <path d={path} stroke="currentColor" strokeWidth={2} fill="none" />
        {coords.map((p, i) =>
          p && !connected(i - 1, i) && !connected(i, i + 1) ? (
            <circle key={i} cx={p[0]} cy={p[1]} r={3} fill="currentColor" />
          ) : null,
        )}
      </svg>
      <p>
        {new Date(start).toLocaleString()} — {new Date(end).toLocaleString()} · {known.length}{" "}
        readings; missing values are gaps.
      </p>
    </div>
  );
}
