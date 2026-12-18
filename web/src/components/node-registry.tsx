"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { Empty, ErrorNote, PanelHeading, StatusPill } from "./ui";
import {
  NodeEditor,
  RemoveNodeDialog,
  kindLabel,
  nodeEndpoint,
  type NodeRecord,
  type Registry,
} from "./node-editor";

type Status = {
  id: string;
  status: string;
  error?: string;
  gpus: { name: string }[];
};

/** The registered nodes, refreshed every ten seconds and again whenever `revision` changes. */
export function useNodeRegistry(generation: number, revision: number) {
  const [registry, setRegistry] = useState<Registry | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const data = await api<Registry>(nodeEndpoint, { signal: c.signal });
        if (!c.signal.aborted) {
          if (typeof data?.enabled !== "boolean" || !Array.isArray(data.nodes)) {
            throw new Error("Invalid node inventory response");
          }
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
  return { registry, error };
}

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
  const [editing, setEditing] = useState<NodeRecord | "new" | null>(null);
  const [removing, setRemoving] = useState<NodeRecord | null>(null);
  const [notice, setNotice] = useState("");
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState("all");
  const [revision, setRevision] = useState(0);
  const { registry, error } = useNodeRegistry(generation, revision);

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
      <PanelHeading
        title="Compute nodes"
        description="Manage monitored Linux NVIDIA servers without restarting the infrastructure controller."
      >
        {owner && registry?.enabled ? (
          <button
            type="button"
            className="primary"
            disabled={!!error}
            onClick={() => {
              setNotice("");
              setEditing("new");
            }}
          >
            Add node
          </button>
        ) : null}
      </PanelHeading>
      <ErrorNote error={error ? `Node inventory unavailable: ${error}` : ""} />
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      {!registry && !error && (
        <p role="status" className="hint">
          Loading node inventory…
        </p>
      )}
      {registry && (
        <>
          {!registry.enabled && (
            <div className="settings-body fill">
              <p className="hint">
                Node registry is disabled. Set the operator-owned node_registry_path and
                node_registry_cidrs to enable UI-managed nodes. Config-owned nodes remain read-only.
              </p>
            </div>
          )}
          {editing && owner && registry.enabled && (
            <NodeEditor
              node={editing === "new" ? undefined : editing}
              onClose={() => setEditing(null)}
              onSaved={(saved) => {
                setEditing(null);
                setNotice(`${saved.id} saved. Live monitoring updates automatically.`);
                setRevision((n) => n + 1);
                onSetupNode?.(saved.id);
              }}
            />
          )}
          <div className="settings-body fill">
            <p className="hint">
              {registry.nodes.length} nodes ·{" "}
              {
                registry.nodes.filter((n) =>
                  samples.some((s) => s.id === n.id && s.status === "online"),
                ).length
              }{" "}
              online
            </p>
            <div className="toolbar">
              <label className="field">
                Search nodes
                <input
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder="ID, address or cluster"
                />
              </label>
              <label className="field">
                Status
                <select value={filter} onChange={(e) => setFilter(e.target.value)}>
                  {["all", "online", "offline", "pending", "degraded", "stale"].map((s) => (
                    <option key={s} value={s}>
                      {s}
                    </option>
                  ))}
                </select>
              </label>
            </div>
          </div>
          {visible?.length ? (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>Node</th>
                    <th>Hardware / cluster</th>
                    <th>Status</th>
                    <th>Source</th>
                    {owner && (
                      <th>
                        <span className="visually-hidden">Actions</span>
                      </th>
                    )}
                  </tr>
                </thead>
                <tbody>
                  {visible.map((node) => {
                    const status = samples.find((s) => s.id === node.id);
                    return (
                      <tr key={node.id}>
                        <td>
                          <strong>{node.id}</strong>
                          <small className="mono">
                            {node.host}:{node.port}
                          </small>
                        </td>
                        <td>
                          {kindLabel(node.kind)}
                          <small>{node.cluster || "default"}</small>
                          {status?.gpus.length ? (
                            <small>{status.gpus.map((g) => g.name).join(", ")}</small>
                          ) : null}
                        </td>
                        <td>
                          <StatusPill state={status?.status ?? "pending"} />
                          {status?.error && <small className="hint">{status.error}</small>}
                        </td>
                        <td>{node.source === "config" ? "Config (read-only)" : "Registry"}</td>
                        {owner && (
                          <td>
                            {onSetupNode ? (
                              <div className="actions end">
                                <button
                                  type="button"
                                  disabled={!!editing || !!error}
                                  onClick={() => onSetupNode(node.id)}
                                >
                                  Use this node
                                </button>
                              </div>
                            ) : (
                              node.source === "registry" &&
                              registry.enabled && (
                                <div className="actions end">
                                  <button
                                    type="button"
                                    disabled={!!editing || !!error}
                                    onClick={() => {
                                      setNotice("");
                                      setEditing(node);
                                    }}
                                  >
                                    Edit
                                  </button>
                                  <button
                                    type="button"
                                    className="danger"
                                    disabled={!!editing || !!error}
                                    onClick={() => setRemoving(node)}
                                  >
                                    Remove
                                  </button>
                                </div>
                              )
                            )}
                          </td>
                        )}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <Empty title="No matching nodes" />
          )}
        </>
      )}
      {removing ? (
        <RemoveNodeDialog
          node={removing}
          onClose={() => setRemoving(null)}
          onRemoved={(removed) => {
            setRemoving(null);
            setNotice(`${removed.id} removed from monitoring.`);
            setRevision((n) => n + 1);
          }}
        />
      ) : null}
    </section>
  );
}
