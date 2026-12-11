"use client";
import { useCallback, useEffect, useState } from "react";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { CloseIcon, ConfirmDialog, Empty, ErrorNote, PanelHeading } from "./ui";
import { WorkerJobs } from "./worker-jobs";

type Worker = {
  id: string;
  label: string;
  agent_role: string | null;
  created_at: string;
  last_seen_at: string | null;
  last_seen_addr: string;
  revoked_at: string | null;
  instructions: string;
  online: boolean;
  sessions: number;
};
type Access = {
  id: number;
  kind: "group" | "user" | "client";
  subject: string;
  worker: string | null;
  label: string | null;
  role: string | null;
  created_at: string;
};
type Person = { id: string; email: string; subject: string };
type Enrollment = { token: string; expires_at: string; label: string };

/** Kept in step with store.MaxWorkerInstructions. */
const maxInstructions = 20000;

const kindLabel = { group: "Group", user: "Person", client: "Service client" } as const;

/** Edge machines running an ant-worker, and who may drive them (docs/worker-link.md). */
/** canEdit is for Owners (enrolling, revoking, access); canInstruct for Admins too (what a worker is for). */
export function WorkersPanel({
  canEdit,
  canInstruct,
  generation,
}: {
  canEdit: boolean;
  canInstruct: boolean;
  generation: number;
}) {
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [access, setAccess] = useState<Access[]>([]);
  const [people, setPeople] = useState<Person[]>([]);
  const [openLabel, setOpenLabel] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [reload, setReload] = useState(0);
  const [adding, setAdding] = useState(false);
  const [granting, setGranting] = useState(false);
  const [enrollment, setEnrollment] = useState<Enrollment | null>(null);
  const [copied, setCopied] = useState("");
  const [revoking, setRevoking] = useState<Worker | null>(null);
  const [instructing, setInstructing] = useState<Worker | null>(null);
  const [removing, setRemoving] = useState<Access | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const [w, a, p, s] = await Promise.all([
        api<Worker[]>("/workers", { signal }),
        api<Access[]>("/worker-access", { signal }),
        api<Person[]>("/users", { signal }).catch(() => [] as Person[]),
        api<{ default_drive_label?: string }>("/settings", { signal }),
      ]);
      if (signal?.aborted) return;
      setWorkers(w);
      setAccess(a);
      setPeople(p);
      setOpenLabel(s.default_drive_label ?? "");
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

  // Workers come and go; look again while the page is open.
  useEffect(() => {
    const t = setInterval(() => setReload((n) => n + 1), 15000);
    return () => clearInterval(t);
  }, []);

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

  const labels = [...new Set(workers.filter((w) => !w.revoked_at).map((w) => w.label))].sort();
  const origin = typeof window === "undefined" ? "" : window.location.origin;
  const nameOf = (id: string | null) => {
    const w = workers.find((v) => v.id === id);
    return w ? `${w.label} (${w.id})` : (id ?? "");
  };
  const personOf = (id: string) => {
    const p = people.find((v) => v.id === id);
    return p ? p.email || p.subject : id;
  };

  return (
    <div className="split">
      <div className="split-main stack-panels">
        <section className="panel" aria-label="Workers">
          <PanelHeading
            title="Workers"
            description="Edge machines that run an ant-worker. A worker connects out to this gateway and stays; nothing connects in to it. Its model calls come back here too."
          >
            {canEdit && !adding ? (
              <button
                className="primary"
                onClick={() => {
                  setAdding(true);
                  setGranting(false);
                  setInstructing(null);
                }}
              >
                Add worker
              </button>
            ) : null}
          </PanelHeading>
          <ErrorNote error={error} />
          {enrollment ? (
            <div role="status" className="secret">
              <strong>Enrollment token for “{enrollment.label}”</strong>
              <p>
                Shown once, and valid until {formatDateTime(enrollment.expires_at)}. On the edge
                machine, run:
              </p>
              <div className="actions">
                <code>{`ant-worker enroll --server ${origin} --token ${enrollment.token}`}</code>
                <button
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(
                        `ant-worker enroll --server ${origin} --token ${enrollment.token}`,
                      );
                      setCopied("Copied");
                    } catch {
                      setCopied("Select the command above to copy it");
                    }
                  }}
                >
                  Copy command
                </button>
                <button className="quiet" onClick={() => setEnrollment(null)}>
                  I saved it
                </button>
                <span className="hint">{copied}</span>
              </div>
            </div>
          ) : null}
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th>Worker</th>
                  <th>Status</th>
                  <th>Last seen</th>
                  <th>
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {workers.map((w) => (
                  <tr key={w.id} className={w.revoked_at ? "revoked" : ""}>
                    <td>
                      <strong>{w.label}</strong>
                      <small className="mono">{w.id}</small>
                      {w.instructions ? (
                        <small title={w.instructions}>
                          {w.instructions.length > 80
                            ? w.instructions.slice(0, 80) + "…"
                            : w.instructions}
                        </small>
                      ) : null}
                    </td>
                    <td>
                      {w.revoked_at ? (
                        <span className="pill bad">Revoked</span>
                      ) : w.online ? (
                        <>
                          <span className="pill ok">Online</span>
                          <small>
                            {w.sessions} {w.sessions === 1 ? "session" : "sessions"}
                          </small>
                        </>
                      ) : (
                        <span className="pill mute">Offline</span>
                      )}
                    </td>
                    <td>
                      {w.last_seen_at ? formatDateTime(w.last_seen_at) : "Never"}
                      {w.last_seen_addr ? <small className="mono">{w.last_seen_addr}</small> : null}
                    </td>
                    <td>
                      {!w.revoked_at ? (
                        <div className="actions end">
                          <button
                            onClick={() => {
                              setInstructing(w);
                              setAdding(false);
                              setGranting(false);
                            }}
                          >
                            Instructions
                          </button>
                          {canEdit ? <button onClick={() => setRevoking(w)}>Revoke</button> : null}
                        </div>
                      ) : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {workers.length === 0 && !error ? (
            <Empty title="No workers yet.">
              <p>
                Add one to get a one-time enrollment token, then run the command it shows on the
                edge machine.
              </p>
            </Empty>
          ) : null}
        </section>

        <WorkerJobs
          canEdit={canInstruct}
          workerName={(id) => nameOf(id)}
          personName={personOf}
          generation={generation}
        />

        <section className="panel" aria-label="Who may drive which worker">
          <PanelHeading
            title="Who may drive which worker"
            description="Nobody can, until a grant says so. A grant names a person, an SSO group or a service client, and one worker or every worker under a label. Owners are not let in automatically."
          >
            {canEdit && !granting ? (
              <button
                className="primary"
                onClick={() => {
                  setGranting(true);
                  setAdding(false);
                  setInstructing(null);
                }}
              >
                Add access
              </button>
            ) : null}
          </PanelHeading>
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th>Who</th>
                  <th>May drive</th>
                  <th>Role</th>
                  <th>
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {access.map((a) => (
                  <tr key={a.id}>
                    <td>
                      <strong>{a.kind === "user" ? personOf(a.subject) : a.subject}</strong>
                      <small>{kindLabel[a.kind]}</small>
                    </td>
                    <td>
                      {a.worker ? (
                        nameOf(a.worker)
                      ) : (
                        <>
                          Every worker labelled <strong>{a.label}</strong>
                        </>
                      )}
                    </td>
                    <td>{a.role ?? <span className="hint">Their own</span>}</td>
                    <td>
                      <div className="actions end">
                        <button onClick={() => setRemoving(a)}>Remove</button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {access.length === 0 ? (
            <Empty title="No access granted.">
              <p>
                Until you grant some, no one can drive a worker
                {openLabel ? ` except those labelled ${openLabel}` : ""}.
              </p>
            </Empty>
          ) : null}
          <OpenLabel
            current={openLabel}
            labels={labels}
            canEdit={canEdit}
            busy={busy}
            onSave={(label) =>
              run(async () => {
                await api("/settings", {
                  method: "PUT",
                  body: JSON.stringify({ default_drive_label: label }),
                });
              })
            }
          />
        </section>
      </div>

      {adding ? (
        <aside className="panel side-panel" aria-labelledby="worker-form-title">
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              const d = new FormData(e.currentTarget);
              void run(async () => {
                const v = await api<Enrollment>("/workers/enrollments", {
                  method: "POST",
                  body: JSON.stringify({
                    label: String(d.get("label")).trim(),
                    ttl_hours: Number(d.get("ttl") || 24),
                  }),
                });
                setEnrollment(v);
                setCopied("");
                setAdding(false);
              });
            }}
          >
            <div className="side-head">
              <h2 id="worker-form-title">Add worker</h2>
              <button
                type="button"
                className="icon"
                aria-label="Close"
                onClick={() => setAdding(false)}
              >
                <CloseIcon />
              </button>
            </div>
            <label className="field">
              Label
              <input
                name="label"
                required
                pattern="[A-Za-z0-9._\-]{1,64}"
                title="letters, digits, dot, dash and underscore"
                autoComplete="off"
                spellCheck={false}
                placeholder="build"
                list="worker-labels"
              />
              <datalist id="worker-labels">
                {labels.map((l) => (
                  <option key={l} value={l} />
                ))}
              </datalist>
              <small>
                Groups machines: one grant can cover every worker with the same label, such as build
                or frontdesk.
              </small>
            </label>
            <label className="field">
              Token valid for (hours)
              <input name="ttl" type="number" min={1} max={720} defaultValue={24} />
              <small>The token works once. A day is plenty for installing.</small>
            </label>
            <div className="actions">
              <button className="primary" disabled={busy}>
                {busy ? "Creating…" : "Create token"}
              </button>
              <button type="button" onClick={() => setAdding(false)}>
                Cancel
              </button>
            </div>
          </form>
        </aside>
      ) : null}

      {granting ? (
        <GrantForm
          busy={busy}
          workers={workers.filter((w) => !w.revoked_at)}
          labels={labels}
          people={people}
          onCancel={() => setGranting(false)}
          onSave={(body) =>
            run(async () => {
              await api("/worker-access", { method: "POST", body: JSON.stringify(body) });
              setGranting(false);
            })
          }
        />
      ) : null}

      {instructing ? (
        <InstructionsForm
          key={instructing.id}
          worker={instructing}
          canEdit={canInstruct}
          busy={busy}
          onCancel={() => setInstructing(null)}
          onSave={(instructions) =>
            run(async () => {
              await api(`/workers/${instructing.id}/instructions`, {
                method: "PUT",
                body: JSON.stringify({ instructions }),
              });
              setInstructing(null);
            })
          }
        />
      ) : null}

      {revoking ? (
        <ConfirmDialog
          title={`Revoke worker ${revoking.label}?`}
          confirmLabel="Revoke worker"
          busy={busy}
          onCancel={() => setRevoking(null)}
          onConfirm={() =>
            run(async () => {
              await api(`/workers/${revoking.id}/revoke`, { method: "POST" });
              setRevoking(null);
            })
          }
        >
          <p>
            {revoking.id} is disconnected now and can never connect again. Its open sessions end. To
            put a machine back, enroll it as a new worker.
          </p>
        </ConfirmDialog>
      ) : null}

      {removing ? (
        <ConfirmDialog
          title="Remove this access?"
          confirmLabel="Remove access"
          busy={busy}
          onCancel={() => setRemoving(null)}
          onConfirm={() =>
            run(async () => {
              await api(`/worker-access/${removing.id}`, { method: "DELETE" });
              setRemoving(null);
            })
          }
        >
          <p>
            {removing.kind === "user" ? personOf(removing.subject) : removing.subject} can no longer
            drive {removing.worker ? nameOf(removing.worker) : `workers labelled ${removing.label}`}
            . Sessions they have open end within a few seconds.
          </p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}

function OpenLabel({
  current,
  labels,
  canEdit,
  busy,
  onSave,
}: {
  current: string;
  labels: string[];
  canEdit: boolean;
  busy: boolean;
  onSave: (label: string) => void;
}) {
  const [value, setValue] = useState(current);
  useEffect(() => setValue(current), [current]);
  return (
    <form
      className="inline-setting"
      onSubmit={(e) => {
        e.preventDefault();
        onSave(value.trim());
      }}
    >
      <label className="field">
        Label open to everyone
        <input
          value={value}
          list="open-labels"
          disabled={!canEdit}
          spellCheck={false}
          placeholder="none"
          pattern="[A-Za-z0-9._\-]{0,64}"
          onChange={(e) => setValue(e.target.value)}
        />
        <datalist id="open-labels">
          {labels.map((l) => (
            <option key={l} value={l} />
          ))}
        </datalist>
        <small>
          Anyone who is signed in may drive workers with this label, within their own role and the
          machine’s limits. Use it for a shared, locked-down machine, not for build servers. Empty
          means no one is let in without a grant.
        </small>
      </label>
      {canEdit ? (
        <div className="actions">
          <button disabled={busy || value.trim() === current}>Save</button>
        </div>
      ) : null}
    </form>
  );
}

function GrantForm({
  busy,
  workers,
  labels,
  people,
  onCancel,
  onSave,
}: {
  busy: boolean;
  workers: Worker[];
  labels: string[];
  people: Person[];
  onCancel: () => void;
  onSave: (body: Record<string, unknown>) => void;
}) {
  const [kind, setKind] = useState<Access["kind"]>("group");
  const [target, setTarget] = useState<"label" | "worker">("label");
  return (
    <aside className="panel side-panel" aria-labelledby="grant-form-title">
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault();
          const d = new FormData(e.currentTarget);
          const role = String(d.get("role") ?? "").trim();
          onSave({
            kind,
            subject: String(d.get("subject")).trim(),
            ...(target === "label"
              ? { label: String(d.get("label")).trim() }
              : { worker: String(d.get("worker")) }),
            ...(role ? { role } : {}),
          });
        }}
      >
        <div className="side-head">
          <h2 id="grant-form-title">Add access</h2>
          <button type="button" className="icon" aria-label="Close" onClick={onCancel}>
            <CloseIcon />
          </button>
        </div>
        <label className="field">
          Who
          <select value={kind} onChange={(e) => setKind(e.target.value as Access["kind"])}>
            <option value="group">An SSO group</option>
            <option value="user">A person</option>
            <option value="client">A service client</option>
          </select>
        </label>
        {kind === "user" ? (
          <label className="field">
            Person
            <select name="subject" required defaultValue="">
              <option value="" disabled>
                Choose…
              </option>
              {people.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.email || p.subject}
                </option>
              ))}
            </select>
            <small>Only people who have signed in appear here.</small>
          </label>
        ) : (
          <label className="field">
            {kind === "group" ? "Group name" : "Client id"}
            <input
              name="subject"
              required
              autoComplete="off"
              spellCheck={false}
              placeholder={kind === "group" ? "build-team" : "ci-bot"}
            />
            <small>
              {kind === "group"
                ? "As it appears in the SSO groups claim."
                : "The OAuth client (azp) of a service token."}
            </small>
          </label>
        )}
        <label className="field">
          May drive
          <select value={target} onChange={(e) => setTarget(e.target.value as "label" | "worker")}>
            <option value="label">Every worker with a label</option>
            <option value="worker">One worker</option>
          </select>
        </label>
        {target === "label" ? (
          <label className="field">
            Label
            <input
              name="label"
              required
              list="grant-labels"
              pattern="[A-Za-z0-9._\-]{1,64}"
              spellCheck={false}
              autoComplete="off"
            />
            <datalist id="grant-labels">
              {labels.map((l) => (
                <option key={l} value={l} />
              ))}
            </datalist>
          </label>
        ) : (
          <label className="field">
            Worker
            <select name="worker" required defaultValue="">
              <option value="" disabled>
                Choose…
              </option>
              {workers.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.label} ({w.id})
                </option>
              ))}
            </select>
          </label>
        )}
        <label className="field">
          Role to use there (optional)
          <input name="role" spellCheck={false} autoComplete="off" placeholder="their own roles" />
          <small>
            A role named here replaces the person’s own on these workers. Roles are not built yet,
            so leave it empty for now.
          </small>
        </label>
        <div className="actions">
          <button className="primary" disabled={busy}>
            {busy ? "Saving…" : "Grant access"}
          </button>
          <button type="button" onClick={onCancel}>
            Cancel
          </button>
        </div>
      </form>
    </aside>
  );
}

