"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { NodeRegistryPanel } from "./node-registry";
import { EngineManagementPanel } from "./engine-management";
import { RoutingManagementPanel } from "./routing-management";

type Profile = {
  id: string;
  node: string;
  pool: string;
  engine: string;
  origin: string;
  registered: boolean;
};
type Replica = {
  id: string;
  node: string;
  pool: string;
  state: string;
  ready: boolean;
  models: string[];
  cordoned?: boolean;
  benchmarking?: boolean;
};
type Sample = { id: string; status: string; error?: string; gpus: { name: string }[] };
type Props = {
  generation: number;
  samples: Sample[];
  onCatalogChange: () => void;
  onClose: () => void;
};
type Mode = "direct" | "pool";
type RoutePreview = { model: string; selected: string };
type Result = { provider: string; model: string; alias?: string; pool?: string };

const steps = {
  direct: ["Choose connection", "Compute node", "Engine & model alias", "Review"],
  pool: [
    "Choose connection",
    "Profile & replica readiness",
    "Routing policy & preview",
    "Pool provider",
    "Review",
  ],
};

export function InfrastructureSetupWizard({
  generation,
  samples,
  onCatalogChange,
  onClose,
}: Props) {
  const [mode, setMode] = useState<Mode>("direct");
  const [stage, setStage] = useState(0);
  const [node, setNode] = useState("");
  const [profile, setProfile] = useState<Profile | null>(null);
  const [preview, setPreview] = useState<RoutePreview | null>(null);
  const [result, setResult] = useState<Result | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function createPoolProvider() {
    if (!profile || !preview || busy || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name)) return;
    // All mutations remain separate, owner-authorized operations; the server
    // independently checks pool inventory, route credential and name conflicts.
    if (
      !window.confirm(
        `Create one new Queen provider for pool ${profile.pool}? Existing aliases will not be moved.`,
      )
    )
      return;
    setBusy(true);
    setError("");
    try {
      await api("/infrastructure/pool-providers/" + encodeURIComponent(name), {
        method: "PUT",
        body: JSON.stringify({ pool: profile.pool }),
      });
      setResult({ provider: name, model: preview.model, pool: profile.pool });
      onCatalogChange();
      setStage(4);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  function close() {
    if (
      result ||
      stage === 0 ||
      window.confirm(
        "Leave setup? Changes already saved remain in Queen; pending requests may still finish. Unsaved fields will be discarded.",
      )
    )
      onClose();
  }

  return (
    <section className="panel stack" aria-label="Infrastructure setup wizard">
      <div className="side-head">
        <h2>Infrastructure setup wizard</h2>
        <button type="button" disabled={busy} onClick={close}>
          {result ? "Close wizard" : "Exit wizard"}
        </button>
      </div>
      <p>
        Step {stage + 1} of {steps[mode].length}: <strong>{steps[mode][stage]}</strong>
      </p>
      <ol aria-label="Setup progress">
        {steps[mode].map((label, i) => (
          <li key={label} aria-current={i === stage ? "step" : undefined}>
            {label}
            {i < stage ? " — done" : i === stage ? " — current" : ""}
          </li>
        ))}
      </ol>
      <p>
        Each confirmed change is saved separately. Leaving the wizard never rolls back saved
        resources. No engine is installed, started or stopped by setup.
      </p>
      {stage === 0 && (
        <>
          <fieldset>
            <legend>How should Queen connect?</legend>
            <label>
              <input
                type="radio"
                name="setup-mode"
                checked={mode === "direct"}
                onChange={() => setMode("direct")}
              />{" "}
              Direct engine — register an already-running engine, discover a model and create an
              alias.
            </label>
            <p>
              This path does not use Fleet admission, replica lifecycle, drain or routing policies.
              Do not use it for managed engines.
            </p>
            <label>
              <input
                type="radio"
                name="setup-mode"
                checked={mode === "pool"}
                onChange={() => setMode("pool")}
              />{" "}
              Managed pool — use an operator-configured deployment profile, register a drained
              replica, verify routing and create a pool provider.
            </label>
            <p>
              Requires dedicated configured endpoints, the deployment registry and a separate
              routing token. Monitoring-only nodes cannot become managed profiles from the UI.
            </p>
          </fieldset>
          <button type="button" className="primary" onClick={() => setStage(1)}>
            Start setup
          </button>
        </>
      )}
      {mode === "direct" && stage === 1 && (
        <>
          <p>
            Choose an existing node or add a monitoring-only compute node using its independently
            verified SSH fingerprint.
          </p>
          <NodeRegistryPanel
            generation={generation}
            owner
            samples={samples}
            onSetupNode={(id) => {
              setNode(id);
              setStage(2);
            }}
          />
        </>
      )}
      {mode === "direct" && stage === 2 && (
        <>
          <p>
            Selected node: <strong>{node}</strong>. Test and register an inference engine, then
            select an exact advertised model and explicitly create (or reuse) an alias.
          </p>
          <EngineManagementPanel
            generation={generation}
            owner
            setupNode={node}
            onCatalogChange={onCatalogChange}
            onSetupAlias={(provider, model, alias) => {
              setResult({ provider, model, alias });
              setStage(3);
            }}
          />
        </>
      )}
      {mode === "pool" && stage === 1 && (
        <ManagedReplicaStep
          generation={generation}
          onContinue={(p) => {
            setProfile(p);
            setStage(2);
          }}
        />
      )}
      {mode === "pool" && stage === 2 && profile && (
        <>
          <p>
            Profile: {profile.id} · node: {profile.node} · pool: {profile.pool}. Keep the current
            routing policy or make an explicit revision-checked edit, then preview an exact model
            ID. Preview is read-only and not a reservation.
          </p>
          <RoutingManagementPanel
            generation={generation}
            owner
            setupPool={profile.pool}
            onSetupPreview={(model, selected) => {
              setPreview({ model, selected });
              setStage(3);
            }}
          />
          <button
            type="button"
            onClick={() => {
              setProfile(null);
              setStage(1);
            }}
          >
            Return to replica selection
          </button>
        </>
      )}
      {mode === "pool" && stage === 3 && profile && preview && (
        <>
          <p>
            Pool: <strong>{profile.pool}</strong> · model: {preview.model} · preview selected:{" "}
            {preview.selected}. Availability may have changed.
          </p>
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              void createPoolProvider();
            }}
          >
            <label className="field">
              Pool provider name
              <input
                value={name}
                disabled={busy}
                onChange={(e) => setName(e.target.value)}
                required
                maxLength={64}
                placeholder="coding-pool"
              />
            </label>
            {error && (
              <p role="alert" className="error">
                {error}
              </p>
            )}
            <button
              type="submit"
              className="primary"
              disabled={busy || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name)}
            >
              Save pool provider
            </button>
          </form>
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setPreview(null);
              setError("");
              setStage(2);
            }}
          >
            Return to routing preview
          </button>
        </>
      )}
      {result && (
        <div role="status">
          <h3>
            {result.alias
              ? "Direct provider and alias ready in catalog"
              : "Managed pool provider created"}
          </h3>
          <p>
            Provider: {result.provider} · Exact model ID: {result.model}
          </p>
          {result.alias ? (
            <p>
              Queen alias: {result.alias}. Direct routing bypasses Fleet; no replica was created.
            </p>
          ) : (
            <p>
              Pool: {result.pool}. Routing preview succeeded earlier; this is not proof of current
              readiness. Next, create a new alias or deliberately remap one in{" "}
              <a href="/admin?view=models">Models</a> using this provider and exact model ID. No
              alias was overwritten or automatically created.
            </p>
          )}
          <p>
            Grant access explicitly in <a href="/admin?view=policies">Policies</a> or API keys
            before client use. No generation request was sent, and existing model access was not
            changed.
          </p>
        </div>
      )}
    </section>
  );
}

