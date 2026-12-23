"use client";
import { useEffect, useRef, useState } from "react";
import { api, type CaptureEvent, type RequestDetail, type ServedBy } from "@/lib/api";
import { formatDateTime, formatNumber, formatTime, milliseconds, money } from "@/lib/format";
import { capturedConversation, pretty, textOf, type PlaygroundDraft } from "@/lib/inference";
import { Conversation } from "./conversation";
import { CloseIcon, Empty, ErrorNote, StatusPill } from "./ui";

const tabs = [
  ["conversation", "Conversation"],
  ["attempts", "Attempts"],
  ["timing", "Timing"],
  ["tools", "Tools"],
  ["raw", "Raw JSON"],
] as const;
type Tab = (typeof tabs)[number][0];

/** Side panel for one request. It sits beside the list so the list stays in view. */
export function RequestInspector({
  id,
  canRead,
  tab: tabParam,
  onTab,
  onClose,
  onReplay,
}: {
  id: string;
  canRead: boolean;
  tab?: string;
  onTab: (t: Tab) => void;
  onClose: () => void;
  onReplay: (draft: PlaygroundDraft) => void;
}) {
  const tab: Tab = tabs.some(([t]) => t === tabParam) ? (tabParam as Tab) : "conversation";
  const heading = useRef<HTMLHeadingElement>(null);
  const [detail, setDetail] = useState<RequestDetail | null>(null);
  const [events, setEvents] = useState<CaptureEvent[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const payloadController = useRef<AbortController | null>(null);
  const close = useRef(onClose);
  close.current = onClose;

  useEffect(() => {
    heading.current?.focus();
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape" && !document.querySelector("dialog[open]")) close.current();
    }
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      payloadController.current?.abort();
    };
  }, []);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const v = await api<RequestDetail>(`/requests/${id}`, { signal: c.signal });
        if (c.signal.aborted) return;
        setDetail(v);
        if (v.request.state === "running") timer = setTimeout(load, 1500);
      } catch (e) {
        if (!c.signal.aborted) setError(String(e));
      }
    }
    void load();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [id]);
  async function loadPayload() {
    payloadController.current?.abort();
    const c = new AbortController();
    payloadController.current = c;
    setLoading(true);
    setError("");
    try {
      setEvents(await api<CaptureEvent[]>(`/requests/${id}/payload`, { signal: c.signal }));
    } catch (e) {
      if (!c.signal.aborted) setError(String(e));
    } finally {
      if (!c.signal.aborted) setLoading(false);
    }
  }
  const conversation = events ? capturedConversation(events) : null;
  const r = detail?.request;
  const latency = r?.finished_at
    ? Math.max(0, Date.parse(r.finished_at) - Date.parse(r.started_at))
    : null;
  const ttft = r?.first_output_at ? Date.parse(r.first_output_at) - Date.parse(r.started_at) : null;
  const index = tabs.findIndex(([t]) => t === tab);
  return (
    <aside className="inspector" role="dialog" aria-modal="false" aria-labelledby="inspector-title">
      <div className="inspector-head">
        <div>
          <small>{r ? `Request at ${formatDateTime(r.started_at)}` : "Request"}</small>
          <h2 id="inspector-title" className="mono" tabIndex={-1} ref={heading}>
            {id}
          </h2>
        </div>
        <button className="icon" onClick={onClose} aria-label="Close inspector">
          <CloseIcon />
        </button>
      </div>
      <ErrorNote error={error} />
      {!r ? (
        <p role="status" className="loading">
          Loading request…
        </p>
      ) : (
        <>
          <div className="inspector-summary">
            <StatusPill state={r.state} />
            <strong>{r.model || "Not routed"}</strong>
            <span>
              {r.provider ? `via ${r.provider}` : "Not sent to a provider"},{" "}
              {r.stream ? "streamed" : "JSON response"}
            </span>
          </div>
          <dl className="inspector-metrics">
            <div>
              <dt>Total latency</dt>
              <dd>{milliseconds(latency)}</dd>
            </div>
            <div>
              <dt>First output</dt>
              <dd>{milliseconds(ttft)}</dd>
            </div>
            <div>
              <dt>Tokens in / out</dt>
              <dd>
                {formatNumber(r.input_tokens)} / {formatNumber(r.output_tokens)}
              </dd>
            </div>
            <div>
              <dt>Estimated cost</dt>
              <dd>{money(r.cost_microusd)}</dd>
              <small>Usage {r.usage_status.replace(/_/g, " ")}</small>
            </div>
          </dl>
          <div className="actions">
            {canRead ? (
              <button className="primary" disabled={loading} onClick={loadPayload}>
                {loading
                  ? "Loading request and response…"
                  : events
                    ? "Reload request and response"
                    : "Show request and response"}
              </button>
            ) : null}
            {conversation?.request ? (
              <button onClick={() => onReplay({ requestID: id, body: conversation.request! })}>
                Open in Playground
              </button>
            ) : null}
          </div>
          <div className="tabs" role="tablist" aria-label="Request details">
            {tabs.map(([key, name], i) => (
              <button
                key={key}
                id={`inspector-tab-${i}`}
                role="tab"
                aria-selected={tab === key}
                aria-controls="inspector-view"
                tabIndex={tab === key ? 0 : -1}
                onClick={() => onTab(key)}
                onKeyDown={(e) => {
                  if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) return;
                  e.preventDefault();
                  const next =
                    e.key === "Home"
                      ? 0
                      : e.key === "End"
                        ? tabs.length - 1
                        : (i + (e.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
                  onTab(tabs[next][0]);
                  document.getElementById(`inspector-tab-${next}`)?.focus();
                }}
              >
                {name}
              </button>
            ))}
          </div>
          <div
            id="inspector-view"
            role="tabpanel"
            aria-labelledby={`inspector-tab-${index}`}
            tabIndex={0}
            className="inspector-view"
          >
            {tab === "conversation" ? (
              events ? (
                <>
                  {r.state !== "completed" ? (
                    <p className="notice">This request is {r.state}. The answer may be partial.</p>
                  ) : null}
                  <ErrorNote error={conversation?.error ?? ""} />
                  <Conversation messages={conversation?.messages ?? []} />
                </>
              ) : (
                <PayloadPlaceholder canRead={canRead} />
              )
            ) : null}
            {tab === "raw" ? (
              <>
                <details>
                  <summary>Request record and attempts</summary>
                  <pre>{JSON.stringify(detail, null, 2)}</pre>
                </details>
                {events?.map((e) => (
                  <details key={e.id}>
                    <summary>
                      <span className="badge">{e.stage}</span>{" "}
                      {e.attempt_id ? `Attempt ${e.attempt_id.slice(0, 10)}` : "Client"},{" "}
                      {formatTime(e.created_at)}
                    </summary>
                    <pre>{pretty(e.payload_text)}</pre>
                  </details>
                ))}
                {!events ? <PayloadPlaceholder canRead={canRead} /> : null}
              </>
            ) : null}
            {tab === "tools" ? (
              events ? (
                <Tools messages={conversation?.messages ?? []} />
              ) : (
                <PayloadPlaceholder canRead={canRead} />
              )
            ) : null}
            {tab === "attempts" ? (
              detail.attempts.length ? (
                <ol className="attempt-list">
                  {detail.attempts.map((a) => (
                    <li className="attempt" key={a.id}>
                      <div>
                        <strong>Attempt {a.ordinal}</strong>
                        <StatusPill state={a.state} />
                      </div>
                      <p className="mono">
                        {a.provider} / {a.model}
                      </p>
                      <dl>
                        <dt>HTTP status</dt>
                        <dd>{a.http_status || "No response from the provider"}</dd>
                        <dt>Duration</dt>
                        <dd>
                          {milliseconds(
                            a.finished_at
                              ? Date.parse(a.finished_at) - Date.parse(a.started_at)
                              : null,
                          )}
                        </dd>
                        <dt>Started</dt>
                        <dd>{formatDateTime(a.started_at)}</dd>
                        {a.served_by && <ServedByFacts served={a.served_by} />}
                      </dl>
                      <small className="mono">{a.id}</small>
                    </li>
                  ))}
                </ol>
              ) : (
                <Empty title="No upstream attempts.">
                  <p>The gateway rejected this request before contacting a provider.</p>
                </Empty>
              )
            ) : null}
            {tab === "timing" ? <Timing detail={detail} events={events} /> : null}
          </div>
        </>
      )}
    </aside>
  );
}

