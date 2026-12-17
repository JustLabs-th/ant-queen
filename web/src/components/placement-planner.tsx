"use client";

import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { api } from "@/lib/api";
import { DeploymentWizard, type PlacementDraft } from "./deployment-wizard";
import { ErrorNote, PanelHeading, StatusPill } from "./ui";

type Model = {
  alias?: string;
  model: string;
  context_window_tokens?: number;
  max_input_tokens?: number;
  max_output_tokens?: number;
  quantization?: string;
};
type Options = { models: Record<string, Model>; engines: { name: string }[] };
type Candidate = {
  node: string;
  device: string;
  memory_kind: string;
  node_state: string;
  telemetry_status: string;
  observed_at: string;
  engine_evidence: string;
  memory_status: string;
  placement_status: string;
  budget_mib?: number;
  remaining_mib?: number;
  max_concurrency?: number;
  max_context_tokens?: number;
};
type Report = {
  schema_version: number;
  draft: PlacementDraft;
  evaluated_at: string;
  inventory_observed_at: string;
  inventory_available: boolean;
  inventory_truncated: boolean;
  model: Model;
  workload_status: string;
  estimate: {
    context_tokens: number;
    kv_bytes_per_token: number;
    weights_mib: number;
    runtime_mib: number;
    kv_mib: number;
    required_mib: number;
  };
  candidates: Candidate[];
  top?: Candidate;
  warnings: string[];
};
const memory = (value?: number) =>
  value == null ? "—" : value.toLocaleString() + " MiB (" + (value / 1024).toFixed(2) + " GiB)";
const number = (value?: number) => value?.toLocaleString() ?? "—";
const fitLabels: Record<string, string> = {
  fit: "Memory estimate fits",
  insufficient: "Insufficient memory",
  unknown: "Unknown memory",
};
const placementLabels: Record<string, string> = {
  estimated_fit: "Estimated fit",
  review: "Review required",
  blocked: "Blocked",
};

export function PlacementPlannerPanel({
  generation,
  owner,
}: {
  generation: number;
  owner: boolean;
}) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Model placement planner">
      <PanelHeading
        title="Model placement planner"
        description="Estimate memory and compare single-device placements without loading or deploying a model."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close placement planner" : "Open placement planner"}
        </button>
      </PanelHeading>
      {open && <Planner key={generation} owner={owner} />}
    </section>
  );
}

