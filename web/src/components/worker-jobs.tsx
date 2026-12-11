"use client";
import { useCallback, useEffect, useState } from "react";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { ConfirmDialog, Empty, ErrorNote, PanelHeading } from "./ui";

type Job = {
  id: string;
  name: string;
  worker_id: string;
  owner_id: string;
  trigger: "schedule" | "webhook";
  schedule: string;
  time_zone: string;
  enabled: boolean;
  next_run_at: string | null;
  created_at: string;
};

/**
 * Every worker job, whoever owns it (docs/worker-jobs.md). People make and run their own in ant-drones; an Admin
 * can pause or remove any here.
 */
export function WorkerJobs({
  canEdit,
  workerName,
  personName,
  generation,
}: {
  canEdit: boolean;
  workerName: (id: string) => string;
  personName: (id: string) => string;
  generation: number;
}) {
  const [jobs, setJobs] = useState<Job[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [reload, setReload] = useState(0);
  const [removing, setRemoving] = useState<Job | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const list = await api<Job[]>("/jobs", { signal });
      if (signal?.aborted) return;
      setJobs(list);
      setError("");
    } catch (e) {
      if (!signal?.aborted) setError(String(e));
    }
  }, []);
  useEffect(() => {
    const c = new AbortController();
    void load(c.signal);
    return () => c.abort();
  }, [load, generation, reload]);

  async function run(work: () => Promise<void>) {
    setBusy(true);
    try {
      await work();
      setError("");
      setReload((n) => n + 1);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="panel" aria-label="Jobs">
      <PanelHeading
        title="Jobs"
        description="Work that queen sends to a worker by itself, on a schedule or when another system calls, as the person who made it. People make and run their own jobs in Ant Code; a run never waits for an answer and may change anything in the worker's folder except deleting."
      />
      <ErrorNote error={error} />
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>Job</th>
              <th>Worker</th>
              <th>Owner</th>
              <th>Runs</th>
              <th>
                <span className="visually-hidden">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {jobs.map((j) => (
              <tr key={j.id}>
                <td>
                  <strong>{j.name}</strong>
                  <small className="mono">{j.id}</small>
                </td>
                <td>{workerName(j.worker_id)}</td>
                <td>{personName(j.owner_id)}</td>
                <td>
                  {!j.enabled ? (
                    <span className="pill mute">Paused</span>
                  ) : j.trigger === "webhook" ? (
                    "When called"
                  ) : (
                    <>
                      <span className="mono">{j.schedule}</span>
                      <small>
                        {j.time_zone}
                        {j.next_run_at ? ` · next ${formatDateTime(j.next_run_at)}` : ""}
                      </small>
                    </>
                  )}
                </td>
                <td>
                  {canEdit ? (
                    <div className="actions end">
                      {j.enabled ? (
                        <button
                          disabled={busy}
                          onClick={() =>
                            run(async () => {
                              await api(`/jobs/${j.id}/pause`, { method: "POST" });
                            })
                          }
                        >
                          Pause
                        </button>
                      ) : null}
                      <button disabled={busy} onClick={() => setRemoving(j)}>
                        Remove
                      </button>
                    </div>
                  ) : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {jobs.length === 0 && !error ? (
        <Empty title="No jobs yet.">
          <p>People who may drive a worker make jobs for it in Ant Code, on the Workers page.</p>
        </Empty>
      ) : null}
      {removing ? (
        <ConfirmDialog
          title={`Remove job ${removing.name}?`}
          confirmLabel="Remove job"
          busy={busy}
          onCancel={() => setRemoving(null)}
          onConfirm={() =>
            run(async () => {
              await api(`/jobs/${removing.id}`, { method: "DELETE" });
              setRemoving(null);
            })
          }
        >
          <p>
            Its runs stop and their records go with it. Its owner, {personName(removing.owner_id)},
            can make it again.
          </p>
        </ConfirmDialog>
      ) : null}
    </section>
  );
}
