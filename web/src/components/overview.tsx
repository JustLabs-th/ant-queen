"use client";
import { useEffect, useState } from "react";
import { api, type Analytics, type AnalyticsRow, type Catalog } from "@/lib/api";
import {
  formatDateTime,
  formatNumber,
  formatPercent,
  milliseconds,
  money,
  plural,
} from "@/lib/format";
import type { ParamPatch, Params } from "@/lib/url-state";
import { KeyFilter, ModelFilter, RangePicker } from "./filters";
import { RouteNotice } from "./route-notice";
import styles from "./routing-overview.module.css";
import { Empty, ErrorNote } from "./ui";

type Metric = "requests" | "errors" | "p95_latency_ms" | "cost_microusd";
const metricLabels: Record<Metric, string> = {
  requests: "Traffic",
  errors: "Errors",
  p95_latency_ms: "P95 latency",
  cost_microusd: "Estimated spend",
};
const metricKeys = Object.keys(metricLabels) as Metric[];

export function OverviewPanel({
  catalog,
  generation,
  params,
  setParams,
  onInspectRequests,
  refresh,
  inspect,
}: {
  catalog: Catalog;
  generation: number;
  params: Params;
  setParams: (patch: ParamPatch) => void;
  refresh: () => void;
  inspect: (id: string) => void;
  onInspectRequests: (model: string, keyID: string) => void;
}) {
  const range = ["24h", "7d", "30d"].includes(params.range) ? params.range : "24h",
    model = params.model ?? "",
    key = params.key ?? "";
  const metric: Metric = metricKeys.includes(params.metric as Metric)
    ? (params.metric as Metric)
    : "requests";
  const [data, setData] = useState<Analytics | null>(null),
    [error, setError] = useState(""),
    [loading, setLoading] = useState(true);
  useEffect(() => {
    const c = new AbortController();
    setLoading(true);
    setError("");
    const q = new URLSearchParams({ range, model, key_id: key });
    api<Analytics>(`/analytics?${q}`, { signal: c.signal })
      .then((v) => !c.signal.aborted && setData(v))
      .catch((e) => !c.signal.aborted && setError(String(e)))
      .finally(() => !c.signal.aborted && setLoading(false));
    return () => c.abort();
  }, [range, model, key, generation]);
  const [live, setLive] = useState(false);
  useEffect(() => {
    if (!live || loading) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) refresh();
    }, 30000);
    return () => window.clearInterval(timer);
  }, [live, loading, refresh]);
  const routes = Object.keys(catalog.route_health ?? {});
  const s = data?.summary;
  const stats: Record<Metric, { value: string; detail: string }> = {
    requests: {
      value: formatNumber(s?.requests),
      detail: `${formatNumber(s?.running ?? 0)} running, ${formatNumber(s?.completed ?? 0)} completed${s?.cache_hits ? `, ${plural(s.cache_hits, "cache hit")}` : ""}`,
    },
    errors: {
      value: s ? formatPercent(s.error_rate) : "—",
      detail: `${formatNumber(s?.errors ?? 0)} failed or rejected`,
    },
    p95_latency_ms: {
      value: milliseconds(s?.p95_latency_ms),
      detail: `Median ${milliseconds(s?.p50_latency_ms)}, first output ${milliseconds(s?.avg_ttft_ms)}`,
    },
    cost_microusd: {
      value: s ? money(s.cost_microusd) : "—",
      detail: `${formatNumber(s?.tokens ?? 0)} tokens, ${formatNumber(s?.estimated_requests ?? 0)} with estimated usage`,
    },
  };
  return (
    <div className="overview">
      <div className="toolbar">
        <RangePicker value={range} onChange={(v) => setParams({ range: v === "24h" ? null : v })} />
        <ModelFilter catalog={catalog} value={model} onChange={(v) => setParams({ model: v })} />
        <KeyFilter value={key} onChange={(v) => setParams({ key: v })} />
        <label className={styles.live}>
          <input type="checkbox" checked={live} onChange={(e) => setLive(e.target.checked)} />{" "}
          Refresh every 30s
        </label>
      </div>
      <ErrorNote error={error} />
      {routes.length > 0 && (
        <section className={styles.paused} aria-label="Current route alerts">
          <strong>Paused or recovering routes · All models</strong>
          {routes.map((alias) => (
            <div key={alias}>
              <b>{alias}</b> · {catalog.models[alias]?.provider} ·{" "}
              <RouteNotice catalog={catalog} alias={alias} />
            </div>
          ))}
        </section>
      )}
      <section className="panel chart-panel" aria-busy={loading} aria-labelledby="activity-title">
        <h2 id="activity-title" className="visually-hidden">
          Gateway activity
        </h2>
        <div className="metric-picker" role="group" aria-label="Metric to chart">
          {metricKeys.map((m) => (
            <button
              key={m}
              className="stat"
              aria-pressed={metric === m}
              onClick={() => setParams({ metric: m === "requests" ? null : m })}
            >
              <span className="stat-label">{metricLabels[m]}</span>
              <strong>{stats[m].value}</strong>
              <small>{stats[m].detail}</small>
            </button>
          ))}
        </div>
        <div className="chart-body">
          {data ? (
            <ActivityChart
              key={`${range}-${model}-${key}-${metric}-${data.since}-${data.until}`}
              data={data}
              metric={metric}
            />
          ) : (
            <div className="empty" role="status">
              {error
                ? "Activity could not be loaded. Use Refresh to try again."
                : "Loading activity…"}
            </div>
          )}
          {loading && data ? (
            <span className="hint" role="status">
              Updating…
            </span>
          ) : null}
        </div>
      </section>
      {data && <ProviderActivity data={data} inspect={inspect} />}
      <div className="overview-grid">
        <Attention data={data} inspect={inspect} />
        <div className="breakdowns">
          <Breakdown
            title="Usage by model"
            rows={data?.by_model ?? []}
            total={s?.cost_microusd ?? 0}
            onSelect={(r) => onInspectRequests(r.name, key)}
          />
          <Breakdown
            title="Usage by API key"
            rows={data?.by_key ?? []}
            total={s?.cost_microusd ?? 0}
            onSelect={(r) => onInspectRequests(model, r.id ?? "")}
          />
        </div>
      </div>
      <p className="footnote">
        {data ? `${formatDateTime(data.since)} to ${formatDateTime(data.until)}. ` : ""}
        Counts inference requests only. Spend is estimated from each model’s token prices and may
        differ from your provider’s invoice.
      </p>
    </div>
  );
}

