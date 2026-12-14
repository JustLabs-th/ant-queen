"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";

type GPU = {
  name: string;
  utilization_pct: number | null;
  temperature_c: number | null;
  power_w: number | null;
  memory_total_mib: number | null;
  memory_used_mib: number | null;
};
type NodeSample = {
  id: string;
  kind: "gb10" | "nvidia";
  status: string;
  observed_at: string;
  cpu_pct: number | null;
  memory_total_mib: number | null;
  memory_used_mib: number | null;
  gpus: GPU[];
  engine?: {
    status: string;
    running_requests: number | null;
    waiting_requests: number | null;
    kv_cache_ratio: number | null;
    generated_tokens_total: number | null;
  };
};
type Snapshot = { enabled: boolean; nodes: NodeSample[] };
const number = (value: number | null, unit = "") =>
  value == null ? "—" : value.toLocaleString(undefined, { maximumFractionDigits: 1 }) + unit;
const memory = (used: number | null, total: number | null) =>
  used == null || total == null ? "—" : number(used / 1024) + " / " + number(total / 1024, " GiB");

export function InfrastructurePanel({ generation }: { generation: number }) {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const data = await api<Snapshot>("/infrastructure/nodes", { signal: c.signal });
        if (!c.signal.aborted) {
          setSnapshot(data);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setSnapshot(null);
          setError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(refresh, 5000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation]);

  if (error)
    return (
      <p role="alert" className="error">
        {error}
      </p>
    );
  if (!snapshot) return <p role="status">Connecting to infrastructure collector…</p>;
  if (!snapshot.enabled)
    return (
      <section className="panel">
        <h2>Infrastructure collector is not configured</h2>
        <p>See docs/infrastructure.md to connect the optional monitoring service.</p>
      </section>
    );
  return (
    <div className="stack-panels">
      <section className="panel" aria-label="Fleet summary">
        <h2>Fleet summary</h2>
        <p>
          {snapshot.nodes.filter((node) => node.status === "online").length} of{" "}
          {snapshot.nodes.length} nodes online · Read-only monitoring
        </p>
      </section>
      {snapshot.nodes.map((node) => (
        <section className="panel" key={node.id}>
          <h2>{node.id}</h2>
          <p>
            {node.kind === "gb10" ? "GB10 / unified memory" : "NVIDIA / discrete GPU"} ·{" "}
            <strong>{node.status}</strong>
            {node.status !== "pending" && " · " + new Date(node.observed_at).toLocaleString()}
          </p>
          <p>
            CPU: {number(node.cpu_pct, "%")} ·{" "}
            {node.kind === "gb10" ? "Unified memory" : "System RAM"}:{" "}
            {memory(node.memory_used_mib, node.memory_total_mib)}
          </p>
          {node.gpus.length === 0 ? (
            <p>No GPU readings available.</p>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>GPU</th>
                  <th>Utilization</th>
                  <th>Temperature</th>
                  <th>Power</th>
                  {node.kind === "nvidia" && <th>VRAM (used / total)</th>}
                </tr>
              </thead>
              <tbody>
                {node.gpus.map((gpu, i) => (
                  <tr key={i}>
                    <td>{gpu.name}</td>
                    <td>{number(gpu.utilization_pct, "%")}</td>
                    <td>{number(gpu.temperature_c, " °C")}</td>
                    <td>{number(gpu.power_w, " W")}</td>
                    {node.kind === "nvidia" && (
                      <td>{memory(gpu.memory_used_mib, gpu.memory_total_mib)}</td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {node.engine && (
            <>
              <h3>vLLM — {node.engine.status}</h3>
              <p>
                Running: {number(node.engine.running_requests)} · Waiting:{" "}
                {number(node.engine.waiting_requests)} · KV cache:{" "}
                {number(
                  node.engine.kv_cache_ratio == null ? null : node.engine.kv_cache_ratio * 100,
                  "%",
                )}{" "}
                · Generated tokens: {number(node.engine.generated_tokens_total)}
              </p>
            </>
          )}
        </section>
      ))}
    </div>
  );
}