function ServedByFacts({ served }: { served: ServedBy }) {
  return (
    <>
      <dt>Replica</dt>
      <dd>
        {served.replica} in pool {served.pool}
      </dd>
      <dt>Machine</dt>
      <dd>{served.node}</dd>
      <dt>Started by</dt>
      <dd className={served.operation && "mono"}>
        {served.operation ?? "Not known to be a Queen command"}
      </dd>
      <dt>GPUs</dt>
      <dd>{served.devices?.join(", ") ?? "Not proven for this request"}</dd>
    </>
  );
}

function PayloadPlaceholder({ canRead }: { canRead: boolean }) {
  return canRead ? (
    <Empty title="Request and response are not loaded.">
      <p>
        Bodies are encrypted at rest. Choose “Show request and response” above. Each view is
        recorded in the audit log.
      </p>
    </Empty>
  ) : (
    <Empty title="You can’t view request bodies.">
      <p>Ask an admin for payload access. Metadata, attempts and timing are still available.</p>
    </Empty>
  );
}

function Tools({ messages }: { messages: ReturnType<typeof capturedConversation>["messages"] }) {
  const calls = messages.flatMap((m, index) =>
    (m.tool_calls ?? []).map((t) => ({ ...t, turn: index })),
  );
  const results = messages.filter((m) => m.role === "tool");
  if (!calls.length && !results.length)
    return (
      <Empty title="No tool calls in this request.">
        <p>Function arguments and tool results show up here when a request uses tools.</p>
      </Empty>
    );
  return (
    <div className="tool-list">
      {calls.map((c, i) => (
        <article className="attempt" key={`${c.id}-${i}`}>
          <strong>{c.function?.name || "Unknown function"}</strong>
          <small className="mono">
            {c.id}, message {c.turn + 1}
          </small>
          <h3>Arguments</h3>
          <pre>{pretty(c.function?.arguments || "{}")}</pre>
          {results
            .filter((r) => r.tool_call_id === c.id)
            .map((r, n) => (
              <div key={n}>
                <h3>Tool result</h3>
                <pre>{textOf(r.content)}</pre>
              </div>
            ))}
        </article>
      ))}
      {results
        .filter((r) => !calls.some((c) => c.id === r.tool_call_id))
        .map((r, i) => (
          <article className="attempt" key={i}>
            <strong>Tool result</strong>
            <small className="mono">{r.tool_call_id}</small>
            <pre>{textOf(r.content)}</pre>
          </article>
        ))}
    </div>
  );
}

