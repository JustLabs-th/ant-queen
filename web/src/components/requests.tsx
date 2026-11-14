"use client";
import { useEffect, useState } from "react";
import { api, type Catalog, type Principal, type RequestLog } from "@/lib/api";
import { formatNumber, formatWhen, milliseconds, money, plural } from "@/lib/format";
import type { PlaygroundDraft } from "@/lib/inference";
import type { ParamPatch, Params } from "@/lib/url-state";
import { RequestInspector } from "./inspector";
import { KeyFilter, ModelFilter } from "./filters";
import { Empty, ErrorNote, StatusPill } from "./ui";

const PAGE = 50;
const states = ["completed", "failed", "rejected", "running", "incomplete", "interrupted"];

export function RequestsPanel({
  principal,
  catalog,
  generation,
  params,
  setParams,
  onReplay,
}: {
  principal: Principal;
  catalog: Catalog;
  generation: number;
  params: Params;
  setParams: (patch: ParamPatch, mode?: "push" | "replace") => void;
  onReplay: (draft: PlaygroundDraft) => void;
}) {
  const model = params.model ?? "",
    keyID = params.key ?? "",
    state = params.state ?? "",
    owner = params.owner ?? "",
    since = params.from ?? "",
    until = params.until ?? "",
    before = params.before ?? "",
    selected = params.request ?? null;
  const [requests, setRequests] = useState<RequestLog[]>([]);
  const [live, setLive] = useState(true);
  const [updated, setUpdated] = useState<number | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [copied, setCopied] = useState("");
  const filter = (patch: ParamPatch) => setParams({ ...patch, before: null });

  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const query = new URLSearchParams({
      model,
      state,
      key_id: keyID,
      owner_user_id: owner,
      after: since ? new Date(since).toISOString() : "",
      before: before || (until ? new Date(until).toISOString() : ""),
      limit: String(PAGE),
    });
    async function load() {
      setLoading(true);
      try {
        const v = await api<RequestLog[]>(`/requests?${query}`, { signal: c.signal });
        if (!c.signal.aborted) {
          setRequests(v);
          setUpdated(Date.now());
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) setError(String(e));
      } finally {
        if (!c.signal.aborted) {
          setLoading(false);
          if (live && !before)
            timer = setTimeout(function poll() {
              if (document.visibilityState === "visible") void load();
              else timer = setTimeout(poll, 3000);
            }, 3000);
        }
      }
    }
    void load();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [model, state, keyID, owner, since, until, before, generation, live]);

  const now = updated ?? Date.now();
  const scale = niceScale(
    Math.max(
      0,
      ...requests.map(
        (r) => (r.finished_at ? Date.parse(r.finished_at) : now) - Date.parse(r.started_at),
      ),
    ),
  );
  const failed = requests.filter((r) => r.state === "failed" || r.state === "rejected").length;
  const running = requests.filter((r) => r.state === "running").length;
  const filtered = !!(model || keyID || state || owner || since || until);

  return (
    <div className={`requests-layout ${selected ? "has-inspector" : ""}`}>
      <section className="panel request-list" aria-labelledby="request-list-title">
        <div className="toolbar">
          <h2 id="request-list-title" className="visually-hidden">
            Request list
          </h2>
          <ModelFilter catalog={catalog} value={model} onChange={(v) => filter({ model: v })} />
          <KeyFilter value={keyID} onChange={(v) => filter({ key: v })} />
          <label className="field">
            Status
            <select value={state} onChange={(e) => filter({ state: e.target.value })}>
              <option value="">Any status</option>
              {states.map((n) => (
                <option key={n} value={n}>
                  {n[0].toUpperCase() + n.slice(1)}
                </option>
              ))}
            </select>
          </label>
          <label className="field">
            User ID
            <input
              name="owner-id"
              className="mono"
              autoComplete="off"
              spellCheck={false}
              placeholder="Anyone…"
              value={owner}
              onChange={(e) => filter({ owner: e.target.value })}
            />
          </label>
          <label className="field">
            From
            <input
              type="datetime-local"
              value={since}
              onChange={(e) => filter({ from: e.target.value })}
            />
          </label>
          <label className="field">
            Until
            <input
              type="datetime-local"
              value={until}
              onChange={(e) => filter({ until: e.target.value })}
            />
          </label>
          {filtered ? (
            <button
              className="quiet"
              onClick={() =>
                filter({
                  model: null,
                  key: null,
                  state: null,
                  owner: null,
                  from: null,
                  until: null,
                })
              }
            >
              Clear filters
            </button>
          ) : null}
        </div>
        <div className="list-summary">
          <p role="status">
            {loading && !updated
              ? "Loading requests…"
              : `${plural(requests.length, "request")} shown. ${formatNumber(failed)} failed or rejected, ${formatNumber(running)} running.`}
          </p>
          <div className="actions">
            <button aria-pressed={live} onClick={() => setLive((v) => !v)} disabled={!!before}>
              <span className={`signal ${live && !before ? "on" : ""}`} aria-hidden="true" />
              {live ? "Live updates on" : "Live updates paused"}
            </button>
            <button
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(window.location.href);
                  setCopied("Link copied");
                } catch {
                  setCopied("Copy the address bar to share this view");
                }
              }}
            >
              Copy link to this view
            </button>
            <span className="hint" role="status">
              {copied}
            </span>
          </div>
        </div>
        <ErrorNote error={error} />
        <div className="table-scroll">
          <table className="requests-table">
            <thead>
              <tr>
                <th>Request</th>
                <th>Model</th>
                <th>Status</th>
                <th className="trail-head">
                  <span className="visually-hidden">Timeline</span>
                  <span className="ticks" aria-hidden="true">
                    {[0, 0.25, 0.5, 0.75, 1].map((t) => (
                      <span key={t}>{milliseconds(scale * t)}</span>
                    ))}
                  </span>
                </th>
                <th className="num">Latency</th>
                <th className="num wide-only">Tokens</th>
                <th className="num wide-only">Est. cost</th>
              </tr>
            </thead>
            <tbody>
              {requests.map((r) => {
                const end = r.finished_at ? Date.parse(r.finished_at) : now;
                const start = Date.parse(r.started_at);
                const first = r.first_output_at ? Date.parse(r.first_output_at) - start : null;
                return (
                  <tr key={r.id} className={selected === r.id ? "selected" : ""}>
                    <td>
                      <button
                        className="text-link mono"
                        aria-pressed={selected === r.id}
                        onClick={() =>
                          setParams({ request: selected === r.id ? null : r.id }, "push")
                        }
                      >
                        {r.id.slice(0, 14)}…
                      </button>
                      <small>{formatWhen(r.started_at)}</small>
                    </td>
                    <td>
                      <strong className="truncate">{r.model || "Not routed"}</strong>
                      <small className="truncate">{r.provider || "No provider"}</small>
                    </td>
                    <td>
                      <StatusPill state={r.state} />
                      <small>HTTP {r.http_status || "pending"}</small>
                    </td>
                    <td className="trail-cell">
                      <Trail r={r} total={Math.max(0, end - start)} first={first} scale={scale} />
                    </td>
                    <td className="num">
                      {r.finished_at ? milliseconds(end - start) : "Running"}
                      <small>first {milliseconds(first)}</small>
                    </td>
                    <td className="num wide-only">
                      {formatNumber(r.input_tokens + r.output_tokens)}
                      <small>{r.stream ? "Streamed" : "JSON"}</small>
                    </td>
                    <td className="num wide-only">
                      {money(r.cost_microusd)}
                      <small>{r.usage_status.replace(/_/g, " ")}</small>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        {requests.length === 0 && !loading ? (
          filtered ? (
            <Empty title="No requests match these filters.">
              <p>Change or clear the filters to see more requests.</p>
            </Empty>
          ) : (
            <Empty title="No requests yet.">
              <p>
                Send a chat completion with a gateway API key, or try one from Playground. It will
                show up here within a few seconds.
              </p>
              <code>POST /v1/chat/completions</code>
            </Empty>
          )
        ) : null}
        <div className="legend" aria-label="Timeline legend">
          <span>
            <i className="lg-wait" />
            Waiting for first output
          </span>
          <span>
            <i className="lg-out" />
            Output
          </span>
          <span>
            <i className="lg-dot" />
            First output
          </span>
          <span>
            <i className="lg-fail">×</i>
            Ended with an error
          </span>
        </div>
        <div className="pagination">
          <button disabled={!before} onClick={() => setParams({ before: null })}>
            Newest requests
          </button>
          <button
            disabled={requests.length < PAGE}
            onClick={() => setParams({ before: requests[requests.length - 1].started_at })}
          >
            Older requests
          </button>
        </div>
      </section>
      {selected ? (
        <RequestInspector
          key={selected}
          id={selected}
          canRead={principal.can_read_payload}
          tab={params.tab}
          onTab={(t) => setParams({ tab: t === "conversation" ? null : t })}
          onReplay={onReplay}
          onClose={() => setParams({ request: null, tab: null }, "push")}
        />
      ) : null}
    </div>
  );
}

/** Rounds the slowest visible request up to a readable axis length. */
function niceScale(max: number) {
  const steps = [500, 1000, 2000, 4000, 5000, 10000, 20000, 30000, 60000, 120000, 300000, 600000];
  return steps.find((s) => s >= max) ?? Math.ceil(max / 600000) * 600000;
}

function Trail({
  r,
  total,
  first,
  scale,
}: {
  r: RequestLog;
  total: number;
  first: number | null;
  scale: number;
}) {
  const pct = (ms: number) => `${Math.min(100, (ms / scale) * 100)}%`;
  const span = (a: number, b: number) => ({
    left: pct(a),
    width: pct(Math.max(b - a, scale * 0.006)),
  });
  const bad = r.state === "failed" || r.state === "rejected";
  const waitEnd = first ?? total;
  const label =
    `${r.state} after ${milliseconds(total)}` +
    (first != null ? `, first output at ${milliseconds(first)}` : ", no output");
  return (
    <span className="trail" role="img" aria-label={label}>
      <span className="base" />
      <span
        className={`seg wait ${r.state === "running" && first == null ? "live" : ""}`}
        style={span(0, waitEnd)}
      />
      {first != null && total > first ? (
        <span
          className={`seg out ${r.state === "running" ? "live" : ""} ${r.state === "interrupted" || r.state === "incomplete" ? "cut" : ""} ${bad ? "bad" : ""}`}
          style={span(first, total)}
        />
      ) : null}
      {first != null ? <span className="dot" style={{ left: pct(first) }} /> : null}
      {bad ? (
        <span className="x" style={{ left: pct(total) }} aria-hidden="true">
          ×
        </span>
      ) : null}
      {r.state === "interrupted" ? <span className="end" style={{ left: pct(total) }} /> : null}
      {r.error_code && total < scale * 0.5 ? (
        <span className="trail-note" style={{ left: pct(total) }}>
          {r.error_code.replace(/_/g, " ")}
        </span>
      ) : null}
    </span>
  );
}
