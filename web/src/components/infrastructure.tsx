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
import { WarmStandbyPanel } from "./warm-standby";
import { WorkloadSchedulingPanel } from "./workload-scheduling";
import { ConfirmDialog, Empty, ErrorNote, PanelHeading, StatusPill, sentence } from "./ui";
import {
  EngineCapabilityStatus,
  engineCacheLabel,
  isEngineRegistry,
  type EngineCapabilities,
  type EngineDescriptor,
} from "./engine-capabilities";

type GPU = {
  name: string;
  utilization_pct: number | null;
  temperature_c: number | null;
  power_w: number | null;
  memory_total_mib: number | null;
  memory_used_mib: number | null;
};
type EngineMetrics = {
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  generated_tokens_total: number | null;
};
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
    capabilities?: EngineCapabilities;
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

export const infrastructureSections = [
  { id: "setup", label: "Guided setup", ownerOnly: true },
  { id: "readiness", label: "Production readiness" },
  { id: "models", label: "Model management" },
  { id: "placement", label: "Placement planner" },
  { id: "activation", label: "Model activation" },
  { id: "rollout", label: "Canary rollout" },
  { id: "autoscaling", label: "Autoscaling" },
  { id: "scheduling", label: "Workload scheduling" },
  { id: "operations", label: "Operations" },
  { id: "maintenance", label: "Maintenance" },
  { id: "nodes", label: "Compute nodes" },
  { id: "engines", label: "Engines & models" },
  { id: "topology", label: "Cluster topology" },
  { id: "replicas", label: "Model replicas" },
  { id: "routing", label: "Routing" },
  { id: "configuration", label: "Configuration" },
  { id: "capacity", label: "Capacity benchmarks" },
  { id: "analytics", label: "History & alerts" },
] as const;

type InfrastructureSection = (typeof infrastructureSections)[number]["id"];

export function InfrastructurePanel({
  section,
  generation,
  owner,
  onCatalogChange,
  onNavigate,
}: {
  section?: InfrastructureSection;
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  onNavigate: (section?: InfrastructureSection) => void;
}) {
  const props = { generation, owner };
  switch (section) {
    case "readiness":
      return <ProductionReadinessPanel generation={generation} />;
    case "models":
      return <ModelManagementPanel {...props} onCatalogChange={onCatalogChange} />;
    case "placement":
      return <PlacementPlannerPanel {...props} />;
    case "activation":
      return <ActivationWizardPanel {...props} />;
    case "rollout":
      return <RolloutPanel {...props} />;
    case "autoscaling":
      return (
        <>
          <AutoscalingPanel {...props} />
          <WarmStandbyPanel />
        </>
      );
    case "scheduling":
      return <WorkloadSchedulingPanel {...props} />;
    case "operations":
      return <OperationsPanel {...props} />;
    case "maintenance":
      return <MaintenancePanel {...props} />;
    case "engines":
      return <EngineManagementPanel {...props} onCatalogChange={onCatalogChange} />;
    case "topology":
      return <ClusterPanel {...props} />;
    case "replicas":
      return <ReplicaPanel {...props} onCatalogChange={onCatalogChange} />;
    case "routing":
      return <RoutingManagementPanel {...props} />;
    case "configuration":
      return <ConfigurationManagementPanel {...props} onChange={onCatalogChange} />;
    case "capacity":
      return <CapacityManagementPanel {...props} />;
    case "analytics":
      return <AnalyticsPanel generation={generation} />;
    default:
      return (
        <InfrastructureMonitoring
          {...props}
          section={section}
          onCatalogChange={onCatalogChange}
          onNavigate={onNavigate}
        />
      );
  }
}