function Timing({ detail, events }: { detail: RequestDetail; events: CaptureEvent[] | null }) {
  const start = Date.parse(detail.request.started_at);
  const end = detail.request.finished_at ? Date.parse(detail.request.finished_at) : Date.now();
  const total = Math.max(1, end - start);
  const rows: { name: string; start: number; end: number; kind: string }[] = [
    { name: "Whole request", start, end, kind: "whole" },
  ];
  detail.attempts.forEach((a) => {
    const begin = Date.parse(a.started_at),
      finish = a.finished_at ? Date.parse(a.finished_at) : end;
    rows.push({
      name: `Attempt ${a.ordinal}, ${a.provider}`,
      start: begin,
      end: finish,
      kind: a.state === "completed" || a.state === "running" ? "attempt" : "failed",
    });
    const header = events?.find(
      (e) => e.attempt_id === a.id && e.stage === "upstream_response_metadata",
    );
    if (header)
      rows.push({
        name: `Attempt ${a.ordinal}, headers received`,
        start: begin,
        end: Date.parse(header.created_at),
        kind: "headers",
      });
  });
  if (detail.request.first_output_at) {
    const first = Date.parse(detail.request.first_output_at);
    rows.push({ name: "First streamed output", start, end: first, kind: "first" });
  }
  return (
    <div className="timing">
      <h3>Timeline</h3>
      <p>Measured timestamps. Phases can overlap, so durations don’t add up.</p>
      <div className="timing-scale" aria-hidden="true">
        <span>0 ms</span>
        <span>{milliseconds(total)}</span>
      </div>
      {rows.map((r, i) => (
        <div className="timing-row" key={i}>
          <span>{r.name}</span>
          <span className="timing-track">
            <span
              className={`timing-bar k-${r.kind}`}
              style={{
                marginLeft: `${Math.max(0, Math.min(99, ((r.start - start) / total) * 100))}%`,
                width: `${Math.max(0.5, Math.min(100, ((r.end - r.start) / total) * 100))}%`,
              }}
            />
          </span>
          <strong>{milliseconds(Math.max(0, r.end - r.start))}</strong>
        </div>
      ))}
      {!events ? (
        <p className="notice">Show the request and response to add upstream header timings.</p>
      ) : null}
      {!detail.request.first_output_at ? (
        <p className="notice">
          First-output timing appears for streaming requests that return content or tool calls.
        </p>
      ) : null}
    </div>
  );
}
