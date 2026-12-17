"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, PanelHeading, StatusPill } from "./ui";

type Status = "pass" | "warning" | "blocker" | "unknown";
type Report = {
  schema_version: 1;
  observed_at: string;
  overall: "checks_passed" | "needs_review" | "blocked";
  counts: Record<Status, number>;
  inventory_truncated: boolean;
  checks: { group: string; subject: string; status: Status; evidence: string }[];
  models: {
    pool: string;
    model: string;
    eligible_replicas: number;
    eligible_nodes: number;
    surviving_replicas_after_node_loss: number;
    minimum_ready: number;
  }[];
};
const statuses: Record<Status, string> = {
  pass: "Pass",
  warning: "Warning",
  blocker: "Blocker",
  unknown: "Unknown",
};
const overallLabels = {
  checks_passed: "Automated checks passed",
  needs_review: "Needs review",
  blocked: "Blocked",
};
const acceptance = [
  "Workload and latency targets approved; real context sizes, concurrency and model behavior validated against benchmark evidence.",
  "Real Queen API smoke test completed with intended credentials, model aliases, streaming and access policies.",
  "Controlled node-loss, drain, service continuity and restoration exercise completed during an approved window.",
  "Hardware, thermal limits, monitoring, backups, rollback and recovery procedures reviewed.",
  "Production owner has reviewed the evidence, unresolved risks and deployment decision.",
];

function exportReport(report: Report, checked: boolean[]) {
  const payload = {
    report,
    exported_at: new Date().toISOString(),
    manual_acceptance: {
      verification: "operator_self_attestation_only",
      items: acceptance.map((item, i) => ({ item, attested: checked[i] ?? false })),
    },
  };
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(payload, null, 2) + "\n"], { type: "application/json" }),
  );
  const a = document.createElement("a");
  a.href = url;
  a.download = "queen-production-readiness.json";
  a.click();
  URL.revokeObjectURL(url);
}

export function ProductionReadinessPanel({ generation }: { generation: number }) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Production readiness">
      <PanelHeading
        title="Production readiness center"
        description="Review existing evidence without starting benchmarks, sending inference or changing infrastructure."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close readiness center" : "Open readiness center"}
        </button>
      </PanelHeading>
      {open && <ReadinessAssessment key={generation} />}
    </section>
  );
}

const statusTone: Record<Status, string> = {
  pass: "online",
  warning: "degraded",
  blocker: "offline",
  unknown: "pending",
};

