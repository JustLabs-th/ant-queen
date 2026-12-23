"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import {
  asSentence,
  duration,
  isFinished,
  operationLabel,
  operationTone,
  type ServiceOperation,
} from "@/lib/service-operations";
import { PageLink } from "./page-link";
import { ConfirmDialog, Empty, ErrorNote, PanelHeading, StatusPill, sentence } from "./ui";

/** Where a command is now and what it proved. */
export function OperationState({ operation, now }: { operation: ServiceOperation; now: number }) {
  const { report } = operation;
  return (
    <>
      <StatusPill state={operationTone(operation.state)} label={operationLabel(operation.state)} />{" "}
      <span className="hint">
        {isFinished(operation) ? "took" : "for"} {duration(operation, now)}
      </span>
      {operation.message && <small>{asSentence(operation.message)}</small>}
      {report && (
        <small>
          {report.unit} · process {report.pid || "none"} ·{" "}
          {report.gpus.join(", ") || "no GPU shown"}
        </small>
      )}
    </>
  );
}

type View = {
  service_operations?: ServiceOperation[];
  journal_persistent?: boolean;
  journal_error?: string;
};

/** Every start, stop and restart Queen sent, so that one can be followed after leaving its page. */
export function ServiceOperationsPanel({
  generation,
  owner,
}: {
  generation: number;
  owner: boolean;
}) {
  const [view, setView] = useState<View | null>(null);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [closing, setClosing] = useState<ServiceOperation | null>(null);
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const next = await api<View>("/infrastructure/operations", { signal: c.signal });
        if (c.signal.aborted) return;
        setView(next);
        setError("");
      } catch (e) {
        if (c.signal.aborted) return;
        setError(String(e));
      }
      timer = setTimeout(poll, 3000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);

  async function settle(operation: ServiceOperation, action: "recheck" | "close") {
    setBusy(true);
    setActionError("");
    try {
      await api(`/infrastructure/operations/${encodeURIComponent(operation.id)}/${action}`, {
        method: "POST",
      });
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
      setClosing(null);
      setRefresh((n) => n + 1);
    }
  }

  const operations = view?.service_operations;
  const now = Date.now();
  return (
    <section className="panel" aria-label="Service commands">
      <PanelHeading
        title="Service commands"
        description="Starts, stops and restarts Queen sent to machines. Queen never repeats one by itself."
      />
      <ErrorNote error={error ? `Service commands unavailable: ${error}` : ""} />
      <ErrorNote error={actionError} />
      <ErrorNote error={view?.journal_error ? `Not saved: ${view.journal_error}` : ""} />
      {operations?.length ? (
        <table className="machine-table">
          <thead>
            <tr>
              <th scope="col">Command</th>
              <th scope="col">Machine</th>
              <th scope="col">Progress</th>
              <th scope="col">Sent</th>
              <th scope="col">Action</th>
            </tr>
          </thead>
          <tbody>
            {operations.map((o) => (
              <tr key={o.id}>
                <td>
                  <strong>
                    {sentence(o.action)} {o.replica}
                  </strong>
                  <small>
                    Pool {o.pool} · from {o.source}
                  </small>
                </td>
                <td data-label="Machine">
                  <PageLink to={{ section: "nodes", node: o.node, tab: null }}>{o.node}</PageLink>
                </td>
                <td data-label="Progress">
                  <OperationState operation={o} now={now} />
                </td>
                <td data-label="Sent">{new Date(o.created_at).toLocaleString()}</td>
                <td>
                  {owner && o.state === "unknown" && (
                    <div className="actions">
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void settle(o, "recheck")}
                      >
                        Recheck status
                      </button>
                      <button type="button" disabled={busy} onClick={() => setClosing(o)}>
                        I checked the machine
                      </button>
                    </div>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        <Empty title={operations ? "No commands yet" : error ? "Not available" : "Loading…"}>
          {operations ? "A start, stop or restart appears here as soon as it is accepted." : ""}
        </Empty>
      )}
      {view?.journal_persistent === false && !!operations?.length && (
        <p className="hint panel-note">
          Kept in memory only: a controller restart forgets this list. Set operation_journal_path in
          the controller configuration to keep it.
        </p>
      )}
      {closing && (
        <ConfirmDialog
          title={`Settle the ${closing.action} of ${closing.replica}?`}
          confirmLabel="I checked the machine"
          busy={busy}
          onCancel={() => setClosing(null)}
          onConfirm={() => void settle(closing, "close")}
        >
          <p>
            Only do this after looking at the service on {closing.node}. Queen then accepts new
            commands for it. Nothing is sent to the machine, and requests stay off.
          </p>
        </ConfirmDialog>
      )}
    </section>
  );
}
