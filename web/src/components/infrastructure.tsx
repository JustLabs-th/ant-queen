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
type Capabilities = {
  health: boolean;
  discovery: boolean;
  metrics: boolean;
  idle_metrics: boolean;
  kv_cache: boolean;
  generated_tokens: boolean;
};
type EngineMetrics = {
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  generated_tokens_total: number | null;
};
type EngineDescriptor = { name: string; protocol: string; metric_contract: boolean };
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
    type?: string;
    capabilities?: Capabilities;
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

export function InfrastructurePanel({ generation, owner }: { generation: number; owner: boolean }) {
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
          {snapshot.nodes.length} nodes online · GPU monitoring
        </p>
      </section>
      <ReplicaPanel generation={generation} owner={owner} />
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
              <h3>
                {node.engine.type ?? "vllm"} — {node.engine.status}
              </h3>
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

type Replica = {
  id: string;
  node: string;
  pool: string;
  engine?: string;
  capabilities?: Capabilities;
  metrics?: EngineMetrics;
  state: string;
  ready: boolean;
  models: string[];
  observed_at: string;
  in_flight: number;
  can_start: boolean;
  can_stop: boolean;
  error?: string;
};
type ReplicaAction = "resume" | "drain" | "start" | "stop";

function ReplicaPanel({ generation, owner }: { generation: number; owner: boolean }) {
  const [replicas, setReplicas] = useState<Replica[]>([]);
  const [registry, setRegistry] = useState<EngineDescriptor[]>([]);
  useEffect(() => {
    const c = new AbortController();
    void api<EngineDescriptor[]>("/infrastructure/engines", { signal: c.signal })
      .then((data) => {
        if (!c.signal.aborted) setRegistry(data);
      })
      .catch(() => {
        if (!c.signal.aborted) setRegistry([]);
      });
    return () => c.abort();
  }, [generation]);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const data = await api<Replica[]>("/infrastructure/replicas", { signal: c.signal });
        if (!c.signal.aborted) {
          setReplicas(data);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setReplicas([]);
          setError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 3000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, refresh]);

  async function act(replica: Replica, action: ReplicaAction) {
    if (
      (action === "stop" || action === "drain") &&
      !window.confirm(
        `${action === "stop" ? "Stop" : "Drain"} ${replica.id}? This may reduce pool capacity.`,
      )
    ) {
      return;
    }
    setBusy(true);
    setActionError("");
    try {
      await api(`/infrastructure/replicas/${encodeURIComponent(replica.id)}/${action}`, {
        method: "POST",
      });
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
      setRefresh((v) => v + 1);
    }
  }

  return (
    <section className="panel" aria-label="Model replicas">
      <h2>Model replicas</h2>
      {registry.length > 0 && (
        <p>
          Engine adapters:{" "}
          {registry
            .map((e) => e.name + (e.metric_contract ? "" : " (health and discovery only)"))
            .join(" · ")}
        </p>
      )}
      <p>
        Discovered model IDs are matched exactly. Draining blocks new requests without interrupting
        active streams.
      </p>
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
      {actionError && (
        <p role="alert" className="error">
          {actionError}
        </p>
      )}
      {!error && replicas.length === 0 && (
        <p>No replica pools configured. Existing providers are unaffected.</p>
      )}
      {replicas.map((r) => (
        <div key={r.id}>
          <h3>
            {r.id} · {r.pool}
          </h3>
          <p>
            {r.node} · {r.engine ?? "vllm"} · <strong>{r.state}</strong> ·{" "}
            {r.ready ? "Engine ready" : "Engine not ready"} · {r.in_flight} in flight
          </p>
          <p>Models: {r.models.length ? r.models.join(", ") : "None discovered"}</p>
          {r.capabilities && (
            <p>
              Detected: {r.capabilities.health ? "Health" : "No health"} ·{" "}
              {r.capabilities.discovery ? "Discovery" : "No discovery"} ·{" "}
              {r.capabilities.metrics ? "Metrics" : "No metrics"} ·{" "}
              {r.capabilities.idle_metrics ? "Idle gauges available" : "Stop safety unavailable"}
            </p>
          )}
          {r.metrics && (
            <p>
              Running: {number(r.metrics.running_requests)} · Waiting:{" "}
              {number(r.metrics.waiting_requests)} · KV cache:{" "}
              {number(
                r.metrics.kv_cache_ratio == null ? null : r.metrics.kv_cache_ratio * 100,
                "%",
              )}{" "}
              · Generated tokens: {number(r.metrics.generated_tokens_total)}
            </p>
          )}
          {r.error && (
            <p role="alert" className="error">
              {r.error}
            </p>
          )}
          {owner && (
            <div>
              <button
                type="button"
                disabled={busy || r.state !== "active"}
                onClick={() => void act(r, "drain")}
              >
                Drain
              </button>{" "}
              <button
                type="button"
                disabled={busy || r.state !== "drained"}
                onClick={() => void act(r, "resume")}
              >
                Resume
              </button>{" "}
              {r.can_start && (
                <button
                  type="button"
                  disabled={busy || !["drained", "stopped"].includes(r.state)}
                  onClick={() => void act(r, "start")}
                >
                  Start
                </button>
              )}{" "}
              {r.can_stop && (
                <button
                  type="button"
                  disabled={
                    busy ||
                    r.state !== "drained" ||
                    r.in_flight !== 0 ||
                    r.capabilities?.idle_metrics === false
                  }
                  onClick={() => void act(r, "stop")}
                >
                  Stop
                </button>
              )}
            </div>
          )}
        </div>
      ))}
    </section>
  );
}
