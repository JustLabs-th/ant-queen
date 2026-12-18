"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, Empty, ErrorNote, PanelHeading, StatusPill, number, sentence } from "./ui";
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

export function ReplicaPanel({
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