function ProviderActivity({ data, inspect }: { data: Analytics; inspect: (id: string) => void }) {
  const rows = data.by_provider ?? [];
  const s = data.summary;
  return (
    <section className={styles.activity} aria-labelledby="provider-title">
      <div className={styles.heading}>
        <h2 id="provider-title">Provider attempts</h2>
        <span className="hint">Updated {formatDateTime(data.until)}</span>
      </div>
      <p className="hint">
        Each retry or fallback adds an attempt. A request can succeed after a failed attempt.
      </p>
      {rows.length ? (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Provider</th>
                <th className="num">Attempts</th>
                <th className="num">Retries &amp; fallbacks</th>
                <th className="num">Failed</th>
                <th className="num">P95 duration</th>
                <th>Latest failure</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.provider}>
                  <td data-label="Provider">
                    <strong>{row.provider}</strong>
                  </td>
                  <td data-label="Attempts" className="num">
                    {formatNumber(row.attempts)}
                  </td>
                  <td data-label="Retries & fallbacks" className="num">
                    {formatNumber(row.extra_attempts)}
                  </td>
                  <td data-label="Failed" className="num">
                    <span className={row.failed ? styles.failure : undefined}>
                      {formatNumber(row.failed)}
                    </span>
                  </td>
                  <td data-label="P95 duration" className="num">
                    {milliseconds(row.p95_ms)}
                  </td>
                  <td data-label="Latest failure">
                    {row.latest_id ? (
                      <button className="text-link" onClick={() => inspect(row.latest_id!)}>
                        {row.latest_status && row.latest_status >= 400
                          ? `HTTP ${row.latest_status}`
                          : row.latest_state?.replaceAll("_", " ")}{" "}
                        · Inspect
                      </button>
                    ) : (
                      "—"
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="hint">No provider attempts match these filters.</p>
      )}
      {s.requests > 0 && (
        <div className={styles.timings}>
          <strong>Request latency</strong>
          <span>P50 {milliseconds(s.p50_latency_ms)}</span>
          <span>P95 {milliseconds(s.p95_latency_ms)}</span>
          <span>P99 {milliseconds(s.p99_latency_ms)}</span>
          <span>First output P95 {milliseconds(s.p95_ttft_ms)}</span>
        </div>
      )}
    </section>
  );
}

const issueHelp: Record<string, string> = {
  rate_limit: "Check the key’s request rate and concurrency limits.",
  budget_exceeded: "Review the key’s remaining budget and model prices.",
  model_not_allowed: "Check which models the key’s policy allows.",
  providers_busy: "Check provider capacity and available fallback routes.",
  routes_paused: "Check the current route alerts and provider errors.",
  upstream_timeout: "Check provider response times and idle timeouts.",
  upstream_error: "Inspect the provider’s HTTP status and attempt history.",
  response_interrupted: "Check where the stream ended and whether the client disconnected.",
  retry_budget_exhausted: "Review repeated provider failures before raising retry limits.",
  routing_unavailable: "Check shared Redis connectivity.",
};
function Attention({ data, inspect }: { data: Analytics | null; inspect: (id: string) => void }) {
  const items: {
    tone: string;
    title: string;
    body: string;
    action?: () => void;
    label?: string;
  }[] = [];
  if (data) {
    for (const issue of data.issues ?? []) {
      items.push({
        tone: "bad",
        title: `${issue.total} · ${(issue.code || "Request failed").replaceAll("_", " ")}`,
        body: issueHelp[issue.code] ?? "Inspect the latest request for details.",
        action: () => inspect(issue.latest_id),
        label: "Inspect latest request",
      });
    }
    if (data.summary.estimated_requests > 0)
      items.push({
        tone: "warn",
        title: `${plural(data.summary.estimated_requests, "request has", "requests have")} estimated usage`,
        body: "Spend includes estimates for attempts with unknown usage.",
      });
  }
  return (
    <section className="attention" aria-labelledby="attention-title">
      <h2 id="attention-title">Needs attention</h2>
      {!data ? null : items.length ? (
        <ul>
          {items.map((i) => (
            <li key={i.title}>
              <span className={`sev ${i.tone}`} aria-hidden="true" />
              <div>
                <strong>{i.title}</strong>
                <p>{i.body}</p>
                {i.action ? (
                  <button className="text-link" onClick={i.action}>
                    {i.label}
                  </button>
                ) : null}
              </div>
            </li>
          ))}
        </ul>
      ) : (
        <p className="hint">No request failures or estimated usage in this range.</p>
      )}
    </section>
  );
}

function ActivityChart({ data, metric }: { data: Analytics; metric: Metric }) {
  const points = data.series;
  const [active, setActive] = useState(() => {
    const last = points.findLastIndex((p) => p[metric] != null);
    return Math.max(0, last < 0 ? points.length - 1 : last);
  });
  const values = points.map((p) => p[metric]);
  const max = Math.max(1, ...values.filter((v): v is number => v != null));
  const width = 1000,
    height = 220,
    pad = 12;
  const x = (i: number) => pad + (i / Math.max(1, points.length - 1)) * (width - 2 * pad),
    y = (v: number) => height - pad - (v / max) * (height - 2 * pad);
  const path = values
    .map((v, i) => (v == null ? null : { x: x(i), y: y(v) }))
    .reduce(
      (all, p, i, arr) =>
        p ? `${all} ${i === 0 || !arr[i - 1] ? "M" : "L"}${p.x.toFixed(1)},${p.y.toFixed(1)}` : all,
      "",
    );
  const current = points[active];
  const format = (v: number | null | undefined) =>
    v == null
      ? "—"
      : metric === "cost_microusd"
        ? money(v)
        : metric === "p95_latency_ms"
          ? milliseconds(v)
          : formatNumber(v);
  return (
    <div className={`activity-chart metric-${metric}`}>
      <div className="chart-readout">
        <span>{current ? formatDateTime(current.time) : "No data"}</span>
        <strong>
          {format(current?.[metric])} <small>{metricLabels[metric]}</small>
        </strong>
      </div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label={`${metricLabels[metric]} over the selected time range`}
      >
        <title>
          {metricLabels[metric]} for {points.length} time buckets
        </title>
        {[0, 0.25, 0.5, 0.75, 1].map((n) => (
          <line
            key={n}
            className="grid"
            x1={pad}
            x2={width - pad}
            y1={y(max * n)}
            y2={y(max * n)}
          />
        ))}
        <path className="line" d={path} vectorEffect="non-scaling-stroke" />
        {values.map((v, i) =>
          v == null ? null : (
            <circle
              className="point"
              data-sample="true"
              key={points[i].time}
              cx={x(i)}
              cy={y(v)}
              r="3"
            />
          ),
        )}
        {current && current[metric] != null ? (
          <>
            <line className="cursor" x1={x(active)} x2={x(active)} y1={pad} y2={height - pad} />
            <circle className="point" cx={x(active)} cy={y(current[metric]!)} r="5" />
          </>
        ) : null}
        {points.map((p, i) => (
          <rect
            key={p.time}
            x={x(i) - width / points.length / 2}
            y={0}
            width={width / points.length}
            height={height}
            fill="transparent"
            onMouseEnter={() => setActive(i)}
          >
            <title>
              {formatDateTime(p.time)}: {format(p[metric])}
            </title>
          </rect>
        ))}
      </svg>
      <div className="chart-axis">
        <span>{points[0] ? formatDateTime(points[0].time) : ""}</span>
        <span>{points.at(-1) ? formatDateTime(points.at(-1)!.time) : ""}</span>
      </div>
      <label className="chart-scrubber">
        Inspect time bucket
        <input
          type="range"
          min="0"
          max={Math.max(0, points.length - 1)}
          value={active}
          onChange={(e) => setActive(Number(e.target.value))}
        />
      </label>
      <details className="chart-data">
        <summary>Show chart data as a table</summary>
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Time</th>
                <th className="num">Requests</th>
                <th className="num">Errors</th>
                <th className="num">P95 latency</th>
                <th className="num">Est. spend</th>
              </tr>
            </thead>
            <tbody>
              {points.map((p) => (
                <tr key={p.time}>
                  <td>{formatDateTime(p.time)}</td>
                  <td className="num">{formatNumber(p.requests)}</td>
                  <td className="num">{formatNumber(p.errors)}</td>
                  <td className="num">{milliseconds(p.p95_latency_ms)}</td>
                  <td className="num">{money(p.cost_microusd)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </details>
    </div>
  );
}

function Breakdown({
  title,
  rows,
  total,
  onSelect,
}: {
  title: string;
  rows: AnalyticsRow[];
  total: number;
  onSelect: (row: AnalyticsRow) => void;
}) {
  return (
    <section className="breakdown" aria-label={title}>
      <h2>{title}</h2>
      {rows.length ? (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th className="num">Requests</th>
                <th className="num">Tokens</th>
                <th className="num">Est. spend</th>
                <th className="share-col">Share of spend</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id ?? r.name}>
                  <td>
                    <button
                      className="text-link"
                      disabled={r.id === undefined ? !r.name : !r.id}
                      onClick={() => onSelect(r)}
                    >
                      {r.name || "Not routed"}
                    </button>
                    <small>P95 {milliseconds(r.p95_latency_ms)}</small>
                  </td>
                  <td className="num">
                    {formatNumber(r.requests)}
                    <small>{plural(r.errors, "error")}</small>
                  </td>
                  <td className="num">{formatNumber(r.tokens)}</td>
                  <td className="num">{money(r.cost_microusd)}</td>
                  <td>
                    <span className="share" aria-hidden="true">
                      <span style={{ width: `${total ? (r.cost_microusd / total) * 100 : 0}%` }} />
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <Empty title="No inference traffic in this range.">
          <p>Send a request from Playground to see usage here.</p>
        </Empty>
      )}
    </section>
  );
}