function ManagedReplicaStep({
  generation,
  onContinue,
}: {
  generation: number;
  onContinue: (profile: Profile) => void;
}) {
  const [inventory, setInventory] = useState<{
    enabled: boolean;
    profiles: Profile[];
    replicas: Replica[];
  } | null>(null);
  const [selected, setSelected] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        const [profiles, replicas] = await Promise.all([
          api<{ enabled: boolean; profiles: Profile[] }>("/infrastructure/deployment-profiles", {
            signal: c.signal,
          }),
          api<Replica[]>("/infrastructure/replicas", { signal: c.signal }),
        ]);
        if (!Array.isArray(profiles.profiles) || !Array.isArray(replicas))
          throw new Error("Invalid deployment inventory");
        if (!c.signal.aborted) {
          setInventory({ ...profiles, replicas });
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setInventory(null);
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
  }, [generation, revision]);

  const profile = inventory?.profiles.find((p) => p.id === selected);
  const replica = inventory?.replicas.find(
    (r) => r.id === selected && r.pool === profile?.pool && r.node === profile?.node,
  );
  const ready =
    !!replica?.ready && replica.models.length > 0 && !replica.cordoned && !replica.benchmarking;
  async function act(action: "register" | "resume") {
    if (!profile || busy || !inventory?.enabled) return;
    if (action === "register" && profile.registered) return;
    if (action === "resume" && (!profile.registered || !ready || replica?.state !== "drained"))
      return;
    if (
      !window.confirm(
        action === "register"
          ? `Register ${profile.id} as drained? No engine command will run.`
          : `Resume ${profile.id}? This enables new pool requests if the controller's readiness and safety checks pass.`,
      )
    )
      return;
    setBusy(true);
    setActionError("");
    try {
      await api(
        action === "register"
          ? "/infrastructure/deployment-profiles/" + encodeURIComponent(profile.id)
          : "/infrastructure/replicas/" + encodeURIComponent(profile.id) + "/resume",
        { method: action === "register" ? "PUT" : "POST" },
      );
    } catch (e) {
      setActionError(String(e));
    } finally {
      setInventory(null);
      setBusy(false);
      setRevision((v) => v + 1);
    }
  }
  return (
    <div className="stack">
      <p>
        Choose a dedicated profile configured by the operator. This binds the node, engine and pool
        together; no custom command or origin can be supplied here.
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
      {!inventory && !error && <p role="status">Loading deployment inventory…</p>}
      {inventory && (!inventory.enabled || !inventory.profiles.length) && (
        <p>
          No enabled deployment profiles. Configure the deployment registry and dedicated profile in
          the infrastructure controller (see docs/infrastructure.md), or use direct mode for an
          unmanaged engine.
        </p>
      )}
      {inventory?.enabled && inventory.profiles.length > 0 && (
        <label className="field">
          Deployment profile
          <select
            disabled={busy}
            value={selected}
            onChange={(e) => {
              setSelected(e.target.value);
              setActionError("");
            }}
          >
            <option value="">Select a profile…</option>
            {inventory.profiles.map((p) => (
              <option key={p.id} value={p.id}>
                {p.id} — {p.node} / {p.engine} / {p.pool}
              </option>
            ))}
          </select>
        </label>
      )}
      {profile && inventory?.enabled && (
        <>
          <p>
            Node: {profile.node} · Engine: {profile.engine} · Pool: {profile.pool} ·{" "}
            <code>{profile.origin}</code>
          </p>
          {!profile.registered ? (
            <button type="button" disabled={busy} onClick={() => void act("register")}>
              Register drained replica
            </button>
          ) : (
            <>
              <p>
                Replica: {replica?.state ?? "Awaiting inventory"} ·{" "}
                {ready ? "Engine ready" : "Waiting for ready engine and models"}
              </p>
              <p>Discovered model IDs: {replica?.models.join(" · ") || "None yet"}</p>
              <p>
                Ensure the engine is already running. A cordoned, benchmarking, stopped or unready
                replica cannot be admitted by the wizard.
              </p>
              {replica?.state !== "active" && (
                <button
                  type="button"
                  disabled={busy || !ready || replica?.state !== "drained"}
                  onClick={() => void act("resume")}
                >
                  Resume ready replica
                </button>
              )}
              <button
                type="button"
                className="primary"
                disabled={busy || !ready || replica?.state !== "active"}
                onClick={() => onContinue(profile)}
              >
                Continue to routing
              </button>
            </>
          )}
        </>
      )}
    </div>
  );
}