/** What one worker is for: the last layer of its sessions' instructions (docs/worker-codex.md, section 4). */
function InstructionsForm({
  worker,
  canEdit,
  busy,
  onCancel,
  onSave,
}: {
  worker: Worker;
  canEdit: boolean;
  busy: boolean;
  onCancel: () => void;
  onSave: (instructions: string) => void;
}) {
  // Taken once: the list reloads every few seconds and must not overwrite what is being typed.
  const [value, setValue] = useState(worker.instructions);
  return (
    <aside className="panel side-panel" aria-labelledby="instructions-form-title">
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault();
          onSave(value.trim());
        }}
      >
        <div className="side-head">
          <h2 id="instructions-form-title">Instructions for {worker.label}</h2>
          <button type="button" className="icon" aria-label="Close" onClick={onCancel}>
            <CloseIcon />
          </button>
        </div>
        <label className="field">
          What this worker is for
          <textarea
            rows={12}
            value={value}
            maxLength={maxInstructions}
            disabled={!canEdit}
            placeholder="This machine builds the mobile app. Projects are in /srv/build. Never touch /srv/release."
            onChange={(e) => setValue(e.target.value)}
          />
          <small>
            Codex reads this after the company’s, the person’s roles’ and the agent role’s
            instructions, on this worker only. It shapes what the agent does, not what it may do:
            the Drones Policy decides that. {value.length.toLocaleString()} of{" "}
            {maxInstructions.toLocaleString()} characters.
          </small>
        </label>
        {canEdit && worker.sessions > 0 ? (
          <p className="hint">
            Saving ends the {worker.sessions} open {worker.sessions === 1 ? "session" : "sessions"}{" "}
            on this worker; people open it again under the new instructions.
          </p>
        ) : null}
        <div className="actions">
          {canEdit ? (
            <button className="primary" disabled={busy || value.trim() === worker.instructions}>
              {busy ? "Saving…" : "Save instructions"}
            </button>
          ) : null}
          <button type="button" onClick={onCancel}>
            {canEdit ? "Cancel" : "Close"}
          </button>
        </div>
      </form>
    </aside>
  );
}
