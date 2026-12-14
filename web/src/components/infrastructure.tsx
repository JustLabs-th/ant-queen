"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { NodeRegistryPanel } from "./node-registry";
import { EngineManagementPanel } from "./engine-management";
import { CapacityManagementPanel } from "./capacity-management";
import { MaintenancePanel } from "./maintenance-management";
import { OperationsPanel } from "./operations-management";
import { RoutingManagementPanel } from "./routing-management";
import { InfrastructureSetupWizard } from "./setup-wizard";
import { ConfigurationManagementPanel } from "./configuration-management";
import { ProductionReadinessPanel } from "./production-readiness";
import { ModelManagementPanel } from "./model-management";
import { PlacementPlannerPanel } from "./placement-planner";
import { ActivationWizardPanel } from "./activation-wizard";
import { RolloutPanel } from "./rollout";
import { AutoscalingPanel } from "./autoscaling";
import { WorkloadSchedulingPanel } from "./workload-scheduling";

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
  error?: string;
  observed_at: string;
  cpu_pct: number | null;
  memory_total_mib: number | null;
  memory_used_mib: number | null;
  gpus: GPU[];
  diagnostics?: {
    kernel?: string;
    driver?: string;
    interfaces: { name: string; state: string; speed_mbps: number | null }[];
    rdma: string[];
  };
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