function Planner({ owner }: { owner: boolean }) {
  const [options, setOptions] = useState<Options | null>(null);
  const [reload, setReload] = useState(0);
  const [alias, setAlias] = useState("");
  const [mode, setMode] = useState("attention");
  const [busy, setBusy] = useState(false);
  const [wizardBusy, setWizardBusy] = useState(false);
  const [error, setError] = useState("");
  const [report, setReport] = useState<Report | null>(null);

  useEffect(() => {
    const c = new AbortController();
    setOptions(null);
    setAlias("");
    setReport(null);
    setError("");
    void api<Options>("/infrastructure/placement-options", { signal: c.signal })
      .then((value) => {
        if (c.signal.aborted) return;
        if (!value.models || !Array.isArray(value.engines))
          throw new Error("Planning options unavailable.");
        setOptions(value);
      })
      .catch((err) => {
        if (!c.signal.aborted) setError(String(err));
      });
    return () => c.abort();
  }, [reload]);

  async function calculate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || wizardBusy) return;
    const fields = new FormData(event.currentTarget);
    const n = (name: string) => Number(fields.get(name) ?? 0);
    const draft: PlacementDraft = {
      alias,
      model: alias ? "" : String(fields.get("model") ?? "").trim(),
      declared_context_tokens: alias ? 0 : n("declared_context_tokens"),
      engine: String(fields.get("engine") ?? ""),
      prompt_tokens: n("prompt_tokens"),
      output_tokens: n("output_tokens"),
      concurrency: n("concurrency"),
      weights_mib: n("weights_mib"),
      runtime_mib: n("runtime_mib"),
      reserve_percent: n("reserve_percent"),
      kv_mode: mode,
      layers: mode === "attention" ? n("layers") : 0,
      kv_heads: mode === "attention" ? n("kv_heads") : 0,
      head_dimension: mode === "attention" ? n("head_dimension") : 0,
      kv_element_bytes: mode === "attention" ? n("kv_element_bytes") : 0,
      kv_bytes_per_token: mode === "manual" ? n("kv_bytes_per_token") : 0,
    };
    setReport(null);
    setError("");
    setBusy(true);
    try {
      const result = await api<Report>("/infrastructure/placement-plan", {
        method: "POST",
        body: JSON.stringify(draft),
      });
      if (
        result.schema_version !== 1 ||
        !Array.isArray(result.candidates) ||
        !Array.isArray(result.warnings) ||
        !result.estimate ||
        !result.draft
      ) {
        throw new Error("Unsupported placement report.");
      }
      setReport(result);
    } catch (err) {
      setError(String(err));
    } finally {
      setBusy(false);
    }
  }

  const selected = options?.models[alias];
  function field(label: string, name: string, min: number, max: number, initial?: number) {
    return (
      <label className="field">
        {label}
        <input
          aria-label={label}
          name={name}
          type="number"
          min={min}
          max={max}
          step={1}
          required
          defaultValue={initial}
        />
      </label>
    );
  }

  return (
    <>
      <ErrorNote error={error} />
      <div className="settings-body fill">
        <div className="actions">
          <button
            type="button"
            disabled={busy || wizardBusy}
            onClick={() => setReload((v) => v + 1)}
          >
            Refresh catalog
          </button>
        </div>
        {options && (
          <form
            className="stack"
            onSubmit={calculate}
            onChange={() => {
              setReport(null);
              setError("");
            }}
          >
            <fieldset className="stack" disabled={busy || wizardBusy}>
              <legend>Model and workload</legend>
              <div className="form-pair">
                <label className="field">
                  Catalog alias
                  <select
                    aria-label="Catalog alias"
                    value={alias}
                    onChange={(e) => setAlias(e.target.value)}
                  >
                    <option value="">Manual model</option>
                    {Object.keys(options.models)
                      .sort()
                      .map((name) => (
                        <option key={name} value={name}>
                          {name}
                        </option>
                      ))}
                  </select>
                </label>
                <label className="field">
                  Target engine
                  <select aria-label="Target engine" name="engine" required defaultValue="">
                    <option value="" disabled>
                      Choose an engine
                    </option>
                    {options.engines.map((e) => (
                      <option key={e.name} value={e.name}>
                        {e.name}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
              {selected ? (
                <p className="hint">
                  {selected.model} · Declared context: {number(selected.context_window_tokens)}{" "}
                  tokens · Quantization: {selected.quantization || "Unspecified"} · Input/output
                  limits: {number(selected.max_input_tokens)} / {number(selected.max_output_tokens)}
                </p>
              ) : (
                <div className="form-pair">
                  <label className="field">
                    Model label
                    <input aria-label="Model label" name="model" required maxLength={512} />
                  </label>
                  {field(
                    "Declared context (0 = unknown)",
                    "declared_context_tokens",
                    0,
                    11000000,
                    0,
                  )}
                </div>
              )}
              <div className="form-pair">
                {field("Prompt tokens", "prompt_tokens", 1, 10000000, 8192)}
                {field("Output tokens", "output_tokens", 1, 1000000, 1024)}
                {field("Concurrent sequences", "concurrency", 1, 1024, 1)}
                {field("Reserve (% of total memory)", "reserve_percent", 5, 90, 15)}
                {field("Resident weights (MiB)", "weights_mib", 1, 16777216)}
                {field("Runtime overhead (MiB)", "runtime_mib", 1, 16777216)}
              </div>
              <p className="hint">
                Enter resident memory, not download size. Overhead includes engine workspace,
                temporary buffers and fragmentation. Reserve is additional headroom.
              </p>
            </fieldset>
            <fieldset className="stack" disabled={busy || wizardBusy}>
              <legend>KV cache assumptions</legend>
              <label className="field">
                KV calculation
                <select
                  aria-label="KV calculation"
                  value={mode}
                  onChange={(e) => setMode(e.target.value)}
                >
                  <option value="attention">Conventional attention geometry</option>
                  <option value="manual">Manual bytes per token</option>
                </select>
              </label>
              <div className="form-pair" key={mode}>
                {mode === "attention" ? (
                  <>
                    {field("Attention layers", "layers", 1, 1024)}
                    {field("KV heads", "kv_heads", 1, 1024)}
                    {field("Head dimension", "head_dimension", 1, 4096)}
                    <label className="field">
                      Bytes per KV element
                      <select
                        name="kv_element_bytes"
                        aria-label="Bytes per KV element"
                        required
                        defaultValue=""
                      >
                        <option value="" disabled>
                          Choose KV precision
                        </option>
                        <option value="1">1 byte</option>
                        <option value="2">2 bytes</option>
                        <option value="4">4 bytes</option>
                      </select>
                    </label>
                  </>
                ) : (
                  field("KV bytes per token", "kv_bytes_per_token", 1, 67108864)
                )}
              </div>
              <p className="hint">
                Conventional KV = 2 × layers × KV heads × head dimension × bytes per element. Use
                measured manual bytes/token for MLA, hybrid, SSM or other nonstandard caches. Weight
                quantization does not determine KV precision.
              </p>
            </fieldset>
            <div className="actions">
              <button className="primary" type="submit" disabled={busy || wizardBusy}>
                {busy ? "Calculating…" : "Calculate placement plan"}
              </button>
            </div>
          </form>
        )}
      </div>
      {report && (
        <>
          <PlacementResult report={report} />
          <div className="settings-body fill">
            <DeploymentWizard
              owner={owner}
              draft={report.draft}
              candidates={report.candidates}
              inventoryAvailable={report.inventory_available}
              inventoryTruncated={report.inventory_truncated}
              workloadStatus={report.workload_status}
              onBusyChange={setWizardBusy}
            />
          </div>
        </>
      )}
    </>
  );
}

const fitTone: Record<string, string> = {
  fit: "online",
  insufficient: "offline",
  unknown: "pending",
};

function PlacementResult({ report }: { report: Report }) {
  const e = report.estimate;
  function download() {
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(report, null, 2)], { type: "application/json" }),
    );
    const a = document.createElement("a");
    a.href = url;
    a.download = "queen-placement-plan.json";
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  const estimate: [string, ReactNode][] = [
    ["Required memory per additional replica", memory(e.required_mib)],
    [
      "Weights / runtime / KV cache",
      `${memory(e.weights_mib)} / ${memory(e.runtime_mib)} / ${memory(e.kv_mib)}`,
    ],
    [
      "Context per sequence / KV bytes per token",
      `${number(e.context_tokens)} tokens / ${number(e.kv_bytes_per_token)} bytes`,
    ],
    ["Declared workload limits", report.workload_status.replaceAll("_", " ")],
  ];
  return (
    <section aria-label="Placement report">
      <div className="settings-body fill">
        <h3>Placement estimate · {report.model.alias || report.model.model}</h3>
        <p className="hint">
          Calculated {new Date(report.evaluated_at).toLocaleString()} · Snapshot only; recalculate
          before making decisions.
        </p>
      </div>
      <div className="table-scroll">
        <table aria-label="Placement estimate">
          <tbody>
            {estimate.map(([label, value]) => (
              <tr key={label}>
                <td>{label}</td>
                <td>
                  <strong>{value}</strong>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="settings-body fill">
        {!report.inventory_available && (
          <p role="status" className="notice">
            Controller inventory unavailable — memory calculation only.
          </p>
        )}
        {report.inventory_truncated && (
          <p role="status" className="notice">
            Inventory incomplete.
          </p>
        )}
        {report.inventory_available && (
          <p className="hint">
            Inventory snapshot: {new Date(report.inventory_observed_at).toLocaleString()}
          </p>
        )}
        <p>
          {report.top ? (
            <>
              Top memory-fit estimate:{" "}
              <strong>
                {report.top.node} · {report.top.device}
              </strong>
            </>
          ) : (
            "No top memory-fit candidate; review assumptions and node evidence."
          )}
        </p>
      </div>
      <div className="table-scroll">
        <table aria-label="Placement candidates">
          <thead>
            <tr>
              <th>Node / device</th>
              <th>Memory budget</th>
              <th>Remaining after replica</th>
              <th>Memory-only limits</th>
              <th>Engine / node evidence</th>
              <th>Assessment</th>
            </tr>
          </thead>
          <tbody>
            {report.candidates.map((c) => (
              <tr key={c.node + "/" + c.device}>
                <td>
                  <strong>{c.node}</strong>
                  <small>{c.device}</small>
                  <small>
                    {c.memory_kind === "unified_host"
                      ? "Host unified memory proxy"
                      : c.memory_kind === "discrete_gpu"
                        ? "Individual GPU VRAM"
                        : "Unknown hardware"}
                  </small>
                </td>
                <td>{memory(c.budget_mib)}</td>
                <td>{memory(c.remaining_mib)}</td>
                <td>
                  {number(c.max_concurrency)} sequences at draft context
                  <small>{number(c.max_context_tokens)} tokens at draft concurrency</small>
                </td>
                <td>
                  Engine: {c.engine_evidence}
                  <small>
                    Node: {c.node_state.replaceAll("_", " ")} · {c.telemetry_status}
                  </small>
                  <small>
                    Observed:{" "}
                    {c.observed_at.startsWith("0001")
                      ? "—"
                      : new Date(c.observed_at).toLocaleString()}
                  </small>
                </td>
                <td>
                  <StatusPill
                    state={fitTone[c.memory_status] ?? "pending"}
                    label={fitLabels[c.memory_status] || c.memory_status}
                  />
                  <small>{placementLabels[c.placement_status] || c.placement_status}</small>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="settings-body fill">
        <p className="hint">
          Limits are theoretical memory bounds, not throughput, scheduler settings, or
          engine-supported limits. GPU observation numbers are not CUDA device IDs.
        </p>
        <ul>
          {report.warnings.map((warning) => (
            <li key={warning}>{warning}</li>
          ))}
        </ul>
        <div className="actions">
          <button type="button" onClick={download}>
            Export plan JSON
          </button>
        </div>
      </div>
    </section>
  );
}
