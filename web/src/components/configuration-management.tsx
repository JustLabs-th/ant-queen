"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

type PoolPolicy = {
  strategy: "weighted_least_inflight" | "adaptive" | "cache_aware";
  max_in_flight: number;
  max_waiting_requests: number;
  max_kv_cache_ratio: number;
};
type ReplicaTuning = { weight: number; max_in_flight: number };
type Snapshot = {
  schema_version: 1;
  pools: Record<string, PoolPolicy>;
  replicas: Record<string, ReplicaTuning>;
};
type Version = { revision: string; created_at: string; action: string; restored_from?: string };
type View = {
  editable: boolean;
  revision: string;
  configuration: Snapshot;
  replicas: { id: string; node: string; pool: string; engine: string }[];
  history: Version[];
  blocked?: string;
};
type Preview = {
  revision: string;
  review: string;
  changes: { kind: string; id: string; field: string; before: string; after: string }[];
  warnings: string[];
};
type EditMode = "edit" | "import" | "rollback";
const endpoint = "/infrastructure/configuration";
const maxBytes = 64 * 1024;

const isSnapshot = (s: Snapshot | undefined): s is Snapshot =>
  s?.schema_version === 1 &&
  !!s.pools &&
  typeof s.pools === "object" &&
  !Array.isArray(s.pools) &&
  !!s.replicas &&
  typeof s.replicas === "object" &&
  !Array.isArray(s.replicas);

function downloadSnapshot(snapshot: Snapshot) {
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(snapshot, null, 2) + "\n"], { type: "application/json" }),
  );
  const a = document.createElement("a");
  a.href = url;
  a.download = "queen-infrastructure-settings.json";
  a.click();
  URL.revokeObjectURL(url);
}

export function ConfigurationManagementPanel({
  generation,
  owner,
  onChange,
}: {
  generation: number;
  owner: boolean;
  onChange: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel" aria-label="Infrastructure configuration">
      <PanelHeading
        title="Infrastructure configuration"
        description="Review and version safe live admission settings. Operator-managed origins, credentials, deployment membership and executable definitions remain read-only."
      >
        <button type="button" onClick={() => setOpen((v) => !v)}>
          {open ? "Close configuration manager" : "Open configuration manager"}
        </button>
      </PanelHeading>
      {open && <ConfigurationEditor generation={generation} owner={owner} onChange={onChange} />}
    </section>
  );
}