function InfrastructureMonitoring({
  section,
  generation,
  owner,
  onCatalogChange,
  onNavigate,
}: {
  section?: "setup" | "nodes";
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  onNavigate: (section?: InfrastructureSection) => void;
}) {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const data = await api<Snapshot>("/infrastructure/nodes", { signal: c.signal });
        if (!c.signal.aborted) {
          if (typeof data?.enabled !== "boolean" || !Array.isArray(data.nodes)) {
            throw new Error("Invalid node telemetry response");
          }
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

  if (section === "setup" && owner)
    return (
      <InfrastructureSetupWizard
        generation={generation}
        samples={snapshot?.nodes ?? []}
        onCatalogChange={onCatalogChange}
        onClose={() => onNavigate()}
      />
    );
  const telemetryNotice = error ? (
    <ErrorNote error={`Node telemetry unavailable: ${error}`} />
  ) : !snapshot ? (
    <p role="status">Connecting to infrastructure collector...</p>
  ) : !snapshot.enabled ? (
    <section className="panel">
      <PanelHeading title="Infrastructure collector is not configured" />
      <div className="settings-body">
        <p>See docs/infrastructure.md to connect the optional monitoring service.</p>
      </div>
    </section>
  ) : null;

  if (section !== "nodes") {
    if (!snapshot?.enabled) return telemetryNotice;
    return (
      <div className="stack-panels">
        <section className="panel" aria-label="Fleet summary">
          <h2>Fleet summary</h2>
          <p>
            {snapshot.nodes.filter((node) => node.status === "online").length} of{" "}
            {snapshot.nodes.length} nodes online ? GPU monitoring
          </p>
        </section>
        {owner && (
          <section className="panel" aria-label="Infrastructure onboarding">
            <h2>Set up infrastructure</h2>
            <p>Guided onboarding for a direct inference engine or a managed replica pool.</p>
            <button type="button" className="primary" onClick={() => onNavigate("setup")}>
              Open setup wizard
            </button>
          </section>
        )}
      </div>
    );
  }

  return (
    <div className="stack-panels">
      <NodeRegistryPanel generation={generation} owner={owner} samples={snapshot?.nodes ?? []} />
      {telemetryNotice}
      {snapshot?.enabled &&
        snapshot.nodes.map((node) => (
          <section className="panel" key={node.id}>
            <PanelHeading title={node.id}>
              <StatusPill state={node.status} />
            </PanelHeading>
            <div className="settings-body">
              <p>
                {node.kind === "gb10" ? "GB10 / unified memory" : "NVIDIA / discrete GPU"}
                {node.status !== "pending" && " · " + new Date(node.observed_at).toLocaleString()}
              </p>
              <ErrorNote error={node.error ?? ""} />
              <p>
                CPU: {number(node.cpu_pct, "%")} ·{" "}
                {node.kind === "gb10" ? "Unified memory" : "System RAM"}:{" "}
                {memory(node.memory_used_mib, node.memory_total_mib)}
              </p>
              {node.gpus.length === 0 ? (
                <p>No GPU readings available.</p>
              ) : (
                <div className="table-scroll">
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
                </div>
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
                    {number(node.engine.waiting_requests)} · {engineCacheLabel(node.engine.type)}:{" "}
                    {number(
                      node.engine.kv_cache_ratio == null ? null : node.engine.kv_cache_ratio * 100,
                      "%",
                    )}{" "}
                    · Generated tokens: {number(node.engine.generated_tokens_total)}
                  </p>
                </>
              )}
            </div>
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
  capabilities?: EngineCapabilities;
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
type ReplicaConfirmation = {
  title: string;
  description: string;
  label: string;
  run: () => Promise<void>;
};

function ReplicaPanel({
  generation,
  owner,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [replicas, setReplicas] = useState<Replica[] | null>(null);
  const [deployments, setDeployments] = useState<DeploymentView | null>();
  const [providerDraft, setProviderDraft] = useState<{ pool: string; name: string } | null>(null);
  const [notice, setNotice] = useState("");
  const [registry, setRegistry] = useState<EngineDescriptor[]>([]);
  const [registryError, setRegistryError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    void api<unknown>("/infrastructure/engines", { signal: c.signal })
      .then((data) => {
        if (c.signal.aborted) return;
        if (!isEngineRegistry(data)) throw new Error("Invalid engine registry response");
        setRegistry(data);
        setRegistryError("");
      })
      .catch((error) => {
        if (c.signal.aborted) return;
        setRegistry([]);
        setRegistryError(String(error));
      });
    return () => c.abort();
  }, [generation]);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<ReplicaConfirmation | null>(null);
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

  const actionDescriptions = {
    drain: "New requests will go to other eligible replicas. Active requests will continue.",
    restart: "Restart requires fresh idle checks. Resume the replica after it becomes ready.",
    stop: "The controller checks that the engine is idle before stopping it.",
    benchmark:
      "The controller sends three synthetic requests and temporarily removes this replica from routing.",
  };

  function requestAction(replica: Replica, action: ReplicaAction) {
    if (action === "resume" || action === "start") {
      void act(replica, action);
      return;
    }
    const label = sentence(action);
    setConfirmation({
      title: `${label} ${replica.id}?`,
      label,
      description: actionDescriptions[action],
      run: () => act(replica, action),
    });
  }

  function requestDeployment(profile: DeploymentProfile) {
    const register = !profile.registered;
    const label = register ? "Register" : "Unregister";
    setConfirmation({
      title: `${label} ${profile.id}?`,
      label,
      description: register
        ? "The replica will be registered as drained. Resume it after it becomes ready."
        : "The replica will be removed from the fleet. Its engine will keep its current state.",
      run: () => setDeployment(profile, register),
    });
  }

  async function act(replica: Replica, action: ReplicaAction) {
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
  const pools = Array.from(new Set(replicas?.map((r) => r.pool)));
  const modelIDs = (pool: string) =>
    Array.from(
      new Set((replicas ?? []).filter((r) => r.pool === pool && r.ready).flatMap((r) => r.models)),
    );
  return (
    <section className="panel" aria-label="Model replicas">
      <PanelHeading
        title="Model replicas"
        description="Manage pool membership, readiness and engine lifecycle."
      />
      <ErrorNote error={error} />
      <ErrorNote error={actionError} />
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      <div className="settings-body fill">
        <ErrorNote error={registryError} />
        {registry.length > 0 && (
          <p>
            Engine adapters:{" "}
            {registry
              .map((e) => e.name + (e.metric_contract ? "" : " (health and discovery only)"))
              .join(" · ")}
          </p>
        )}
        <h3>Deployment profiles</h3>
        <p className="hint">
          Profiles reserve dedicated Fleet endpoints and operator-configured launch scripts. No
          arbitrary shell commands, package installs or container definitions can be submitted here.
        </p>
        {deployments === undefined && (
          <p role="status" className="hint">
            Loading deployment profiles…
          </p>
        )}
        {deployments !== undefined && !deployments?.enabled && (
          <p className="hint">
            Deployment registry is disabled or unavailable. Existing configured replicas continue to
            work.
          </p>
        )}
      </div>
      {deployments?.profiles.length ? (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Profile</th>
                <th>Endpoint</th>
                <th>State</th>
                {owner && (
                  <th>
                    <span className="visually-hidden">Actions</span>
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {deployments.profiles.map((profile) => (
                <tr key={profile.id}>
                  <td>
                    <strong>
                      {profile.id} · {profile.engine}
                    </strong>
                    <small>
                      {profile.node} · Pool {profile.pool}
                    </small>
                  </td>
                  <td>
                    <code className="mono">{profile.origin}</code>
                    <small>
                      Weight {profile.weight} · Capacity {profile.max_in_flight || "unlimited"} ·{" "}
                      {profile.can_start ? "Start script" : "No start script"} ·{" "}
                      {profile.can_stop ? "Managed stop configured" : "Managed stop unavailable"}
                    </small>
                  </td>
                  <td>
                    <StatusPill state={profile.state} label={sentence(profile.state)} />
                  </td>
                  {owner && (
                    <td>
                      <div className="actions end">
                        <button
                          type="button"
                          disabled={busy || (profile.registered && !profile.can_remove)}
                          onClick={() => requestDeployment(profile)}
                        >
                          {profile.registered ? "Unregister replica" : "Register replica"}
                        </button>
                      </div>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      <div className="settings-body fill">
        {owner && pools.length > 0 && (
          <div>
            <h3>Pool provider</h3>
            <p className="hint">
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
                <fieldset className="form-pair" disabled={busy}>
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
                <p>
                  Discovered model IDs: {modelIDs(providerDraft.pool).join(" · ") || "None yet"}
                </p>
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
        {!replicas && <p role="status">Loading model replicas…</p>}
        {!error && replicas?.length === 0 && <Empty title="No replica pools configured" />}
      </div>
      {replicas?.length ? (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Replica</th>
                <th>State</th>
                <th>Models and metrics</th>
                {owner && (
                  <th>
                    <span className="visually-hidden">Actions</span>
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {replicas.map((r) => (
                <tr key={r.id}>
                  <td>
                    <h3>
                      {r.id} · {r.pool}
                    </h3>
                    <small>
                      {r.node} · {r.engine ?? "vllm"}
                    </small>
                    <small>
                      Weight {r.weight ?? 1} · Capacity {r.max_in_flight || "unlimited"}
                    </small>
                  </td>
                  <td>
                    <StatusPill
                      state={r.state === "active" ? (r.ready ? "online" : "degraded") : r.state}
                      label={sentence(r.state)}
                    />
                    <small>
                      {r.ready ? "Engine ready" : "Engine not ready"} · {r.in_flight} in flight
                      {r.benchmarking && " · Benchmarking"}
                      {r.activation_owned && " · Activation wizard owns lifecycle"}
                      {r.cordoned && " · Node cordoned"}
                    </small>
                  </td>
                  <td>
                    <span>Models: {r.models.length ? r.models.join(", ") : "None discovered"}</span>
                    <EngineCapabilityStatus capabilities={r.capabilities} />
                    {r.metrics && (
                      <small>
                        Running: {number(r.metrics.running_requests)} · Waiting:{" "}
                        {number(r.metrics.waiting_requests)} · {engineCacheLabel(r.engine)}:{" "}
                        {number(
                          r.metrics.kv_cache_ratio == null ? null : r.metrics.kv_cache_ratio * 100,
                          "%",
                        )}
                        · Generated tokens: {number(r.metrics.generated_tokens_total)}
                      </small>
                    )}
                    <ErrorNote error={r.error ?? ""} />
                  </td>
                  {owner && (
                    <td>
                      <div className="actions">
                        <button
                          type="button"
                          disabled={busy || r.activation_owned || r.state !== "active"}
                          onClick={() => requestAction(r, "drain")}
                        >
                          Drain
                        </button>
                        <button
                          type="button"
                          disabled={
                            busy ||
                            r.activation_owned ||
                            r.cordoned ||
                            r.state !== "drained" ||
                            (r.managed_profile && !r.ready)
                          }
                          onClick={() => requestAction(r, "resume")}
                        >
                          Resume
                        </button>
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
                            onClick={() => requestAction(r, "benchmark")}
                          >
                            Benchmark ({r.benchmark_model})
                          </button>
                        )}
                        {r.can_start && (
                          <button
                            type="button"
                            disabled={
                              busy ||
                              r.activation_owned ||
                              r.cordoned ||
                              !["drained", "stopped"].includes(r.state)
                            }
                            onClick={() => requestAction(r, "start")}
                          >
                            Start
                          </button>
                        )}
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
                            onClick={() => requestAction(r, "restart")}
                          >
                            Restart
                          </button>
                        )}
                        {r.can_stop && (
                          <button
                            type="button"
                            disabled={
                              busy ||
                              r.activation_owned ||
                              r.state !== "drained" ||
                              r.in_flight !== 0 ||
                              r.capabilities?.idle_metrics !== true
                            }
                            onClick={() => requestAction(r, "stop")}
                          >
                            Stop
                          </button>
                        )}
                      </div>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      {confirmation && (
        <ConfirmDialog
          title={confirmation.title}
          confirmLabel={confirmation.label}
          onConfirm={() => {
            setConfirmation(null);
            void confirmation.run();
          }}
          onCancel={() => setConfirmation(null)}
        >
          <p>{confirmation.description}</p>
        </ConfirmDialog>
      )}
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
  observation?: "unknown" | "breaching" | "cleared";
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
  const [history, setHistory] = useState<{ key: string; points: HistoryPoint[] }>();
  const [historyError, setHistoryError] = useState<{ key: string; message: string }>();
  const selected = data?.series.find((s) => `${s.kind}/${s.id}` === series) ?? data?.series[0];
  const key = selected ? `${selected.kind}/${selected.id}` : "";
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const result = await api<Analytics>("/infrastructure/analytics", { signal: c.signal });
        if (!c.signal.aborted) {
          if (
            !Array.isArray(result?.series) ||
            !Array.isArray(result.alerts) ||
            !Array.isArray(result.benchmarks)
          ) {
            throw new Error("Invalid infrastructure analytics response");
          }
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
          if (!Array.isArray(result)) throw new Error("Invalid metrics history response");
          setHistory({ key, points: result });
          setHistoryError(undefined);
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setHistory(undefined);
          setHistoryError({ key, message: String(e) });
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
  if (!data?.enabled)
    return (
      <section className="panel" aria-label="Infrastructure analytics">
        <PanelHeading title="Infrastructure analytics" />
        <ErrorNote error={error} />
        {!error && (
          <div className="settings-body">
            {data ? (
              <Empty title="Analytics disabled">
                Enable analytics in the controller configuration.
              </Empty>
            ) : (
              <p role="status">Loading analytics...</p>
            )}
          </div>
        )}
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
      <PanelHeading
        title="Historical metrics"
        description={`24-hour retention, one-minute samples. ${data.persistent ? "Local file storage." : "In-memory history."}`}
      />
      <ErrorNote error={data.storage_error ?? ""} />
      <div className="settings-body">
        {key ? (
          <>
            <div className="form-pair">
              <label className="field">
                Series
                <select value={key} onChange={(e) => setSeries(e.target.value)}>
                  {data.series.map((s) => (
                    <option key={`${s.kind}/${s.id}`} value={`${s.kind}/${s.id}`}>
                      {s.kind}: {s.id}
                    </option>
                  ))}
                </select>
              </label>
              <label className="field">
                Metric
                <select
                  value={activeMetric.key}
                  onChange={(e) => setMetric(e.target.value as Metric)}
                >
                  {options.map((m) => (
                    <option key={m.key} value={m.key}>
                      {m.label}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            {historyError?.key === key ? (
              <ErrorNote error={historyError.message} />
            ) : history?.key === key ? (
              <HistoryChart points={history.points} metric={activeMetric} />
            ) : (
              <p role="status">Loading metric samples...</p>
            )}
          </>
        ) : (
          <Empty title="No monitored resources" />
        )}
      </div>
      <PanelHeading
        title="Alerts"
        level={3}
        description={`${data.alerts.filter((a) => a.state === "firing").length} active. Thresholds require two consecutive samples.`}
      />
      {data.alerts.length === 0 ? (
        <Empty title="No alerts" />
      ) : (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Resource</th>
                <th>Alert</th>
                <th>State</th>
                <th>Latest observation</th>
                <th>Updated</th>
              </tr>
            </thead>
            <tbody>
              {data.alerts.map((a) => (
                <tr key={`${a.series.kind}/${a.series.id}/${a.rule}/${a.since}`}>
                  <td>{a.series.id}</td>
                  <td>{a.message}</td>
                  <td>
                    <StatusPill
                      state={a.state === "firing" ? "failed" : "completed"}
                      label={sentence(a.state)}
                    />
                  </td>
                  <td>{sentence(a.observation ?? "unknown")}</td>
                  <td>{new Date(a.updated).toLocaleString()}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <PanelHeading
        title="Quick benchmarks"
        level={3}
        description={
          data.benchmark_enabled
            ? "Owners can run synthetic benchmarks from an opted-in replica."
            : "Benchmarks are disabled in the controller configuration."
        }
      />
      {data.benchmarks.length === 0 && <Empty title="No benchmark results" />}
      {data.benchmarks.map((b) => (
        <div className="settings-body" key={b.started_at}>
          <h3>
            {b.replica} / {b.engine} <StatusPill state={b.state} />
          </h3>
          <p>
            {b.model} · {new Date(b.started_at).toLocaleString()}
          </p>
          <ErrorNote error={b.error ?? ""} />
          {b.samples.length > 0 && (
            <div className="table-scroll">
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
            </div>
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
  if (!known.length) return <Empty title="No metric samples available" />;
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
  function connected(left: number, right: number) {
    return (
      !!coords[left] &&
      !!coords[right] &&
      Date.parse(points[right].at) - Date.parse(points[left].at) <= 120000
    );
  }
  const path = coords
    .map((point, index) =>
      point ? `${connected(index - 1, index) ? "L" : "M"}${point[0]},${point[1]}` : "",
    )
    .join(" ");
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
          p && !connected(i - 1, i) && !connected(i, i + 1) ? (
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
