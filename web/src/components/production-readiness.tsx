"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { verdict, type Status } from "@/lib/readiness";
import { PageActions } from "./page-actions";
import { ErrorNote, PanelHeading, StatusPill } from "./ui";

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
// Worst first, so what needs action is at the top of each group.
const hints: Record<Status, string> = {
  blocker: "Must be fixed",
  warning: "Worth a look",
  unknown: "Could not be told",
  pass: "Fine",
};
const severity: Status[] = ["blocker", "warning", "unknown", "pass"];
const statusTone: Record<Status, string> = {
  pass: "online",
  warning: "degraded",
  blocker: "offline",
  unknown: "pending",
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

/** Production readiness: reads the evidence Queen already has and says what is left before going live. */
export function ProductionReadinessPanel({ generation }: { generation: number }) {
  return <ReadinessAssessment key={generation} />;
}

function ReadinessAssessment() {
  const [request, setRequest] = useState(1);
  const [report, setReport] = useState<Report | null>(null);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState<Status | null>(null);
  const [checked, setChecked] = useState<boolean[]>([]);
  useEffect(() => {
    const c = new AbortController();
    void api<Report>("/infrastructure/readiness", { signal: c.signal })
      .then((data) => {
        if (c.signal.aborted) return;
        if (
          data.schema_version !== 1 ||
          !Array.isArray(data.checks) ||
          !Array.isArray(data.models) ||
          !data.counts ||
          !verdict(data)
        ) {
          throw new Error("Readiness report is unavailable or unsupported.");
        }
        setReport(data);
      })
      .catch(() => {
        if (!c.signal.aborted)
          setError("Readiness evidence unavailable. Check again to retry; do not infer readiness.");
      });
    return () => c.abort();
  }, [request]);
  function recheck() {
    setReport(null);
    setChecked([]);
    setError("");
    setFilter(null);
    setRequest((v) => v + 1);
  }
  const loading = !report && !error;
  const shown = report?.checks.filter((check) => !filter || check.status === filter) ?? [];
  const groups = [...new Set(shown.map((check) => check.group))];
  const result = report ? verdict(report) : null;
  return (
    <div className="stack-panels" role="region" aria-label="Production readiness">
      <PageActions>
        {report && (
          <button type="button" onClick={() => exportReport(report, checked)}>
            Export report
          </button>
        )}
        <button type="button" className="primary" disabled={loading} onClick={recheck}>
          Check again
        </button>
      </PageActions>
      <ErrorNote error={error} />
      {loading && (
        <p role="status" className="hint">
          Reading the evidence Queen already has…
        </p>
      )}
      {report && result && (
        <>
          <section className="panel verdict" data-tone={result.tone} aria-label="Result">
            <div className="verdict-body">
              <h2>{result.title}</h2>
              <p>{result.detail}</p>
              <p className="hint">
                Read at {new Date(report.observed_at).toLocaleString()}. This only reads existing
                evidence: it sends no traffic, runs no benchmark and changes nothing. It is not a
                production sign-off.
              </p>
            </div>
            <div className="metric-picker tiles" role="group" aria-label="Show checks by result">
              {severity.map((status) => (
                <button
                  type="button"
                  className="stat"
                  key={status}
                  aria-pressed={filter === status}
                  onClick={() => setFilter(filter === status ? null : status)}
                >
                  <span className="stat-label">{statuses[status]}</span>
                  <strong>{report.counts[status] ?? 0}</strong>
                  <small>
                    {filter === status ? "Showing only these; click to clear" : hints[status]}
                  </small>
                </button>
              ))}
            </div>
          </section>

          <section className="panel" aria-label="Checks">
            <PanelHeading
              title="Checks"
              description="Each line is one thing Queen looked at, with what it found. The worst come first."
            />
            {shown.length === 0 && (
              <div className="settings-body fill">
                <p className="hint">No checks match this filter.</p>
              </div>
            )}
            {groups.map((name) => (
              <div className="check-group" key={name}>
                <h3>{name}</h3>
                <ul className="check-list" aria-label={`${name} checks`}>
                  {shown
                    .filter((check) => check.group === name)
                    .sort((a, b) => severity.indexOf(a.status) - severity.indexOf(b.status))
                    .map((check, i) => (
                      <li key={i}>
                        <StatusPill
                          state={statusTone[check.status] ?? "pending"}
                          label={statuses[check.status] ?? "Unknown"}
                        />
                        <div>
                          <strong>{check.subject}</strong>
                          <p>{check.evidence}</p>
                        </div>
                      </li>
                    ))}
                </ul>
              </div>
            ))}
          </section>

          <section className="panel" aria-label="If a machine is lost">
            <PanelHeading
              title="If a machine is lost"
              description="For each model: how many replicas can serve it now, and how many would be left after losing the machine that holds the most."
            />
            <ErrorNote
              error={
                report.inventory_truncated
                  ? "Model inventory is truncated; coverage is incomplete."
                  : ""
              }
            />
            {report.models.length === 0 ? (
              <div className="settings-body fill">
                <p className="hint">No current model evidence.</p>
              </div>
            ) : (
              <div className="table-scroll">
                <table aria-label="Model failover evidence">
                  <thead>
                    <tr>
                      <th>Pool / model</th>
                      <th>Replicas ready</th>
                      <th>On machines</th>
                      <th>Left after losing one machine</th>
                      <th>Needed</th>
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
          </section>

          <section className="panel" aria-label="Before going live">
            <PanelHeading
              title="Before going live"
              description="Queen cannot check these for you. Tick each one when you have done it; the ticks are not saved, so export the report to keep them."
            >
              <span className="hint">
                {checked.filter(Boolean).length} of {acceptance.length} done
              </span>
            </PanelHeading>
            <div className="settings-body fill">
              <progress
                className="meter"
                max={acceptance.length}
                value={checked.filter(Boolean).length}
                aria-label="Manual checks done"
              />
              {acceptance.map((item, i) => (
                <label className="checkbox" key={item}>
                  <input
                    type="checkbox"
                    checked={checked[i] ?? false}
                    onChange={(e) =>
                      setChecked(
                        acceptance.map((_, j) =>
                          j === i ? e.target.checked : (checked[j] ?? false),
                        ),
                      )
                    }
                  />
                  {item}
                </label>
              ))}
            </div>
          </section>
        </>
      )}
    </div>
  );
}