function ConfigurationEditor({
  generation,
  owner,
  onChange,
}: {
  generation: number;
  owner: boolean;
  onChange: () => void;
}) {
  const [view, setView] = useState<View | null>(null);
  const [mode, setMode] = useState<EditMode | null>(null);
  const [base, setBase] = useState("");
  const [draft, setDraft] = useState<Snapshot | null>(null);
  const [raw, setRaw] = useState("");
  const [target, setTarget] = useState("");
  const [review, setReview] = useState<{ preview: Preview; snapshot: unknown } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [loadError, setLoadError] = useState("");
  const [notice, setNotice] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [confirmation, setConfirmation] = useState<{
    title: string;
    label: string;
    description: string;
  } | null>(null);
  useEffect(() => {
    const c = new AbortController();
    async function load() {
      try {
        const v = await api<View>(endpoint, { signal: c.signal });
        if (!isSnapshot(v.configuration) || !Array.isArray(v.replicas) || !Array.isArray(v.history))
          throw new Error("Invalid configuration inventory");
        if (!c.signal.aborted) {
          setView(v);
          setLoadError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setView(null);
          setLoadError(String(e));
        }
      }
    }
    void load();
    return () => c.abort();
  }, [generation, refresh]);

  const stale = !view || base !== view.revision;
  function begin(next: "edit" | "import") {
    if (!owner || !view?.editable || busy) return;
    setMode(next);
    setBase(view.revision);
    setDraft(view.configuration);
    setRaw("");
    setTarget("");
    setReview(null);
    setError("");
    setNotice("");
  }
  function cancel() {
    setMode(null);
    setDraft(null);
    setRaw("");
    setReview(null);
    setError("");
  }
  function updatePool(id: string, patch: Partial<PoolPolicy>) {
    setDraft((d) => d && { ...d, pools: { ...d.pools, [id]: { ...d.pools[id], ...patch } } });
    setReview(null);
  }
  function updateReplica(id: string, patch: Partial<ReplicaTuning>) {
    setDraft(
      (d) => d && { ...d, replicas: { ...d.replicas, [id]: { ...d.replicas[id], ...patch } } },
    );
    setReview(null);
  }

  async function selectVersion(revision: string) {
    if (!owner || !view?.editable || busy || revision === view.revision) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const candidate = await api<Snapshot>(endpoint + "/versions/" + encodeURIComponent(revision));
      if (!isSnapshot(candidate)) throw new Error("Invalid historical configuration");
      setBase(view.revision);
      setMode("rollback");
      setTarget(revision);
      setDraft(candidate);
      setReview(null);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function validate() {
    if (!owner || !mode || stale || busy) return;
    setBusy(true);
    setError("");
    setReview(null);
    try {
      if (mode === "import" && new TextEncoder().encode(raw).length > maxBytes)
        throw new Error("Configuration JSON exceeds 64 KiB");
      const snapshot: unknown = mode === "import" ? JSON.parse(raw) : draft;
      const preview = await api<Preview>(endpoint + "/preview", {
        method: "POST",
        body: JSON.stringify({ revision: base, configuration: snapshot }),
      });
      if (
        preview.revision !== base ||
        !/^[a-f0-9]{64}$/.test(preview.review) ||
        !Array.isArray(preview.changes) ||
        !Array.isArray(preview.warnings)
      )
        throw new Error("Invalid configuration preview");
      setReview({ preview, snapshot });
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  const canApply =
    !!owner &&
    !!mode &&
    !!review &&
    !stale &&
    !busy &&
    !view?.blocked &&
    !!review.preview.changes.length;
  function requestApply() {
    if (!canApply) return;
    setConfirmation(
      mode === "rollback"
        ? {
            title: "Restore this revision?",
            label: "Restore revision",
            description:
              "Restore the reviewed admission settings as a new revision? Existing requests will continue; only future routing is affected.",
          }
        : {
            title: "Apply reviewed configuration?",
            label: "Apply configuration",
            description:
              "Apply the reviewed admission settings now? Existing requests will continue; only future routing is affected.",
          },
    );
  }
  async function apply() {
    if (!canApply || !review) return;
    const rollback = mode === "rollback";
    setBusy(true);
    setError("");
    try {
      await api(rollback ? endpoint + "/rollback" : endpoint, {
        method: rollback ? "POST" : "PUT",
        body: JSON.stringify(
          rollback
            ? { revision: base, target_revision: target, review: review.preview.review }
            : { revision: base, configuration: review.snapshot, review: review.preview.review },
        ),
      });
      cancel();
      setNotice(
        rollback ? "Rollback saved as a new revision." : "Configuration applied and versioned.",
      );
      setRefresh((n) => n + 1);
      onChange();
    } catch (e) {
      setError(String(e));
      setReview(null);
      setRefresh((n) => n + 1);
    } finally {
      setBusy(false);
    }
  }

  const displayNumber = (n: number) => (Number.isFinite(n) ? n : "");
  const readNumber = (value: string) => (value.trim() === "" ? NaN : Number(value));
  return (
    <>
      <ErrorNote error={loadError ? `Configuration unavailable: ${loadError}` : ""} />
      <ErrorNote error={error} />
      <div className="settings-body fill">
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        <div className="actions">
          <button type="button" disabled={busy} onClick={() => setRefresh((n) => n + 1)}>
            Refresh configuration
          </button>
        </div>
        {!view && !loadError && (
          <p role="status" className="hint">
            Loading configuration…
          </p>
        )}
        {view && (
          <>
            <p>
              {view.editable ? (
                <>
                  Versioned configuration · revision{" "}
                  <code className="mono">{view.revision.slice(0, 12)}</code>
                </>
              ) : (
                "Versioned configuration is disabled. Set operator-owned configuration_management_path to enable."
              )}
            </p>
            {view.blocked && (
              <p role="status" className="notice">
                Configuration changes blocked: {view.blocked}
              </p>
            )}
            <p className="hint">
              {Object.keys(view.configuration.pools).length} pools · {view.replicas.length} replica
              definitions
            </p>
            <div className="actions">
              <button
                type="button"
                disabled={busy}
                onClick={() => downloadSnapshot(view.configuration)}
              >
                Export current JSON
              </button>
              {owner && view.editable && !mode && (
                <>
                  <button type="button" disabled={busy} onClick={() => begin("edit")}>
                    Edit admission settings
                  </button>
                  <button type="button" disabled={busy} onClick={() => begin("import")}>
                    Import settings JSON
                  </button>
                </>
              )}
            </div>
          </>
        )}
      </div>
      {view && !mode && (
        <div className="table-scroll">
          <table>
            <caption>Effective replica settings</caption>
            <thead>
              <tr>
                <th>Replica</th>
                <th>Node / pool / engine</th>
                <th>Weight</th>
                <th>Max in-flight</th>
              </tr>
            </thead>
            <tbody>
              {view.replicas.map((r) => (
                <tr key={r.id}>
                  <td>{r.id}</td>
                  <td>
                    {r.node} / {r.pool} / {r.engine}
                  </td>
                  <td>{view.configuration.replicas[r.id]?.weight ?? "—"}</td>
                  <td>{view.configuration.replicas[r.id]?.max_in_flight || "Unlimited"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {view && (
        <>
          <div className="settings-body fill">
            <h3>Version history</h3>
            {!view.history.length && <p className="hint">No version journal enabled.</p>}
          </div>
          {view.history.length > 0 && (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>Revision</th>
                    <th>Saved</th>
                    <th>Change</th>
                    {owner && (
                      <th>
                        <span className="visually-hidden">Action</span>
                      </th>
                    )}
                  </tr>
                </thead>
                <tbody>
                  {view.history.map((v) => (
                    <tr key={v.revision}>
                      <td>
                        <code className="mono">{v.revision.slice(0, 12)}</code>
                        {v.revision === view.revision && " (current)"}
                      </td>
                      <td>{new Date(v.created_at).toLocaleString()}</td>
                      <td>
                        {v.action}
                        {v.restored_from && " · " + v.restored_from.slice(0, 12)}
                      </td>
                      {owner && (
                        <td>
                          {view.editable && v.revision !== view.revision && (
                            <div className="actions end">
                              <button
                                type="button"
                                disabled={busy || !!mode}
                                onClick={() => void selectVersion(v.revision)}
                              >
                                Review rollback to {v.revision.slice(0, 8)}
                              </button>
                            </div>
                          )}
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
      {owner && mode && (
        <section className="settings-body fill" aria-label="Configuration draft">
          <h3>
            {mode === "rollback"
              ? "Review historical revision " + target.slice(0, 12)
              : mode === "import"
                ? "Import configuration draft"
                : "Edit live admission settings"}
          </h3>
          <p className="hint">
            Base revision: <code className="mono">{base.slice(0, 12)}</code>. No changes saved until
            explicit confirmation.
          </p>
          <ErrorNote
            error={
              stale
                ? "Configuration changed or unavailable. Cancel and reopen the draft before applying."
                : ""
            }
          />
          {mode === "edit" && draft && (
            <fieldset className="stack" disabled={busy || stale}>
              <legend>Pool routing policies</legend>
              {Object.entries(draft.pools)
                .sort(([a], [b]) => a.localeCompare(b))
                .map(([id, p]) => (
                  <div key={id} className="stack">
                    <h4>{id}</h4>
                    <div className="form-pair">
                      <label className="field">
                        {id} strategy
                        <select
                          value={p.strategy}
                          onChange={(e) =>
                            updatePool(id, { strategy: e.target.value as PoolPolicy["strategy"] })
                          }
                        >
                          <option value="weighted_least_inflight">Weighted least in-flight</option>
                          <option value="adaptive">Adaptive</option>
                          <option value="cache_aware">Cache-aware adaptive</option>
                        </select>
                      </label>
                      <label className="field">
                        {id} max pool in-flight
                        <input
                          type="number"
                          min={0}
                          max={640000}
                          value={displayNumber(p.max_in_flight)}
                          onChange={(e) =>
                            updatePool(id, { max_in_flight: readNumber(e.target.value) })
                          }
                        />
                      </label>
                      <label className="field">
                        {id} max waiting requests
                        <input
                          type="number"
                          min={0}
                          max={10000}
                          value={displayNumber(p.max_waiting_requests)}
                          onChange={(e) =>
                            updatePool(id, { max_waiting_requests: readNumber(e.target.value) })
                          }
                        />
                      </label>
                      <label className="field">
                        {id} max KV cache ratio (0–1)
                        <input
                          type="number"
                          min={0}
                          max={1}
                          step="any"
                          value={displayNumber(p.max_kv_cache_ratio)}
                          onChange={(e) =>
                            updatePool(id, { max_kv_cache_ratio: readNumber(e.target.value) })
                          }
                        />
                      </label>
                    </div>
                  </div>
                ))}
              <h4>Replica tuning</h4>
              {Object.entries(draft.replicas)
                .sort(([a], [b]) => a.localeCompare(b))
                .map(([id, r]) => (
                  <div key={id} className="form-pair">
                    <label className="field">
                      {id} weight
                      <input
                        type="number"
                        min={1}
                        max={100}
                        value={displayNumber(r.weight)}
                        onChange={(e) => updateReplica(id, { weight: readNumber(e.target.value) })}
                      />
                    </label>
                    <label className="field">
                      {id} max replica in-flight
                      <input
                        type="number"
                        min={0}
                        max={10000}
                        value={displayNumber(r.max_in_flight)}
                        onChange={(e) =>
                          updateReplica(id, { max_in_flight: readNumber(e.target.value) })
                        }
                      />
                    </label>
                  </div>
                ))}
              <p className="hint">
                Zero disables a limit. A queue or KV gate requires fresh observed gauges.
              </p>
            </fieldset>
          )}
          {mode === "import" && (
            <>
              <label className="field">
                Choose settings JSON file
                <input
                  type="file"
                  accept=".json,application/json"
                  disabled={busy || stale}
                  onChange={async (e) => {
                    const file = e.target.files?.[0];
                    if (!file) return;
                    setReview(null);
                    setError("");
                    if (file.size > maxBytes) {
                      setError("Configuration JSON exceeds 64 KiB");
                      return;
                    }
                    setBusy(true);
                    try {
                      setRaw(await file.text());
                    } catch (err) {
                      setError(String(err));
                    } finally {
                      setBusy(false);
                    }
                  }}
                />
              </label>
              <div className="field">
                <label htmlFor="queen-configuration-json">Configuration JSON</label>
                <textarea
                  id="queen-configuration-json"
                  aria-label="Configuration JSON"
                  rows={12}
                  disabled={busy || stale}
                  value={raw}
                  onChange={(e) => {
                    setRaw(e.target.value);
                    setReview(null);
                  }}
                  placeholder="Paste a complete exported version 1 snapshot"
                />
              </div>
              <p className="hint">
                Import replaces only admission settings, and must include every existing pool and
                replica. No node, credential or executable fields are accepted.
              </p>
            </>
          )}
          {mode === "rollback" && draft && (
            <pre className="mono">{JSON.stringify(draft, null, 2)}</pre>
          )}
          <div className="actions">
            <button type="button" disabled={busy || stale} onClick={() => void validate()}>
              Validate and preview diff
            </button>
            <button type="button" disabled={busy} onClick={cancel}>
              Cancel draft
            </button>
          </div>
          {review && (
            <div role="status" className="stack">
              <h4>Validated configuration diff</h4>
              {review.preview.changes.length === 0 && <p className="hint">No changes to apply.</p>}
              <div className="table-scroll">
                <table>
                  <thead>
                    <tr>
                      <th>Target</th>
                      <th>Setting</th>
                      <th>Before</th>
                      <th>After</th>
                    </tr>
                  </thead>
                  <tbody>
                    {review.preview.changes.map((c) => (
                      <tr key={c.kind + "/" + c.id + "/" + c.field}>
                        <td>
                          {c.kind} {c.id}
                        </td>
                        <td>{c.field}</td>
                        <td>{c.before}</td>
                        <td>{c.after}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {review.preview.warnings.map((warning) => (
                <p key={warning} className="hint">
                  {warning}
                </p>
              ))}
              <div className="actions">
                <button
                  type="button"
                  className="primary"
                  disabled={busy || stale || !!view?.blocked || !review.preview.changes.length}
                  onClick={requestApply}
                >
                  {mode === "rollback" ? "Confirm rollback" : "Apply reviewed configuration"}
                </button>
              </div>
            </div>
          )}
        </section>
      )}
      {confirmation && (
        <ConfirmDialog
          title={confirmation.title}
          confirmLabel={confirmation.label}
          busy={busy}
          onCancel={() => setConfirmation(null)}
          onConfirm={() => {
            setConfirmation(null);
            void apply();
          }}
        >
          <p>{confirmation.description}</p>
        </ConfirmDialog>
      )}
    </>
  );
}
