"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { MachinesPage } from "./machines";
import { PoolsPage } from "./pools-page";
import { useNodeTelemetry } from "./node-telemetry";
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
import { ConfirmDialog, Empty, ErrorNote, PanelHeading, StatusPill, number, sentence } from "./ui";
import { AnalyticsPanel } from "./infrastructure-analytics";
import {
  EngineCapabilityStatus,
  engineCacheLabel,
  isEngineRegistry,
  type EngineCapabilities,
  type EngineDescriptor,
} from "./engine-capabilities";

type EngineMetrics = {
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  generated_tokens_total: number | null;
};
export const infrastructureGroups = [
  { id: "essentials", title: "Essentials" },
  { id: "review", title: "Review and plan" },
  { id: "pools", title: "Managed pools" },
] as const;

export const infrastructureSections = [
  { id: "setup", label: "Guided setup", group: "essentials", ownerOnly: true },
  { id: "nodes", label: "Machines & engines", group: "essentials" },
  { id: "analytics", label: "History & alerts", group: "essentials" },
  { id: "readiness", label: "Production readiness", group: "review" },
  { id: "models", label: "Model management", group: "review" },
  { id: "replicas", label: "Replicas & routing", group: "pools" },
  { id: "placement", label: "Deploy a model", group: "pools" },
  { id: "autoscaling", label: "Scaling & capacity", group: "pools" },
  { id: "operations", label: "Operations & maintenance", group: "pools" },
] as const;

type InfrastructureSection = (typeof infrastructureSections)[number]["id"];

/** Pages that now live inside another page (and which tab of it), so older links still land on their content. */
const mergedSections: Record<string, { section: InfrastructureSection; tab?: string }> = {
  engines: { section: "nodes" },
  routing: { section: "replicas", tab: "routing" },
  activation: { section: "placement", tab: "activate" },
  rollout: { section: "placement", tab: "rollout" },
  scheduling: { section: "autoscaling", tab: "scheduling" },
  capacity: { section: "autoscaling", tab: "capacity" },
  topology: { section: "operations", tab: "cluster" },
  maintenance: { section: "operations", tab: "maintenance" },
  configuration: { section: "operations", tab: "configuration" },
};
export const resolveInfrastructureSection = (id?: string) =>
  (id && mergedSections[id]?.section) || id;
/** The tab an older link meant, when the link does not name one. */
export const legacyInfrastructureTab = (id?: string) => (id ? mergedSections[id]?.tab : undefined);

export function InfrastructurePanel({
  section,
  node,
  tab,
  generation,
  owner,
  onCatalogChange,
  onNavigate,
  onOpenNode,
  onTab,
}: {
  section?: InfrastructureSection;
  node?: string;
  tab?: string;
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  onNavigate: (section?: InfrastructureSection) => void;
  onOpenNode: (id?: string) => void;
  onTab: (id: string) => void;
}) {
  const props = { generation, owner };
  switch (section) {
    case "nodes":
      return (
        <MachinesPage
          {...props}
          node={node}
          onOpenNode={onOpenNode}
          onCatalogChange={onCatalogChange}
        />
      );
    case "readiness":
      return <ProductionReadinessPanel generation={generation} />;
    case "models":
      return <ModelManagementPanel {...props} onCatalogChange={onCatalogChange} />;
    case "replicas":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "replicas",
              label: "Replicas",
              hint: "The copies of a model that Queen starts, drains and sends requests to.",
              content: <ReplicaPanel {...props} onCatalogChange={onCatalogChange} />,
            },
            {
              id: "routing",
              label: "Routing",
              hint: "How requests are shared between replicas, and a preview before you change it.",
              content: <RoutingManagementPanel {...props} />,
            },
          ]}
        />
      );
    case "placement":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "plan",
              label: "1 Plan placement",
              hint: "Estimate how much memory a model needs and which machine fits it. Nothing is loaded.",
              content: <PlacementPlannerPanel {...props} />,
            },
            {
              id: "activate",
              label: "2 Activate",
              hint: "Bring a prepared replica into service once Queen has checked that it answers.",
              content: <ActivationWizardPanel {...props} />,
            },
            {
              id: "rollout",
              label: "3 Canary rollout",
              hint: "Send a small share of requests to a new replica before it takes over.",
              content: <RolloutPanel {...props} />,
            },
          ]}
        />
      );
    case "autoscaling":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "autoscaling",
              label: "Autoscaling",
              hint: "Add or remove standby replicas from routing as load changes.",
              content: <AutoscalingPanel {...props} />,
            },
            {
              id: "standby",
              label: "Warm standby",
              hint: "Which standby replicas are ready, and how much demand is expected next.",
              content: <WarmStandbyPanel />,
            },
            {
              id: "scheduling",
              label: "Scheduling",
              hint: "How requests are queued and prioritised when an engine is busy.",
              content: <WorkloadSchedulingPanel {...props} />,
            },
            {
              id: "capacity",
              label: "Capacity tests",
              hint: "Short synthetic tests that estimate how much load a replica can take.",
              content: <CapacityManagementPanel {...props} />,
            },
          ]}
        />
      );
    case "operations":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "operations",
              label: "Operations",
              hint: "Incidents and routing health. Read-only: nothing restarts or drains by itself.",
              content: <OperationsPanel {...props} />,
            },
            {
              id: "maintenance",
              label: "Maintenance",
              hint: "Restart replicas one at a time, each step confirmed by an owner.",
              content: <MaintenancePanel {...props} />,
            },
            {
              id: "cluster",
              label: "Cluster",
              hint: "Which machines serve which pools, and draining one before servicing it.",
              content: <ClusterPanel {...props} />,
            },
            {
              id: "configuration",
              label: "Configuration",
              hint: "Version the live admission settings and roll back to an earlier version.",
              content: <ConfigurationManagementPanel {...props} onChange={onCatalogChange} />,
            },
          ]}
        />
      );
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
  section?: "setup";
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  onNavigate: (section?: InfrastructureSection) => void;
}) {
  const { snapshot, error } = useNodeTelemetry(generation);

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

  if (!snapshot?.enabled) return telemetryNotice;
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
          <button type="button" className="primary" onClick={() => onNavigate("setup")}>
            Open setup wizard
          </button>
        </section>
      )}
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
