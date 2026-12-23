"use client";
import { useEffect, useRef, useState } from "react";
import { APIError, api } from "@/lib/api";
import { newRequestKey } from "@/lib/service-operations";
import { PageLink } from "./page-link";
import {
  ConfirmDialog,
  Empty,
  ErrorNote,
  Modal,
  PanelHeading,
  StatusPill,
  number,
  sentence,
} from "./ui";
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
  last_in_pool?: boolean;
  supervised?: boolean;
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
  /** What the person must accept before the action can be confirmed. */
  accept?: string;
  run: () => Promise<void>;
};

const startDescription = (r: Replica) =>
  `Queen runs the approved start command for ${r.id} on ${r.node}. ` +
  (r.supervised
    ? "Requests stay off. Queen checks the process, the model revision and the GPUs before you can resume it."
    : r.managed_profile
      ? "Requests stay off until you resume it. This profile has no status check, so Queen cannot tell which GPU it uses."
      : `This is an older static replica: it takes requests from ${r.pool} as soon as the command ends, and Queen cannot tell which GPU it uses.`);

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
  const [accepted, setAccepted] = useState(false);
  const [follow, setFollow] = useState("");
  const requestKeys = useRef<Record<string, string>>({});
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
    if (action === "resume") {
      void act(replica, action);
      return;
    }
    const label = sentence(action);
    const downtime = action === "drain" && !!replica.last_in_pool;
    setAccepted(false);
    setConfirmation({
      title: `${label} ${replica.id}?`,
      label,
      description: action === "start" ? startDescription(replica) : actionDescriptions[action],
      accept: downtime
        ? `No other replica in ${replica.pool} can serve this model. Requests for it will fail until one is ready.`
        : undefined,
      run: () => act(replica, action, downtime),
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

  async function act(replica: Replica, action: ReplicaAction, acceptDowntime = false) {
    setBusy(true);
    setActionError("");
    setFollow("");
    const intent = `${replica.id}/${action}`;
    const key = (requestKeys.current[intent] ??= newRequestKey());
    try {
      const result = await api<{ operation_id?: string }>(
        action === "benchmark"
          ? `/infrastructure/benchmarks/${encodeURIComponent(replica.id)}`
          : `/infrastructure/replicas/${encodeURIComponent(replica.id)}/${action}`,
        {
          method: "POST",
          ...(action !== "benchmark" && {
            body: JSON.stringify({ key, ...(acceptDowntime && { accept_downtime: true }) }),
          }),
        },
      );
      delete requestKeys.current[intent];
      if (result?.operation_id) setFollow(`${sentence(action)} of ${replica.id} was accepted.`);
    } catch (e) {
      // A refusal settles the request. A lost connection or a gateway error does not: the command may
      // have arrived, so a second try must be recognised as the same request.
      if (e instanceof APIError && e.status < 500) delete requestKeys.current[intent];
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
  const poolNameValid =
    !!providerDraft &&
    /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(providerDraft.name) &&
    pools.includes(providerDraft.pool);
  return (
    <section className="panel" aria-label="Model replicas">
      <PanelHeading
        title="Replicas"
        description="The running copies of a model in each pool, and the profiles that can add more."
      >
        {owner && pools.length > 0 && (
          <button
            type="button"
            disabled={busy}
            onClick={() => setProviderDraft({ pool: pools[0], name: "" })}
          >
            Create pool provider
          </button>
        )}
      </PanelHeading>
      <ErrorNote error={error} />
      <ErrorNote error={actionError} />
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      {follow && (
        <p role="status" className="notice">
          {follow}{" "}
          <PageLink to={{ section: "operations", tab: "operations" }}>
            Follow it in Operations
          </PageLink>
        </p>
      )}

      <div className="settings-body fill">
        <h3>Replicas in pools</h3>
        {!replicas && <p role="status">Loading model replicas…</p>}
        {!error && replicas?.length === 0 && (
          <Empty title="No replica pools configured">
            Pools come from the infrastructure controller&apos;s configuration. A deployment profile
            below adds a replica to one.
          </Empty>
        )}
        {replicas && replicas.length > 0 && (
          <div className="replica-grid">
            {replicas.map((r) => (
              <article className="resource" key={r.id} aria-label={`Replica ${r.id}`}>
                <header className="resource-head">
                  <h3>{r.id}</h3>
                  <span className="chip">{r.pool}</span>
                  <StatusPill
                    state={r.state === "active" ? (r.ready ? "online" : "degraded") : r.state}
                    label={sentence(r.state)}
                  />
                </header>
                <p className="hint">
                  on {r.node} · {r.engine ?? "vllm"}
                </p>
                <dl className="facts compact">
                  <div>
                    <dt>Engine</dt>
                    <dd>{r.ready ? "Ready" : "Not ready"}</dd>
                  </div>
                  <div>
                    <dt>In flight</dt>
                    <dd>{r.in_flight}</dd>
                  </div>
                  <div>
                    <dt>Weight</dt>
                    <dd>{r.weight ?? 1}</dd>
                  </div>
                  <div>
                    <dt>Capacity</dt>
                    <dd>{r.max_in_flight || "Unlimited"}</dd>
                  </div>
                </dl>
                <p className="chips">
                  {r.models.length ? (
                    r.models.map((model) => (
                      <span className="chip mono" key={model}>
                        {model}
                      </span>
                    ))
                  ) : (
                    <span className="hint">No model discovered yet</span>
                  )}
                  {r.benchmarking && <span className="chip">Benchmarking</span>}
                  {r.activation_owned && <span className="chip">Activation wizard owns it</span>}
                  {r.cordoned && <span className="chip">Machine cordoned</span>}
                </p>
                <EngineCapabilityStatus capabilities={r.capabilities} />
                {r.metrics && (
                  <p className="hint">
                    Running {number(r.metrics.running_requests)} · waiting{" "}
                    {number(r.metrics.waiting_requests)} · {engineCacheLabel(r.engine)}{" "}
                    {number(
                      r.metrics.kv_cache_ratio == null ? null : r.metrics.kv_cache_ratio * 100,
                      "%",
                    )}{" "}
                    · generated tokens {number(r.metrics.generated_tokens_total)}
                  </p>
                )}
                <ErrorNote error={r.error ?? ""} />
                {owner && (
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
                )}
              </article>
            ))}
          </div>
        )}
      </div>

      <div className="settings-body fill">
        <h3>Deployment profiles</h3>
        <p className="hint">
          Prepared launch settings for a machine. Registering one adds its replica to the pool as
          drained; nothing starts by itself, and no shell command, package or container can be
          submitted here.
        </p>
        <ErrorNote error={registryError} />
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
        {deployments?.profiles.length ? (
          <div className="replica-grid">
            {deployments.profiles.map((profile) => (
              <article className="resource" key={profile.id} aria-label={`Profile ${profile.id}`}>
                <header className="resource-head">
                  <h3>{profile.id}</h3>
                  <span className="chip">{profile.engine}</span>
                  <StatusPill state={profile.state} label={sentence(profile.state)} />
                </header>
                <p className="mono alias-target">{profile.origin}</p>
                <dl className="facts compact">
                  <div>
                    <dt>Machine</dt>
                    <dd>{profile.node}</dd>
                  </div>
                  <div>
                    <dt>Pool</dt>
                    <dd>{profile.pool}</dd>
                  </div>
                  <div>
                    <dt>Weight</dt>
                    <dd>{profile.weight}</dd>
                  </div>
                  <div>
                    <dt>Capacity</dt>
                    <dd>{profile.max_in_flight || "Unlimited"}</dd>
                  </div>
                  <div>
                    <dt>Start script</dt>
                    <dd>{profile.can_start ? "Yes" : "No"}</dd>
                  </div>
                  <div>
                    <dt>Managed stop</dt>
                    <dd>{profile.can_stop ? "Configured" : "Unavailable"}</dd>
                  </div>
                </dl>
                {owner && (
                  <div className="actions">
                    <button
                      type="button"
                      disabled={busy || (profile.registered && !profile.can_remove)}
                      onClick={() => requestDeployment(profile)}
                    >
                      {profile.registered ? "Unregister replica" : "Register replica"}
                    </button>
                  </div>
                )}
              </article>
            ))}
          </div>
        ) : null}
        {registry.length > 0 && (
          <p className="hint">
            Engine adapters:{" "}
            {registry
              .map((e) => e.name + (e.metric_contract ? "" : " (health and discovery only)"))
              .join(" · ")}
          </p>
        )}
      </div>

      {providerDraft && owner && (
        <Modal
          title="Create pool provider"
          description="Route through Fleet using a separate routing credential. Existing direct aliases are never moved automatically."
          busy={busy}
          onClose={() => setProviderDraft(null)}
          footer={
            <>
              <button type="button" disabled={busy} onClick={() => setProviderDraft(null)}>
                Cancel
              </button>
              <button
                type="submit"
                form="pool-provider-form"
                className="primary"
                disabled={busy || !poolNameValid}
              >
                Save pool provider
              </button>
            </>
          }
        >
          <ErrorNote error={actionError} />
          <form
            id="pool-provider-form"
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
            <p>Discovered model IDs: {modelIDs(providerDraft.pool).join(" · ") || "None yet"}</p>
          </form>
        </Modal>
      )}
      {confirmation && (
        <ConfirmDialog
          title={confirmation.title}
          confirmLabel={confirmation.label}
          confirmDisabled={!!confirmation.accept && !accepted}
          onConfirm={() => {
            setConfirmation(null);
            void confirmation.run();
          }}
          onCancel={() => setConfirmation(null)}
        >
          <p>{confirmation.description}</p>
          {confirmation.accept && (
            <label className="checkbox">
              <input
                type="checkbox"
                checked={accepted}
                onChange={(e) => setAccepted(e.target.checked)}
              />
              {confirmation.accept}
            </label>
          )}
        </ConfirmDialog>
      )}
    </section>
  );
}