export function InfrastructurePanel({
  generation,
  owner,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [setupOpen, setSetupOpen] = useState(false);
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

  if (setupOpen && owner)
    return (
      <InfrastructureSetupWizard
        generation={generation}
        samples={snapshot?.nodes ?? []}
        onCatalogChange={onCatalogChange}
        onClose={() => setSetupOpen(false)}
      />
    );
  if (error)
    return (
      <div className="stack-panels">
        <p role="alert" className="error">
          {error}
        </p>
        <ProductionReadinessPanel generation={generation} />
        <ModelManagementPanel
          generation={generation}
          owner={owner}
          onCatalogChange={onCatalogChange}
        />
        <PlacementPlannerPanel generation={generation} owner={owner} />
        <ActivationWizardPanel generation={generation} owner={owner} />
        <RolloutPanel generation={generation} owner={owner} />
        <AutoscalingPanel generation={generation} owner={owner} />
        <WorkloadSchedulingPanel generation={generation} owner={owner} />
        <EngineManagementPanel
          generation={generation}
          owner={owner}
          onCatalogChange={onCatalogChange}
        />
      </div>
    );
  if (!snapshot) return <p role="status">Connecting to infrastructure collector…</p>;
  if (!snapshot.enabled)
    return (
      <div className="stack-panels">
        <section className="panel">
          <h2>Infrastructure collector is not configured</h2>
          <p>See docs/infrastructure.md to connect the optional monitoring service.</p>
        </section>
        <ProductionReadinessPanel generation={generation} />
        <ModelManagementPanel
          generation={generation}
          owner={owner}
          onCatalogChange={onCatalogChange}
        />
        <PlacementPlannerPanel generation={generation} owner={owner} />
        <ActivationWizardPanel generation={generation} owner={owner} />
        <RolloutPanel generation={generation} owner={owner} />
        <AutoscalingPanel generation={generation} owner={owner} />
        <WorkloadSchedulingPanel generation={generation} owner={owner} />
        <EngineManagementPanel
          generation={generation}
          owner={owner}
          onCatalogChange={onCatalogChange}
        />
      </div>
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
      {owner && (
        <section className="panel" aria-label="Infrastructure onboarding">
          <h2>Set up infrastructure</h2>
          <p>Guided onboarding for a direct inference engine or a managed replica pool.</p>
          <button type="button" className="primary" onClick={() => setSetupOpen(true)}>
            Open setup wizard
          </button>
        </section>
      )}
      <ProductionReadinessPanel generation={generation} />
      <ModelManagementPanel
        generation={generation}
        owner={owner}
        onCatalogChange={onCatalogChange}
      />
      <PlacementPlannerPanel generation={generation} owner={owner} />
      <ActivationWizardPanel generation={generation} owner={owner} />
      <RolloutPanel generation={generation} owner={owner} />
      <AutoscalingPanel generation={generation} owner={owner} />
      <WorkloadSchedulingPanel generation={generation} owner={owner} />
      <OperationsPanel generation={generation} owner={owner} />
      <MaintenancePanel generation={generation} owner={owner} />
      <NodeRegistryPanel generation={generation} owner={owner} samples={snapshot.nodes} />
      <EngineManagementPanel
        generation={generation}
        owner={owner}
        onCatalogChange={onCatalogChange}
      />
      <ClusterPanel generation={generation} owner={owner} />
      <ReplicaPanel generation={generation} owner={owner} onCatalogChange={onCatalogChange} />
      <RoutingManagementPanel generation={generation} owner={owner} />
      <ConfigurationManagementPanel
        generation={generation}
        owner={owner}
        onChange={onCatalogChange}
      />
      <CapacityManagementPanel generation={generation} owner={owner} />
      <AnalyticsPanel generation={generation} />
      {snapshot.nodes.map((node) => (
        <section className="panel" key={node.id}>
          <h2>{node.id}</h2>
          <p>
            {node.kind === "gb10" ? "GB10 / unified memory" : "NVIDIA / discrete GPU"} ·{" "}
            <strong>{node.status}</strong>
            {node.status !== "pending" && " · " + new Date(node.observed_at).toLocaleString()}
          </p>
          {node.error && <p className="error">{node.error}</p>}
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
          {node.diagnostics && (
            <div>
              <h3>Host and network diagnostics</h3>
              <p>
                Kernel: {node.diagnostics.kernel || "Unknown"} · NVIDIA driver:{" "}
                {node.diagnostics.driver || "Unknown"} · RDMA devices:{" "}
                {node.diagnostics.rdma.join(", ") || "None detected"}
              </p>
              <ul>
                {node.diagnostics.interfaces.map((link) => (
                  <li key={link.name}>
                    {link.name} · {link.state} · {number(link.speed_mbps, " Mbps")}
                  </li>
                ))}
              </ul>
            </div>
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
  weight?: number;
  max_in_flight?: number;
  cordoned?: boolean;
  can_start: boolean;
  can_stop: boolean;
  can_restart?: boolean;
  managed_profile?: boolean;
  benchmark_model?: string;
  benchmarking?: boolean;
  activation_owned?: boolean;
  error?: string;
};
type ReplicaAction = "resume" | "drain" | "start" | "stop" | "restart" | "benchmark";
type DeploymentProfile = {
  id: string;
  node: string;
  pool: string;
  engine: string;
  origin: string;
  registered: boolean;
  can_start: boolean;
  can_stop: boolean;
  weight: number;
  max_in_flight: number;
  state: string;
  can_remove: boolean;
};
type DeploymentView = { enabled: boolean; profiles: DeploymentProfile[] };

function ReplicaPanel({
  generation,
  owner,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [replicas, setReplicas] = useState<Replica[]>([]);
  const [deployments, setDeployments] = useState<DeploymentView | null>(null);
  const [providerDraft, setProviderDraft] = useState<{ pool: string; name: string } | null>(null);
  const [notice, setNotice] = useState("");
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
      try {
        const data = await api<DeploymentView>("/infrastructure/deployment-profiles", {
          signal: c.signal,
        });
        if (!c.signal.aborted) setDeployments(Array.isArray(data.profiles) ? data : null);
      } catch {
        if (!c.signal.aborted) setDeployments(null);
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
      ["stop", "drain", "restart"].includes(action) &&
      !window.confirm(
        `${action} ${replica.id}? This may reduce pool capacity. Restart requires fresh idle checks and an explicit resume after completion.`,
      )
    ) {
      return;
    }
    if (
      action === "benchmark" &&
      !window.confirm(
        "Run three synthetic requests? The replica will be temporarily removed from routing.",
      )
    )
      return;
    setBusy(true);
    setActionError("");
    try {
      await api(
        action === "benchmark"
          ? `/infrastructure/benchmarks/${encodeURIComponent(replica.id)}`
          : `/infrastructure/replicas/${encodeURIComponent(replica.id)}/${action}`,
        {
          method: "POST",
        },
      );
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
      setRefresh((v) => v + 1);
    }
  }

  async function setDeployment(profile: DeploymentProfile, register: boolean) {
    if (
      !window.confirm(
        register
          ? `Register ${profile.id} as drained? No engine command will run.`
          : `Unregister ${profile.id}? The remote engine is not stopped or removed.`,
      )
    )
      return;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await api("/infrastructure/deployment-profiles/" + encodeURIComponent(profile.id), {
        method: register ? "PUT" : "DELETE",
      });
      setNotice(
        register
          ? "Replica registered as drained. Wait for readiness, then explicitly resume."
          : "Replica unregistered; the remote engine was not changed.",
      );
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
      setRefresh((v) => v + 1);
    }
  }
  async function createPoolProvider() {
    if (!providerDraft) return;
    setBusy(true);
    setActionError("");
    setNotice("");
    try {
      await api("/infrastructure/pool-providers/" + encodeURIComponent(providerDraft.name), {
        method: "PUT",
        body: JSON.stringify({ pool: providerDraft.pool }),
      });
      setNotice(
        `Pool provider ${providerDraft.name} created. Create or deliberately remap aliases in Models, then grant access in Policies.`,
      );
      setProviderDraft(null);
      onCatalogChange();
    } catch (e) {
      setActionError(String(e));
    } finally {
      setBusy(false);
      setRefresh((v) => v + 1);
    }
  }
  const pools = Array.from(new Set(replicas.map((r) => r.pool)));
  const modelIDs = (pool: string) =>
    Array.from(
      new Set(replicas.filter((r) => r.pool === pool && r.ready).flatMap((r) => r.models)),
    );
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
      {notice && <p role="status">{notice}</p>}
      <h3>Deployment profiles</h3>
      <p>
        Profiles reserve dedicated Fleet endpoints and operator-configured launch scripts. No
        arbitrary shell commands, package installs or container definitions can be submitted here.
      </p>
      {!deployments?.enabled && (
        <p>
          Deployment registry is disabled or unavailable. Existing configured replicas continue to
          work.
        </p>
      )}
      {deployments?.profiles.map((profile) => (
        <div key={profile.id}>
          <h4>
            {profile.id} · {profile.engine}
          </h4>
          <p>
            {profile.node} · Pool {profile.pool} · <code>{profile.origin}</code> · {profile.state}
          </p>
          <p>
            Weight {profile.weight} · Capacity {profile.max_in_flight || "unlimited"} ·{" "}
            {profile.can_start ? "Start script" : "No start script"} ·{" "}
            {profile.can_stop ? "Stop script" : "No stop script"}
          </p>
          {owner && (
            <button
              type="button"
              disabled={busy || (profile.registered && !profile.can_remove)}
              onClick={() => void setDeployment(profile, !profile.registered)}
            >
              {profile.registered ? "Unregister replica" : "Register replica"}
            </button>
          )}
        </div>
      ))}
      {owner && pools.length > 0 && (
        <div>
          <h3>Pool provider</h3>
          <p>
            Route through Fleet using a separate routing credential. Existing direct aliases are
            never moved automatically.
          </p>
          {!providerDraft ? (
            <button
              type="button"
              disabled={busy}
              onClick={() => setProviderDraft({ pool: pools[0], name: "" })}
            >
              Create pool provider
            </button>
          ) : (
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                void createPoolProvider();
              }}
            >
              <fieldset disabled={busy}>
                <label className="field">
                  Pool
                  <select
                    value={providerDraft.pool}
                    onChange={(e) => setProviderDraft({ ...providerDraft, pool: e.target.value })}
                  >
                    {pools.map((pool) => (
                      <option key={pool}>{pool}</option>
                    ))}
                  </select>
                </label>
                <label className="field">
                  Pool provider name
                  <input
                    value={providerDraft.name}
                    maxLength={64}
                    onChange={(e) => setProviderDraft({ ...providerDraft, name: e.target.value })}
                    required
                  />
                </label>
              </fieldset>
              <p>Discovered model IDs: {modelIDs(providerDraft.pool).join(" · ") || "None yet"}</p>
              <div className="actions">
                <button
                  type="submit"
                  className="primary"
                  disabled={
                    busy ||
                    !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(providerDraft.name) ||
                    !pools.includes(providerDraft.pool)
                  }
                >
                  Save pool provider
                </button>
                <button type="button" disabled={busy} onClick={() => setProviderDraft(null)}>
                  Cancel
                </button>
              </div>
            </form>
          )}
        </div>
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
            {r.ready ? "Engine ready" : "Engine not ready"} · {r.in_flight} in flight{" "}
            {r.benchmarking && " · Benchmarking"}
            {r.activation_owned && " · Activation wizard owns lifecycle"}
            {r.cordoned && " · Node cordoned"}
            {" · Weight " + (r.weight ?? 1) + " · Capacity " + (r.max_in_flight || "unlimited")}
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
                disabled={busy || r.activation_owned || r.state !== "active"}
                onClick={() => void act(r, "drain")}
              >
                Drain
              </button>{" "}
              <button
                type="button"
                disabled={
                  busy ||
                  r.activation_owned ||
                  r.cordoned ||
                  r.state !== "drained" ||
                  (r.managed_profile && !r.ready)
                }
                onClick={() => void act(r, "resume")}
              >
                Resume
              </button>{" "}
              {r.benchmark_model && (
                <button
                  type="button"
                  disabled={
                    busy ||
                    r.activation_owned ||
                    r.state !== "active" ||
                    !r.ready ||
                    r.in_flight !== 0 ||
                    r.capabilities?.idle_metrics !== true
                  }
                  onClick={() => void act(r, "benchmark")}
                >
                  Benchmark ({r.benchmark_model})
                </button>
              )}{" "}
              {r.can_start && (
                <button
                  type="button"
                  disabled={
                    busy ||
                    r.activation_owned ||
                    r.cordoned ||
                    !["drained", "stopped"].includes(r.state)
                  }
                  onClick={() => void act(r, "start")}
                >
                  Start
                </button>
              )}{" "}
              {r.can_restart && (
                <button
                  type="button"
                  disabled={
                    busy ||
                    r.activation_owned ||
                    r.cordoned ||
                    r.state !== "drained" ||
                    r.in_flight !== 0 ||
                    !r.capabilities?.idle_metrics
                  }
                  onClick={() => void act(r, "restart")}
                >
                  Restart
                </button>
              )}{" "}
              {r.can_stop && (
                <button
                  type="button"
                  disabled={
                    busy ||
                    r.activation_owned ||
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

type HistoryPoint = {
  at: string;
  status: string;
  cpu_pct: number | null;
  memory_pct: number | null;
  gpu_pct: number | null;
  temperature_c: number | null;
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  generated_tokens_total: number | null;
  in_flight: number | null;
};
type Series = { kind: "node" | "replica"; id: string };
type InfraAlert = {
  series: Series;
  rule: string;
  message: string;
  state: string;
  updated: string;
  since: string;
};
type Bench = {
  replica: string;
  engine: string;
  model: string;
  state: string;
  started_at: string;
  error?: string;
  samples: {
    latency_ms: number;
    first_output_ms: number | null;
    output_tokens: number | null;
    tokens_per_second: number | null;
    error?: string;
  }[];
};
type Analytics = {
  enabled: boolean;
  benchmark_enabled: boolean;
  persistent: boolean;
  storage_error?: string;
  series: Series[];
  alerts: InfraAlert[];
  benchmarks: Bench[];
};
type Metric = Exclude<keyof HistoryPoint, "at" | "status">;
const metrics: { key: Metric; label: string; unit: string }[] = [
  { key: "cpu_pct", label: "CPU utilization", unit: "%" },
  { key: "memory_pct", label: "Memory utilization", unit: "%" },
  { key: "gpu_pct", label: "Peak GPU utilization", unit: "%" },
  { key: "temperature_c", label: "Peak GPU temperature", unit: " °C" },
  { key: "running_requests", label: "Engine running requests", unit: "" },
  { key: "waiting_requests", label: "Engine waiting requests", unit: "" },
  { key: "kv_cache_ratio", label: "KV cache", unit: "%" },
  { key: "generated_tokens_total", label: "Generated tokens (cumulative)", unit: "" },
  { key: "in_flight", label: "Queen in-flight requests", unit: "" },
];

function AnalyticsPanel({ generation }: { generation: number }) {
  const [data, setData] = useState<Analytics | null>(null);
  const [error, setError] = useState("");
  const [series, setSeries] = useState("");
  const [metric, setMetric] = useState<Metric>("gpu_pct");
  const [points, setPoints] = useState<HistoryPoint[]>([]);
  const [historyError, setHistoryError] = useState("");
  const selected = data?.series.find((s) => `${s.kind}/${s.id}` === series) ?? data?.series[0];
  const key = selected ? `${selected.kind}/${selected.id}` : "";
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const result = await api<Analytics>("/infrastructure/analytics", { signal: c.signal });
        if (!c.signal.aborted) {
          setData(result);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setData(null);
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
  }, [generation]);
  useEffect(() => {
    const c = new AbortController();
    setPoints([]);
    setHistoryError("");
    if (!key) return () => c.abort();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const [kind, id] = key.split("/");
        const result = await api<HistoryPoint[]>(
          `/infrastructure/history/${kind}/${encodeURIComponent(id)}`,
          { signal: c.signal },
        );
        if (!c.signal.aborted) {
          setPoints(result);
          setHistoryError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setPoints([]);
          setHistoryError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(poll, 30000);
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [key, generation]);
  if (error)
    return (
      <section className="panel">
        <h2>Infrastructure analytics</h2>
        <p role="alert">{error}</p>
      </section>
    );
  if (!data?.enabled)
    return (
      <section className="panel">
        <h2>Infrastructure analytics</h2>
        <p>
          {data
            ? "Disabled — enable analytics in the controller configuration."
            : "Loading analytics…"}
        </p>
      </section>
    );
  const options =
    selected?.kind === "node"
      ? metrics.filter((m) => m.key !== "in_flight")
      : metrics.filter(
          (m) => !["cpu_pct", "memory_pct", "gpu_pct", "temperature_c"].includes(m.key),
        );
  const activeMetric = options.find((m) => m.key === metric) ?? options[0];
  return (
    <section className="panel" aria-label="Infrastructure analytics">
      <h2>Historical metrics</h2>
      <p>
        24-hour retention · 1 minute samples ·{" "}
        {data.persistent ? "Local file persistence" : "In-memory history"}
      </p>
      {data.storage_error && (
        <p role="alert" className="error">
          {data.storage_error}
        </p>
      )}
      <label>
        Series{" "}
        <select value={key} onChange={(e) => setSeries(e.target.value)}>
          {data.series.map((s) => (
            <option key={`${s.kind}/${s.id}`} value={`${s.kind}/${s.id}`}>
              {s.kind}: {s.id}
            </option>
          ))}
        </select>
      </label>{" "}
      {activeMetric && (
        <label>
          Metric{" "}
          <select value={activeMetric.key} onChange={(e) => setMetric(e.target.value as Metric)}>
            {options.map((m) => (
              <option key={m.key} value={m.key}>
                {m.label}
              </option>
            ))}
          </select>
        </label>
      )}
      {historyError && (
        <p role="alert" className="error">
          {historyError}
        </p>
      )}
      {activeMetric && <HistoryChart points={points} metric={activeMetric} />}
      <h2>Alerts</h2>
      <p>
        {data.alerts.filter((a) => a.state === "firing").length} active · Thresholds require two
        consecutive samples.
      </p>
      {data.alerts.length === 0 ? (
        <p>No alerts.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Resource</th>
              <th>Alert</th>
              <th>State</th>
              <th>Updated</th>
            </tr>
          </thead>
          <tbody>
            {data.alerts.map((a) => (
              <tr key={`${a.series.kind}/${a.series.id}/${a.rule}/${a.since}`}>
                <td>{a.series.id}</td>
                <td>{a.message}</td>
                <td>{a.state}</td>
                <td>{new Date(a.updated).toLocaleString()}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <h2>Benchmarks</h2>
      <p>
        {data.benchmark_enabled
          ? "Owner-only synthetic benchmark; run from an opted-in replica."
          : "Benchmark disabled by operator."}
      </p>
      {data.benchmarks.length === 0 && <p>No benchmark results.</p>}
      {data.benchmarks.map((b) => (
        <div key={b.started_at}>
          <h3>
            {b.replica} · {b.engine} · {b.state}
          </h3>
          <p>
            {b.model} · {new Date(b.started_at).toLocaleString()}
          </p>
          {b.error && (
            <p role="alert" className="error">
              {b.error}
            </p>
          )}
          {b.samples.length > 0 && (
            <table>
              <thead>
                <tr>
                  <th>Sample</th>
                  <th>Latency</th>
                  <th>First output</th>
                  <th>Output tokens</th>
                  <th>Tokens/s (total time)</th>
                </tr>
              </thead>
              <tbody>
                {b.samples.map((s, i) => (
                  <tr key={i}>
                    <td>
                      {i + 1}
                      {s.error ? " (failed)" : ""}
                    </td>
                    <td>{number(s.latency_ms, " ms")}</td>
                    <td>{number(s.first_output_ms, " ms")}</td>
                    <td>{number(s.output_tokens)}</td>
                    <td>{number(s.tokens_per_second)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      ))}
    </section>
  );
}

function HistoryChart({
  points,
  metric,
}: {
  points: HistoryPoint[];
  metric: { key: Metric; label: string; unit: string };
}) {
  const values = points.map((p) =>
    p[metric.key] == null
      ? null
      : Number(p[metric.key]) * (metric.key === "kv_cache_ratio" ? 100 : 1),
  );
  const known = values.filter((v): v is number => v !== null);
  if (!known.length) return <p>No metric samples available yet.</p>;
  const max = Math.max(1, ...known);
  const start = Date.parse(points[0].at),
    end = Date.parse(points[points.length - 1].at);
  const coords = values.map((value, i) =>
    value === null
      ? null
      : [
          20 + (560 * (Date.parse(points[i].at) - start)) / Math.max(1, end - start),
          150 - (130 * value) / max,
        ],
  );
  let path = "",
    previous = false;
  coords.forEach((p, i) => {
    if (i > 0 && Date.parse(points[i].at) - Date.parse(points[i - 1].at) > 120000) previous = false;
    if (p) {
      path += `${previous ? "L" : "M"}${p[0]},${p[1]} `;
      previous = true;
    } else previous = false;
  });
  return (
    <div>
      <p>
        {metric.label} · Latest: {number(values[values.length - 1], metric.unit)} · Peak:{" "}
        {number(Math.max(...known), metric.unit)}
      </p>
      <svg
        viewBox="0 0 600 170"
        role="img"
        aria-label={`${metric.label} over time`}
        style={{ width: "100%", maxHeight: 220 }}
      >
        <path d="M20 20 V150 H580" stroke="currentColor" opacity={0.3} fill="none" />
        <path d={path} stroke="currentColor" strokeWidth={2} fill="none" />
        {coords.map((p, i) =>
          p && (i === 0 || !coords[i - 1]) && (i === coords.length - 1 || !coords[i + 1]) ? (
            <circle key={i} cx={p[0]} cy={p[1]} r={3} fill="currentColor" />
          ) : null,
        )}
      </svg>
      <p>
        {new Date(start).toLocaleString()} — {new Date(end).toLocaleString()} · {known.length}{" "}
        readings; missing values are gaps.
      </p>
    </div>
  );
}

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

function ClusterPanel({ generation, owner }: { generation: number; owner: boolean }) {
  const [topology, setTopology] = useState<Topology | null>(null);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const value = await api<Topology>("/infrastructure/topology", { signal: c.signal });
        if (!c.signal.aborted) {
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
    if (
      !window.confirm(
        action === "cordon"
          ? `Cordon and drain ${node.id}? Existing requests continue; new requests need alternate capacity.`
          : `Uncordon ${node.id}? Replicas remain drained until individually resumed or started.`,
      )
    )
      return;
    setBusy(true);
    setActionError("");
    try {
      await api(`/infrastructure/nodes/${encodeURIComponent(node.id)}/${action}`, {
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
    <section className="panel" aria-label="Cluster topology">
      <h2>Cluster topology and maintenance</h2>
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
      {!topology && !error && <p>Loading cluster topology…</p>}
      {topology && (
        <>
          <p>
            {topology.enabled
              ? `Cordon requires at least ${topology.min_ready_replicas} available matching replicas outside the target node.`
              : "Node maintenance is not enabled."}
          </p>
          <p>
            Drain protects Queen admissions only. Verify all engine and unmanaged workloads before
            servicing a host. Uncordon does not restart or resume replicas.
          </p>
          {Array.from(new Set(topology.nodes.map((n) => n.cluster))).map((cluster) => (
            <div key={cluster}>
              <h3>{cluster}</h3>
              {topology.nodes
                .filter((n) => n.cluster === cluster)
                .map((node) => (
                  <div key={node.id}>
                    <p>
                      <strong>{node.id}</strong> · {node.state} · {node.ready} ready /{" "}
                      {node.available} accepting · {node.in_flight} in flight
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
                          onClick={() => void act(node, "cordon")}
                        >
                          Cordon and drain
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled={busy || node.state === "draining"}
                          onClick={() => void act(node, "uncordon")}
                        >
                          Uncordon
                        </button>
                      ))}
                  </div>
                ))}
            </div>
          ))}
        </>
      )}
    </section>
  );
}