function ReadinessAssessment() {
  const [request, setRequest] = useState(0);
  const [report, setReport] = useState<Report | null>(null);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState<Status | "all">("all");
  const [group, setGroup] = useState("all");
  const [checked, setChecked] = useState<boolean[]>([]);
  useEffect(() => {
    if (request === 0) return;
    const c = new AbortController();
    void api<Report>("/infrastructure/readiness", { signal: c.signal })
      .then((data) => {
        if (c.signal.aborted) return;
        if (
          data.schema_version !== 1 ||
          !Array.isArray(data.checks) ||
          !Array.isArray(data.models) ||
          !data.counts ||
          !overallLabels[data.overall]
        ) {
          throw new Error("Readiness report is unavailable or unsupported.");
        }
        setReport(data);
      })
      .catch(() => {
        if (!c.signal.aborted)
          setError("Readiness evidence unavailable. Refresh to retry; do not infer readiness.");
      });
    return () => c.abort();
  }, [request]);
  function assess() {
    setReport(null);
    setChecked([]);
    setError("");
    setGroup("all");
    setFilter("all");
    setRequest((v) => v + 1);
  }
  const loading = request > 0 && !report && !error;
  const groups = [...new Set(report?.checks.map((check) => check.group) ?? [])];
  const checks =
    report?.checks.filter(
      (check) =>
        (filter === "all" || check.status === filter) && (group === "all" || check.group === group),
    ) ?? [];
  return (
    <>
      <ErrorNote error={error} />
      <div className="settings-body fill">
        <div className="actions">
          <button type="button" className="primary" disabled={loading} onClick={assess}>
            {report ? "Refresh assessment" : "Run readiness assessment"}
          </button>
        </div>
        {loading && (
          <p role="status" className="hint">
            Collecting existing readiness evidence…
          </p>
        )}
        {report && (
          <>
            <h3>{overallLabels[report.overall]}</h3>
            <p className="hint">
              Assessment snapshot: {new Date(report.observed_at).toLocaleString()}. Evidence changes
              over time; refresh before any decision.
            </p>
            <p>
              <strong>Not production sign-off.</strong> Even when automated checks pass, this
              assessment does not exercise live traffic, validate actual workload SLOs or prove
              failover.
            </p>
            <p>
              {(Object.keys(statuses) as Status[])
                .map((status) => `${statuses[status]}: ${report.counts[status] ?? 0}`)
                .join(" · ")}
            </p>
            <div className="toolbar">
              <label className="field">
                Check group
                <select
                  aria-label="Readiness check group"
                  value={group}
                  onChange={(e) => setGroup(e.target.value)}
                >
                  <option value="all">All groups</option>
                  {groups.map((name) => (
                    <option key={name} value={name}>
                      {name}
                    </option>
                  ))}
                </select>
              </label>
              <label className="field">
                Status
                <select
                  aria-label="Readiness check status"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value as Status | "all")}
                >
                  <option value="all">All statuses</option>
                  {(Object.keys(statuses) as Status[]).map((status) => (
                    <option key={status} value={status}>
                      {statuses[status]}
                    </option>
                  ))}
                </select>
              </label>
              <button type="button" onClick={() => exportReport(report, checked)}>
                Export readiness report
              </button>
            </div>
            {!checks.length && <p className="hint">No checks match these filters.</p>}
          </>
        )}
      </div>
      {report && (
        <>
          {checks.length > 0 && (
            <div className="table-scroll">
              <table aria-label="Readiness checks">
                <thead>
                  <tr>
                    <th>Group / check</th>
                    <th>Status</th>
                    <th>Evidence</th>
                  </tr>
                </thead>
                <tbody>
                  {checks.map((check, i) => (
                    <tr key={i}>
                      <td>
                        {check.group} / {check.subject}
                      </td>
                      <td>
                        <StatusPill
                          state={statusTone[check.status] ?? "pending"}
                          label={statuses[check.status] ?? "Unknown"}
                        />
                      </td>
                      <td>{check.evidence}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <div className="settings-body fill">
            <h3>Exact model availability and node-loss estimate</h3>
            <ErrorNote
              error={
                report.inventory_truncated
                  ? "Model inventory is truncated; coverage is incomplete."
                  : ""
              }
            />
            {!report.models.length && <p className="hint">No current model evidence.</p>}
          </div>
          {report.models.length > 0 && (
            <div className="table-scroll">
              <table aria-label="Model failover evidence">
                <thead>
                  <tr>
                    <th>Pool / model</th>
                    <th>Eligible replicas</th>
                    <th>Eligible nodes</th>
                    <th>Replicas after largest node loss</th>
                    <th>Minimum ready</th>
                  </tr>
                </thead>
                <tbody>
                  {report.models.map((model) => (
                    <tr key={JSON.stringify([model.pool, model.model])}>
                      <td>
                        {model.pool} / {model.model}
                      </td>
                      <td>{model.eligible_replicas}</td>
                      <td>{model.eligible_nodes}</td>
                      <td>{model.surviving_replicas_after_node_loss}</td>
                      <td>{model.minimum_ready}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <div className="settings-body fill">
            <h3>Manual production acceptance checklist</h3>
            <p className="hint">
              Operator self-attestation only. These local checkboxes are not saved to Queen, reset
              on a new assessment, and cannot change the automated result. Export to retain your
              notes.
            </p>
            <p>
              {checked.filter(Boolean).length} of {acceptance.length} attested
            </p>
            {acceptance.map((item, i) => (
              <label key={item}>
                <input
                  type="checkbox"
                  checked={checked[i] ?? false}
                  onChange={(e) => {
                    const next = acceptance.map((_, j) =>
                      j === i ? e.target.checked : (checked[j] ?? false),
                    );
                    setChecked(next);
                  }}
                />{" "}
                {item}
              </label>
            ))}
          </div>
        </>
      )}
    </>
  );
}
