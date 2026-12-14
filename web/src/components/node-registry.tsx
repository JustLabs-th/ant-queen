"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";

type Hardware = "auto" | "gb10" | "nvidia";
type Draft = {
  id: string;
  host: string;
  port: number;
  user: string;
  kind: Hardware;
  cluster: string;
  fingerprint: string;
  revision: string;
};
type NodeRecord = Draft & { source: "config" | "registry" };
type Registry = { enabled: boolean; nodes: NodeRecord[] };
type Status = {
  id: string;
  status: string;
  error?: string;
  gpus: { name: string }[];
};
type Connection = {
  fingerprint: string;
  verified: boolean;
  kind?: Hardware;
  sample?: Status & { memory_total_mib: number | null; cpu_pct: number | null };
};

const endpoint = "/infrastructure/node-registry";
const freshDraft = (): Draft => ({
  id: "",
  host: "",
  port: 22,
  user: "queen-infra",
  kind: "auto",
  cluster: "",
  fingerprint: "",
  revision: "",
});
const kindLabel = (kind: Hardware) =>
  kind === "gb10" ? "GB10 / unified memory" : kind === "nvidia" ? "NVIDIA GPU" : "Auto detect";

export function NodeRegistryPanel({
  generation,
  owner,
  samples,
  onSetupNode,
}: {
  generation: number;
  owner: boolean;
  samples: Status[];
  onSetupNode?: (id: string) => void;
}) {
  const [registry, setRegistry] = useState<Registry | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [connection, setConnection] = useState<Connection | null>(null);
  const [confirmFingerprint, setConfirmFingerprint] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState("all");
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const data = await api<Registry>(endpoint, { signal: c.signal });
        if (!c.signal.aborted) {
          setRegistry(data);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) setError(String(e));
      }
      if (!c.signal.aborted) timer = setTimeout(refresh, 10000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, revision]);

  function edit(node?: NodeRecord) {
    // Omit the source marker from the strict request body.
    if (node) {
      const { source, ...fields } = node;
      if (source !== "registry") return;
      setDraft({ ...freshDraft(), ...fields });
    } else setDraft(freshDraft());
    setConnection(null);
    setConfirmFingerprint("");
    setActionError("");
    setNotice("");
  }

  function update(patch: Partial<Draft>) {
    setDraft((d) => (d ? { ...d, ...patch, fingerprint: "" } : d));
    setConnection(null);
    setConfirmFingerprint("");
    setActionError("");
  }

  async function test(verified: boolean) {
    if (!draft) return;
    setBusy(true);
    setActionError("");
    // Always begin with unauthenticated discovery. The independently obtained
    // fingerprint must match the displayed candidate before authentication.
    const fingerprint = verified ? confirmFingerprint.trim() : "";
    try {
      const result = await api<Connection>(endpoint + "/test", {
        method: "POST",
        body: JSON.stringify({ ...draft, fingerprint }),
      });
      setConnection(result);
      if (!verified) setConfirmFingerprint("");
      else setDraft({ ...draft, fingerprint: result.fingerprint });
    } catch (e) {
      setActionError(String(e));
      if (verified) setConnection((c) => (c ? { ...c, verified: false } : null));
      else setConnection(null);
    } finally {
      setBusy(false);
    }
  }

  async function save() {
    if (!draft || !connection?.verified) return;
    setBusy(true);
    setActionError("");
    try {
      const saved = await api<NodeRecord>(endpoint + "/" + encodeURIComponent(draft.id), {
        method: "PUT",
        body: JSON.stringify({
          ...draft,
          kind: connection.kind,
          fingerprint: connection.fingerprint,
        }),
      });
      setDraft(null);
      setConnection(null);
      setNotice(`${saved.id} saved. Live monitoring updates automatically.`);
      setRevision((n) => n + 1);
      onSetupNode?.(saved.id);
    } catch (e) {
      setActionError(String(e));
      // A failed revalidation invalidates the successful test.
      setConnection((c) => (c ? { ...c, verified: false } : null));
    } finally {
      setBusy(false);
    }
  }

  async function remove(node: NodeRecord) {
    if (
      !window.confirm(
        `Remove ${node.id} from monitoring? This will not stop its services or delete files on the host.`,
      )
    )
      return;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await api(endpoint + "/" + encodeURIComponent(node.id), {
        method: "DELETE",
        body: JSON.stringify({ revision: node.revision }),
      });
      setNotice(`${node.id} removed from monitoring.`);
      setRevision((n) => n + 1);
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
    }
  }

  const valid =
    !!draft &&
    /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(draft.id) &&
    draft.host.trim() !== "" &&
    Number.isInteger(draft.port) &&
    draft.port >= 1 &&
    draft.port <= 65535 &&
    /^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(draft.user) &&
    (!draft.cluster || /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(draft.cluster));

  const visible = registry?.nodes.filter((node) => {
    const status = samples.find((s) => s.id === node.id)?.status ?? "pending";
    return (
      (filter === "all" || status === filter) &&
      [node.id, node.host, node.cluster ?? "", kindLabel(node.kind)]
        .join(" ")
        .toLowerCase()
        .includes(search.toLowerCase())
    );
  });

  return (
    <section className="panel" aria-label="Node management">
      <h2>Compute nodes</h2>
      <p>Manage monitored Linux NVIDIA servers without restarting the infrastructure controller.</p>
      {error && (
        <p role="alert" className="error">
          Node inventory unavailable: {error}
        </p>
      )}
      {actionError && (
        <p role="alert" className="error">
          {actionError}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
      {!registry && !error && <p role="status">Loading node inventory…</p>}
      {registry && (
        <>
          {!registry.enabled && (
            <p>
              Node registry is disabled. Set the operator-owned node_registry_path and
              node_registry_cidrs to enable UI-managed nodes. Config-owned nodes remain read-only.
            </p>
          )}
          {owner && registry.enabled && !draft && (
            <button type="button" disabled={busy} onClick={() => edit()}>
              Add node
            </button>
          )}
          {draft && owner && registry.enabled && (
            <div>
              <h3>{draft.revision ? "Edit node" : "Add compute node"}</h3>
              <p>1. Connection details · 2. Verify host identity · 3. Test and save</p>
              <fieldset disabled={busy}>
                <legend>Connection details</legend>
                <label>
                  Node ID
                  <input
                    value={draft.id}
                    maxLength={64}
                    readOnly={!!draft.revision}
                    onChange={(e) => update({ id: e.target.value })}
                    placeholder="gpu-server-01"
                  />
                </label>{" "}
                <label>
                  IP address
                  <input
                    value={draft.host}
                    onChange={(e) => update({ host: e.target.value })}
                    placeholder="192.0.2.10"
                  />
                </label>{" "}
                <label>
                  SSH port
                  <input
                    type="number"
                    min={1}
                    max={65535}
                    value={draft.port || ""}
                    onChange={(e) => update({ port: Number(e.target.value) })}
                  />
                </label>{" "}
                <label>
                  SSH user
                  <input value={draft.user} onChange={(e) => update({ user: e.target.value })} />
                </label>{" "}
                <label>
                  Hardware type
                  <select
                    value={draft.kind}
                    onChange={(e) => update({ kind: e.target.value as Hardware })}
                  >
                    <option value="auto">Auto detect</option>
                    <option value="gb10">DGX Spark / GB10</option>
                    <option value="nvidia">NVIDIA discrete GPU</option>
                  </select>
                </label>{" "}
                <label>
                  Cluster (optional)
                  <input
                    value={draft.cluster ?? ""}
                    onChange={(e) => update({ cluster: e.target.value })}
                    placeholder="coding-lab"
                  />
                </label>
              </fieldset>
              <p>
                Use a literal allowed IP and a preconfigured dedicated SSH account. Private keys
                stay on the controller.
              </p>
              <button type="button" disabled={busy || !valid} onClick={() => void test(false)}>
                Discover host fingerprint
              </button>
              {connection && (
                <div>
                  <h4>Verify SSH host identity</h4>
                  <p>
                    Candidate (unverified): <code>{connection.fingerprint}</code>
                  </p>
                  <p>On the intended server or a trusted console, run:</p>
                  <pre>ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256</pre>
                  <label>
                    Paste the independently verified SHA256 fingerprint
                    <input
                      value={confirmFingerprint}
                      disabled={busy}
                      onChange={(e) => {
                        setConfirmFingerprint(e.target.value);
                        setConnection((c) => (c ? { ...c, verified: false } : null));
                      }}
                      placeholder="SHA256:…"
                    />
                  </label>{" "}
                  <button
                    type="button"
                    disabled={busy || confirmFingerprint.trim() !== connection.fingerprint}
                    onClick={() => void test(true)}
                  >
                    Test connection
                  </button>
                  {connection.verified && (
                    <div role="status">
                      <p>Connection verified · {kindLabel(connection.kind ?? "auto")}</p>
                      <p>GPU: {connection.sample?.gpus.map((g) => g.name).join(", ") || "—"}</p>
                      <p>
                        System memory:{" "}
                        {connection.sample?.memory_total_mib == null
                          ? "—"
                          : (connection.sample.memory_total_mib / 1024).toFixed(1) + " GiB"}
                      </p>
                    </div>
                  )}
                </div>
              )}
              <p>
                {busy
                  ? "Working… bounded SSH connection check in progress."
                  : "Save rechecks the pinned host and detected hardware."}
              </p>
              <button
                type="button"
                disabled={busy || !connection?.verified}
                onClick={() => void save()}
              >
                Save node
              </button>{" "}
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  setDraft(null);
                  setConnection(null);
                  setActionError("");
                }}
              >
                Cancel
              </button>
            </div>
          )}
          <p>
            {registry.nodes.length} nodes ·{" "}
            {
              registry.nodes.filter((n) =>
                samples.some((s) => s.id === n.id && s.status === "online"),
              ).length
            }{" "}
            online
          </p>
          <label>
            Search nodes{" "}
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="ID, address or cluster"
            />
          </label>{" "}
          <label>
            Status{" "}
            <select value={filter} onChange={(e) => setFilter(e.target.value)}>
              {["all", "online", "offline", "pending", "degraded", "stale"].map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          </label>
          {visible?.length ? (
            <table>
              <thead>
                <tr>
                  <th>Node</th>
                  <th>Hardware / cluster</th>
                  <th>Status</th>
                  <th>Source</th>
                  {owner && <th>Actions</th>}
                </tr>
              </thead>
              <tbody>
                {visible.map((node) => {
                  const status = samples.find((s) => s.id === node.id);
                  return (
                    <tr key={node.id}>
                      <td>
                        <strong>{node.id}</strong>
                        <br />
                        {node.host}:{node.port}
                      </td>
                      <td>
                        {kindLabel(node.kind)}
                        <br />
                        {node.cluster || "default"}
                        {status?.gpus.length ? (
                          <>
                            <br />
                            {status.gpus.map((g) => g.name).join(", ")}
                          </>
                        ) : null}
                      </td>
                      <td>
                        {status?.status ?? "pending"}
                        {status?.error && (
                          <>
                            <br />
                            <span className="error">{status.error}</span>
                          </>
                        )}
                      </td>
                      <td>{node.source === "config" ? "Config (read-only)" : "Registry"}</td>
                      {owner && (
                        <td>
                          {onSetupNode ? (
                            <button
                              type="button"
                              disabled={busy || !!draft || !!error}
                              onClick={() => onSetupNode(node.id)}
                            >
                              Use this node
                            </button>
                          ) : (
                            node.source === "registry" &&
                            registry.enabled && (
                              <>
                                <button
                                  type="button"
                                  disabled={busy || !!draft}
                                  onClick={() => edit(node)}
                                >
                                  Edit
                                </button>{" "}
                                <button
                                  type="button"
                                  disabled={busy || !!draft}
                                  onClick={() => void remove(node)}
                                >
                                  Remove
                                </button>
                              </>
                            )
                          )}
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          ) : (
            <p>No matching nodes.</p>
          )}
        </>
      )}
    </section>
  );
}
