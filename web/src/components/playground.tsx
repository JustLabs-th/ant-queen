"use client";
import { RouteNotice } from "./route-notice";
import { useEffect, useRef, useState } from "react";
import { api, money, milliseconds, type Catalog, type RequestDetail } from "@/lib/api";
import {
  chatRequest,
  consumeCompletion,
  emptyCompletion,
  type ChatRequest,
  type Completion,
  type PlaygroundDraft,
  type ChatMessage,
  textOf,
} from "@/lib/inference";

/** Replaces a message's text, keeping any images it carries. */
function withText(content: ChatMessage["content"], text: string): ChatMessage["content"] {
  if (!Array.isArray(content)) return text;
  return [{ type: "text", text }, ...content.filter((p) => p.type !== "text")];
}
import { PricingWarning } from "./pricing";
import { Conversation } from "./conversation";
import { StatusPill } from "./ui";
function initialRequest(catalog: Catalog, model?: string): ChatRequest {
  return {
    model: model && catalog.models[model] ? model : (Object.keys(catalog.models)[0] ?? ""),
    messages: [
      { role: "system", content: "You are a helpful assistant." },
      { role: "user", content: "" },
    ],
    max_tokens: 256,
    temperature: 0.7,
    stream: true,
  };
}
export function PlaygroundPanel({
  catalog,
  initialToken,
  initialModel,
  onUpdated,
  draft,
  onInspect,
}: {
  catalog: Catalog;
  initialToken: string;
  /** The alias a link asked for; ignored when it is not in the catalog. */
  initialModel?: string;
  onUpdated?: () => void;
  draft: PlaygroundDraft | null;
  onInspect: (id: string) => void;
}) {
  const [body, setBody] = useState<ChatRequest>(
    () => draft?.body ?? initialRequest(catalog, initialModel),
  );
  const [token, setToken] = useState(initialToken);
  const [unpriced, setUnpriced] = useState<string[]>([]);
  const pricePanel = useRef<HTMLDivElement>(null);
  const outputPanel = useRef<HTMLElement>(null);
  function revealResult() {
    if (window.matchMedia("(max-width: 760px)").matches)
      outputPanel.current?.scrollIntoView({ block: "start" });
  }
  const [allowed, setAllowed] = useState<string[] | null>(null);
  const [checking, setChecking] = useState(false);
  const [accessError, setAccessError] = useState("");
  const accessController = useRef<AbortController | null>(null);
  const selected = catalog.models[body.model];
  const [cacheModel, setCacheModel] = useState("");
  const [cacheResult, setCacheResult] = useState("");
  const canCache =
    !!selected?.cache_ttl_seconds &&
    !body.stream &&
    body.temperature === 0 &&
    (!body.tools || (Array.isArray(body.tools) && !body.tools.length));
  const useCache = canCache && cacheModel === body.model;
  const needsPricing = unpriced.includes(body.model);
  const blocked = allowed !== null && !allowed.includes(body.model);
  const choices = allowed ?? Object.keys(catalog.models);

  function selectModel(model: string) {
    const m = catalog.models[model];
    patch({
      model,
      max_tokens: Math.min(body.max_tokens ?? 256, m?.max_output_tokens ?? 1000000),
      temperature: Math.min(
        body.temperature ?? 0.7,
        catalog.providers[m?.provider]?.type === "anthropic" ? 1 : 2,
      ),
    });
  }

  async function checkAccess() {
    const c = new AbortController();
    accessController.current = c;
    setChecking(true);
    setAccessError("");
    setAllowed(null);
    try {
      const response = await fetch("/v1/models", {
        headers: { Authorization: "Bearer " + token.trim() },
        signal: c.signal,
        cache: "no-store",
        redirect: "error",
      });
      if (!response.ok) {
        if ([401, 403].includes(response.status)) setAllowed([]);
        setAccessError(
          [401, 403].includes(response.status)
            ? "Key rejected. Check that it is active and copied in full."
            : "Unable to list models (HTTP " + response.status + "). Try again.",
        );
        return;
      }
      const { data } = (await response.json()) as {
        data: { id: string; pricing_required?: boolean }[];
      };
      setUnpriced(data.filter((m) => m.pricing_required).map((m) => m.id));
      const names = data.map((m) => m.id);
      setAllowed(names);
      // Never silently reroute a replay or a prepared prompt.
      if (names.length && !names.includes(body.model) && !draft && !user && !json)
        selectModel(names[0]);
    } catch {
      if (!c.signal.aborted)
        setAccessError("Could not check access. Verify the gateway connection.");
    } finally {
      if (!c.signal.aborted) setChecking(false);
    }
  }
  const [sent, setSent] = useState<ChatRequest | null>(null);
  const [pinned, setPinned] = useState<{
    request: ChatRequest;
    answer: ChatMessage;
    elapsed: number | null;
    first: number | null;
    id: string;
    detail: RequestDetail | null;
  } | null>(null);
  const [result, setResult] = useState<Completion>(emptyCompletion);
  const [status, setStatus] = useState<"idle" | "running" | "completed" | "error" | "cancelled">(
    "idle",
  );
  const [error, setError] = useState("");
  const [requestID, setRequestID] = useState("");
  const [record, setRecord] = useState<RequestDetail | null>(null);
  const [firstOutput, setFirstOutput] = useState<number | null>(null);
  const [duration, setDuration] = useState<number | null>(null);
  const [copyStatus, setCopyStatus] = useState("");
  const [json, setJSON] = useState("");
  const mounted = useRef(true);
  const controller = useRef<AbortController | null>(null);
  const settlementController = useRef<AbortController | null>(null);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      accessController.current?.abort();
      controller.current?.abort();
      settlementController.current?.abort();
    };
  }, []);
  const running = status === "running";
  const messages = body.messages;
  const lastUser = messages.findLastIndex((m) => m.role === "user");
  const user = lastUser >= 0 ? textOf(messages[lastUser].content) : "";
  const system = messages
    .filter((m) => m.role === "system")
    .map((m) => textOf(m.content))
    .join("\n\n");
  function patch(v: Partial<ChatRequest>) {
    setBody((b) => ({ ...b, ...v }));
    setJSON("");
  }
  function setUser(value: string) {
    patch({
      messages:
        lastUser < 0
          ? [...messages, { role: "user", content: value }]
          : messages.map((m, i) =>
              i === lastUser ? { ...m, content: withText(m.content, value) } : m,
            ),
    });
  }
  function setSystem(value: string) {
    patch({
      messages: [
        ...(value ? [{ role: "system", content: value }] : []),
        ...messages.filter((m) => m.role !== "system"),
      ],
    });
  }
  async function loadSettlement(id: string) {
    settlementController.current?.abort();
    const c = new AbortController();
    settlementController.current = c;
    try {
      for (let i = 0; i < 15; i++) {
        const v = await api<RequestDetail>(`/requests/${id}`, { signal: c.signal });
        if (c.signal.aborted) return;
        setRecord(v);
        setPinned((previous) => (previous?.id === id ? { ...previous, detail: v } : previous));
        if (v.request.finished_at) {
          onUpdated?.();
          return;
        }
        await new Promise<void>((resolve) => {
          const timer = setTimeout(resolve, 200);
          c.signal.addEventListener(
            "abort",
            () => {
              clearTimeout(timer);
              resolve();
            },
            { once: true },
          );
        });
        if (c.signal.aborted) return;
      }
    } catch (e) {
      if (!c.signal.aborted)
        setError(
          (previous) =>
            previous || `Request sent, but usage settlement could not be loaded: ${String(e)}`,
        );
    }
  }
  async function run(e: React.FormEvent) {
    e.preventDefault();
    if (running || checking || blocked || needsPricing || json) return;
    settlementController.current?.abort();
    setError("");
    setRecord(null);
    setCacheResult("");
    setResult(emptyCompletion());
    setFirstOutput(null);
    setDuration(null);
    setRequestID("");
    const c = new AbortController();
    controller.current = c;
    setStatus("running");
    const started = performance.now();
    let retryAfter: string | null = null;
    let first = false,
      id = "";
    try {
      const validated = chatRequest(JSON.stringify(body));
      if (!validated) throw new Error("Enter a valid model and conversation");
      setSent(validated);
      const payload = {
        ...validated,
        ...(validated.stream ? { stream_options: { include_usage: true } } : {}),
      };
      if (!validated.stream) delete payload.stream_options;
      const response = await fetch("/v1/chat/completions", {
        method: "POST",
        signal: c.signal,
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${token.trim()}`,
          ...(useCache ? { "X-Gateway-Cache": "use" } : {}),
        },
        body: JSON.stringify(payload),
      });
      retryAfter = response.headers.get("Retry-After");
      id = response.headers.get("X-Request-ID") ?? "";
      if (response.ok) setCacheResult(response.headers.get("X-Gateway-Cache") ?? "");
      setRequestID(id);
      await consumeCompletion(response, (v) => {
        if (c.signal.aborted) return;
        setResult(v);
        if (!first && (v.content || v.tools.length)) {
          first = true;
          revealResult();
          setFirstOutput(performance.now() - started);
        }
      });
      if (!c.signal.aborted) setStatus("completed");
    } catch (e) {
      if (c.signal.aborted) {
        setStatus("cancelled");
        setError(
          "Request cancelled. Any partial answer is retained below; usage may still be charged.",
        );
      } else {
        setStatus("error");
        const issue = e instanceof Error ? e : new Error(String(e));
        const help: Record<string, string> = {
          routing_unavailable: "Shared routing is temporarily unavailable. Try again shortly.",
          gateway_draining: "The gateway is restarting. Try again shortly.",
          retry_budget_exhausted:
            "The provider rejected this request. Automatic retries are temporarily limited. Check request history before trying again.",
          upstream_timeout:
            "The provider stopped responding. Check the request history before retrying.",
          gateway_busy: "The gateway is at capacity. Try again in a second.",
          providers_busy: "All available providers are busy. Try again in a second.",
          routes_paused: retryAfter
            ? `All eligible routes are paused. Try again in ${retryAfter} seconds.`
            : "All eligible routes are paused. Try again shortly.",
          pricing_required: "Set model pricing above, then run again.",
          model_not_allowed: "Check access and choose an alias available to this key.",
          budget_exceeded:
            "The remaining budget cannot cover the reservation. Reduce max output tokens or choose a lower-cost model.",
          rate_limit: "Wait for other requests to finish or retry in a minute.",
          provider_unconfigured: "Ask the provider owner to configure a credential in Providers.",
          upstream_error:
            "Check the actual route below and open the request to review the upstream response.",
        };
        if (issue.name === "pricing_required") setUnpriced((previous) => [...previous, body.model]);
        setError(Object.hasOwn(help, issue.name) ? help[issue.name] : issue.message);
        if (issue.name !== "pricing_required") revealResult();
        else requestAnimationFrame(() => pricePanel.current?.scrollIntoView({ block: "center" }));
      }
    } finally {
      setDuration(performance.now() - started);
      if (controller.current === c) controller.current = null;
      if (id && mounted.current) void loadSettlement(id);
    }
  }
  const requestForCurl = {
    ...body,
    ...(body.stream ? { stream_options: { include_usage: true } } : {}),
  };
  if (!body.stream) delete requestForCurl.stream_options;
  const curl = `curl '${typeof window !== "undefined" ? window.location.origin : "http://localhost:8080"}/v1/chat/completions' \\
  -H "Authorization: Bearer $GATEWAY_API_KEY" \\
  -H 'Content-Type: application/json' \\
  ${useCache ? "-H 'X-Gateway-Cache: use' " : ""}${body.stream ? "-N " : ""}-d '${JSON.stringify(requestForCurl, null, 2).replace(/'/g, "'\\''")}'`;
  const responseMessage: ChatMessage = {
    role: "assistant",
    content: result.content || null,
    ...(result.tools.length ? { tool_calls: result.tools } : {}),
  };
  return (
    <div className="playground">
      <section className="panel playground-config">
        <div className="panel-heading">
          <div>
            <h2>Compose a request</h2>
            <p>Goes through the same limits and logging as your apps.</p>
          </div>
          <span className="badge">Chat completions</span>
        </div>
        {draft ? (
          <div className="notice">
            Copied from request <code>{draft.requestID.slice(0, 14)}…</code>. Sending creates a new
            request.
          </div>
        ) : null}
        <form onSubmit={run}>
          <fieldset disabled={running || checking} className="playground-fields">
            <label>
              Gateway API key
              <input
                type="password"
                aria-label="Gateway API key"
                aria-describedby="playground-key-help"
                value={token}
                onChange={(e) => {
                  setToken(e.target.value);
                  setUnpriced([]);
                  setAllowed(null);
                  setAccessError("");
                }}
                placeholder="gw_live_…"
                name="gateway-key"
                spellCheck={false}
                autoComplete="off"
                required
              />
              <small id="playground-key-help">
                Kept on this page only. It isn’t saved or included in the copied cURL command.
              </small>
            </label>
            <div className="playground-access">
              <button type="button" disabled={!token.trim()} onClick={checkAccess}>
                {checking ? "Checking..." : allowed ? "Refresh access" : "Check access"}
              </button>
              <small role="status">
                {accessError ||
                  (allowed === null
                    ? "Lists models without sending your message."
                    : allowed.length === 0
                      ? "No models available. Check the assigned policy."
                      : (needsPricing ? "Pricing needed" : "Access verified") +
                        " · " +
                        allowed.length +
                        " available · " +
                        allowed.join(", "))}
              </small>
            </div>
            <div className="form-pair">
              <label>
                Model alias
                <select value={body.model} onChange={(e) => selectModel(e.target.value)} required>
                  {blocked ? (
                    <option disabled value={body.model}>
                      {body.model} (no access)
                    </option>
                  ) : !choices.includes(body.model) && body.model ? (
                    <option value={body.model}>{body.model} (not in catalog)</option>
                  ) : null}
                  {choices.map((n) => (
                    <option key={n}>{n}</option>
                  ))}
                </select>
              </label>
              <label>
                Max output tokens
                <input
                  type="number"
                  min="1"
                  max={catalog.models[body.model]?.max_output_tokens ?? 1000000}
                  value={body.max_tokens ?? 256}
                  onChange={(e) => patch({ max_tokens: Number(e.target.value) })}
                  required
                />
              </label>
            </div>
            {needsPricing && (
              <div ref={pricePanel}>
                <PricingWarning
                  names={[body.model]}
                  catalog={catalog}
                  onUpdated={
                    onUpdated
                      ? () => {
                          onUpdated();
                          setUnpriced((old) => old.filter((n) => n !== body.model));
                          setError("");
                          setStatus("idle");
                          void checkAccess();
                        }
                      : undefined
                  }
                />
              </div>
            )}
            {blocked && <small role="alert">Choose an available alias or change the key.</small>}
            {selected && (
              <div className="playground-route">
                <strong>{selected.adaptive ? "Adaptive pool" : "Configured route"}</strong>
                <ol>
                  <li>
                    {selected.provider} / {selected.model}
                    <RouteNotice catalog={catalog} alias={body.model} />
                  </li>
                  {selected.fallbacks?.map((f) => {
                    const m = catalog.models[f.alias];
                    const reason =
                      !m || m.provider !== f.provider
                        ? "mapping changed"
                        : allowed && !allowed.includes(f.alias)
                          ? "no access"
                          : (body.max_tokens ?? 256) > m.max_output_tokens
                            ? "output limit exceeded"
                            : unpriced.includes(f.alias)
                              ? "missing price"
                              : "";
                    return (
                      <li key={f.alias}>
                        {f.alias} · {f.provider}
                        {!reason && <RouteNotice catalog={catalog} alias={f.alias} />}
                        {reason ? (
                          <strong className="warn-text"> · skipped ({reason})</strong>
                        ) : null}
                      </li>
                    );
                  })}
                </ol>
                {!!selected.fallbacks?.length && (
                  <small>
                    {selected.adaptive
                      ? "Any eligible model may receive the full conversation first and apply its own pricing."
                      : "Eligible backups may receive the full conversation."}{" "}
                    The gateway checks limits and compatibility at run time.
                  </small>
                )}
              </div>
            )}
            <label className="checkbox stream-toggle">
              <input
                type="checkbox"
                checked={body.stream ?? false}
                onChange={(e) => patch({ stream: e.target.checked })}
              />
              Stream response
            </label>
            {!!selected?.cache_ttl_seconds && (
              <div>
                <label className="checkbox">
                  <input
                    type="checkbox"
                    checked={useCache}
                    disabled={!canCache}
                    onChange={(e) => setCacheModel(e.target.checked ? body.model : "")}
                  />{" "}
                  Reuse identical answers for {selected.cache_ttl_seconds}s
                </label>
                <small className="hint">
                  {canCache
                    ? "Text only. A cache hit uses no provider tokens."
                    : "Turn off streaming, remove tools and set temperature to 0 to use the cache."}
                </small>
              </div>
            )}
            <details className="setup-details">
              <summary>Temperature and system instructions</summary>
              <div className="stack">
                {" "}
                <div className="form-pair">
                  <label>
                    Temperature
                    <input
                      type="number"
                      min="0"
                      max={
                        catalog.providers[catalog.models[body.model]?.provider]?.type ===
                        "anthropic"
                          ? "1"
                          : "2"
                      }
                      step="0.1"
                      value={body.temperature ?? 0.7}
                      onChange={(e) => patch({ temperature: Number(e.target.value) })}
                    />
                  </label>
                </div>
                <label className="field">
                  System instructions
                  <textarea
                    rows={3}
                    value={system}
                    onChange={(e) => setSystem(e.target.value)}
                    placeholder="Optional system instructions"
                  />
                </label>
              </div>
            </details>
            <label>
              User message
              <textarea
                rows={5}
                value={user}
                onChange={(e) => setUser(e.target.value)}
                placeholder="Ask the model something…"
                required
              />
            </label>
            <details className="advanced-request">
              <summary>Edit the request as JSON, including tools and earlier messages</summary>
              <textarea
                aria-label="Advanced request JSON"
                className="mono"
                rows={14}
                value={json || JSON.stringify(body, null, 2)}
                onChange={(e) => setJSON(e.target.value)}
              />
              <button
                type="button"
                onClick={() => {
                  const parsed = chatRequest(json || JSON.stringify(body));
                  if (!parsed) {
                    setError("Invalid request JSON: model and messages are required");
                    return;
                  }
                  setBody(parsed);
                  setJSON("");
                  setError("");
                }}
              >
                Apply JSON
              </button>
              <small>
                Apply your changes before you run the request. The gateway checks the parameters it
                supports.
              </small>
            </details>
          </fieldset>
          {json && <small role="status">Apply the JSON changes above before running.</small>}
          <div className="playground-actions">
            <button
              className="primary"
              disabled={running || checking || !token.trim() || blocked || needsPricing || !!json}
            >
              {running ? "Generating…" : "Run request"}
            </button>
            {running ? (
              <button type="button" onClick={() => controller.current?.abort()}>
                Stop generation
              </button>
            ) : (
              <button
                type="button"
                disabled={checking}
                onClick={() => {
                  settlementController.current?.abort();
                  setPinned(null);
                  setSent(null);
                  setBody({
                    ...initialRequest(catalog),
                    model: allowed?.[0] ?? body.model,
                    max_tokens: Math.min(
                      256,
                      catalog.models[allowed?.[0] ?? body.model]?.max_output_tokens ?? 256,
                    ),
                  });
                  setJSON("");
                  setResult(emptyCompletion());
                  setRecord(null);
                  setRequestID("");
                  setStatus("idle");
                  setError("");
                  setDuration(null);
                  setFirstOutput(null);
                }}
              >
                New conversation
              </button>
            )}
          </div>
        </form>
        <details className="curl-example">
          <summary>cURL command</summary>
          <pre>{curl}</pre>
          <button
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(curl);
                setCopyStatus("Copied without credentials");
              } catch {
                setCopyStatus("Clipboard unavailable. Select the command above to copy.");
              }
            }}
          >
            Copy cURL
          </button>
          <small role="status">{copyStatus}</small>
        </details>
      </section>
      <section ref={outputPanel} className="panel playground-output">
        <div className="panel-heading">
          <div>
            <h2>Response</h2>
            <p>
              {status === "idle"
                ? "The answer appears here."
                : status === "running"
                  ? "Streaming through the gateway…"
                  : `Request ${status}.`}
            </p>
          </div>
          <StatusPill
            state={
              status === "error"
                ? "failed"
                : status === "cancelled"
                  ? "interrupted"
                  : status === "idle"
                    ? ""
                    : status
            }
            label={status[0].toUpperCase() + status.slice(1)}
          />
        </div>
        {pinned && (
          <section aria-label="Pinned result" className="playground-route">
            <strong>Pinned · {pinned.request.model}</strong>
            <small>
              Elapsed {milliseconds(pinned.elapsed)} · First output {milliseconds(pinned.first)} ·
              Cost{" "}
              {pinned.detail?.request.finished_at
                ? money(pinned.detail.request.cost_microusd)
                : pinned.id === requestID
                  ? "Pending"
                  : "Unavailable"}
            </small>
            <Conversation messages={[pinned.answer]} />
            <small>
              {JSON.stringify(body.messages) === JSON.stringify(pinned.request.messages)
                ? "Choose another model and run again to compare. Each request uses your budget."
                : "The current conversation differs from the pinned request."}
            </small>
            <div className="playground-actions">
              <button
                disabled={running || checking}
                onClick={() => {
                  setBody({ ...pinned.request, model: body.model });
                  setJSON("");
                }}
              >
                Restore pinned prompt
              </button>
              <button onClick={() => setPinned(null)}>Unpin</button>
            </div>
          </section>
        )}
        {error ? (
          <p role="alert" className="error">
            {error}
          </p>
        ) : null}
        {!!record?.attempts?.length && (
          <div className="playground-route">
            <strong>Actual route · {record.request.model}</strong>
            <ol>
              {record.attempts.map((a) => (
                <li key={a.id}>
                  {a.provider} / {a.model} · {a.http_status || a.state}
                </li>
              ))}
            </ol>
          </div>
        )}
        <div className="playground-result-metrics">
          <div>
            <small>Elapsed</small>
            <strong>{milliseconds(duration)}</strong>
          </div>
          <div>
            <small>Browser first output</small>
            <strong>{milliseconds(firstOutput)}</strong>
          </div>
          <div>
            <small>Input / output</small>
            <strong>
              {result.usage
                ? `${result.usage.prompt_tokens} / ${result.usage.completion_tokens}`
                : "—"}
            </strong>
          </div>
          <div>
            <small>Estimated cost</small>
            <strong>
              {record?.request.finished_at ? money(record.request.cost_microusd) : "—"}
            </strong>
          </div>
        </div>
        {result.content || result.tools.length ? (
          <Conversation messages={[responseMessage]} streaming={running} />
        ) : error ? null : (
          <div className="empty">
            <h3>{running ? "Waiting for the first output…" : "No response yet."}</h3>
            <p>
              Enter a gateway API key that can use the selected model, write a message and run the
              request.
            </p>
          </div>
        )}
        {cacheResult && (
          <p className="usage-note" role="status">
            {cacheResult === "HIT"
              ? "Cache hit · No provider charge. Token counts describe the original answer."
              : cacheResult === "MISS"
                ? "Cache miss · Sent to provider."
                : "Cache bypassed · Sent to provider."}
          </p>
        )}
        {record ? (
          <p className="usage-note">
            Usage {record.request.usage_status.replace(/_/g, " ")}. Gateway first output{" "}
            {milliseconds(
              record.request.first_output_at
                ? Date.parse(record.request.first_output_at) - Date.parse(record.request.started_at)
                : null,
            )}
            {!record.request.finished_at ? ". Settling usage…" : ""}
          </p>
        ) : null}
        {requestID ? (
          <div className="result-request">
            <code>{requestID}</code>
            <button disabled={running} onClick={() => onInspect(requestID)}>
              View in Requests
            </button>
          </div>
        ) : null}
        {status === "completed" && (result.content || result.tools.length) ? (
          <div className="playground-actions">
            {sent && (
              <button
                disabled={checking}
                onClick={() =>
                  setPinned({
                    request: sent,
                    answer: responseMessage,
                    elapsed: duration,
                    first: firstOutput,
                    id: requestID,
                    detail: record,
                  })
                }
              >
                {pinned ? "Replace pinned result" : "Pin for comparison"}
              </button>
            )}
            <button
              disabled={checking}
              onClick={() => {
                patch({
                  messages: [
                    ...(sent ?? body).messages,
                    responseMessage,
                    { role: "user", content: "" },
                  ],
                });
                settlementController.current?.abort();
                setDuration(null);
                setFirstOutput(null);
                setResult(emptyCompletion());
                setStatus("idle");
                setRequestID("");
                setRecord(null);
                setError("");
              }}
            >
              Continue conversation
            </button>
          </div>
        ) : null}
        {messages.length > 2 ? (
          <details className="history-preview">
            <summary>Conversation sent, {messages.length} messages</summary>
            <Conversation messages={messages} />
          </details>
        ) : null}
      </section>
    </div>
  );
}
