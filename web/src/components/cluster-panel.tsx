"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, Empty, ErrorNote, PanelHeading, StatusPill, sentence } from "./ui";

type ClusterNode = {
  id: string;
  cluster: string;
  state: "available" | "draining" | "drained" | "monitoring";
  replicas: string[];
  pools: string[];
  in_flight: number;
  ready: number;
  available: number;
  idle_observed: boolean;
};
type Topology = { enabled: boolean; min_ready_replicas: number; nodes: ClusterNode[] };

export function ClusterPanel({ generation, owner }: { generation: number; owner: boolean }) {
  const [topology, setTopology] = useState<Topology | null>(null);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [confirmation, setConfirmation] = useState<{
    node: ClusterNode;
    action: "cordon" | "uncordon";
  } | null>(null);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const value = await api<Topology>("/infrastructure/topology", { signal: c.signal });
        if (!c.signal.aborted) {
          if (!Array.isArray(value?.nodes)) throw new Error("Invalid cluster topology response");
          setTopology(value);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setTopology(null);
          setError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 5000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);

  async function act(node: ClusterNode, action: "cordon" | "uncordon") {
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await api(`/infrastructure/nodes/${encodeURIComponent(node.id)}/${action}`, {
        method: "POST",
      });
      setNotice(action === "cordon" ? `Node ${node.id} cordoned.` : `Node ${node.id} uncordoned.`);
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
      setRefresh((v) => v + 1);
    }
  }

  return (
    <section className="panel" aria-label="Cluster topology">
      <PanelHeading
        title="Cluster topology and maintenance"
        description="Check replica availability and drain nodes before maintenance."
      />
      <ErrorNote error={error} />
      <ErrorNote error={actionError} />
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      {!topology && !error && <p role="status">Loading cluster topology...</p>}
      {topology && (
        <div className="settings-body">
          <p>
            {topology.enabled
              ? `Cordon requires at least ${topology.min_ready_replicas} available matching replicas outside the target node.`
              : "Node maintenance is not enabled."}
          </p>
          <p>
            Drain protects Queen admissions only. Verify all engine and unmanaged workloads before
            servicing a host. Uncordon does not restart or resume replicas.
          </p>
          {topology.nodes.length === 0 && <Empty title="No compute nodes in topology" />}
          {Array.from(new Set(topology.nodes.map((n) => n.cluster))).map((cluster) => (
            <div key={cluster}>
              <h3>{cluster}</h3>
              {topology.nodes
                .filter((n) => n.cluster === cluster)
                .map((node) => (
                  <div key={node.id}>
                    <p>
                      <strong>{node.id}</strong> ·{" "}
                      <StatusPill
                        state={
                          node.state === "available"
                            ? "online"
                            : node.state === "draining"
                              ? "running"
                              : node.state
                        }
                        label={sentence(node.state)}
                      />{" "}
                      · {node.ready} ready / {node.available} accepting · {node.in_flight} in flight
                    </p>
                    <p>
                      Replicas: {node.replicas.join(", ") || "None managed"} · Pools:{" "}
                      {node.pools.join(", ") || "None"}
                    </p>
                    {node.state !== "available" && node.state !== "monitoring" && (
                      <p>
                        {node.idle_observed
                          ? "Managed engines observed idle; verify before servicing."
                          : "Engine idle not confirmed."}
                      </p>
                    )}
                    {owner &&
                      topology.enabled &&
                      node.state !== "monitoring" &&
                      (node.state === "available" ? (
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setConfirmation({ node, action: "cordon" })}
                        >
                          Cordon and drain
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled={busy || node.state === "draining"}
                          onClick={() => setConfirmation({ node, action: "uncordon" })}
                        >
                          Uncordon
                        </button>
                      ))}
                  </div>
                ))}
            </div>
          ))}
        </div>
      )}
      {confirmation && (
        <ConfirmDialog
          title={`${confirmation.action === "cordon" ? "Cordon and drain" : "Uncordon"} ${confirmation.node.id}?`}
          confirmLabel={confirmation.action === "cordon" ? "Cordon and drain" : "Uncordon"}
          onCancel={() => setConfirmation(null)}
          onConfirm={() => {
            setConfirmation(null);
            void act(confirmation.node, confirmation.action);
          }}
        >
          <p>
            {confirmation.action === "cordon"
              ? "Existing requests continue. New requests need alternate capacity."
              : "Resume or start each replica when it is ready to accept requests again."}
          </p>
        </ConfirmDialog>
      )}
    </section>
  );
}
