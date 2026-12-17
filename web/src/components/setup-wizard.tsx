"use client";

import { useEffect, useState, type ReactNode } from "react";
import { api } from "@/lib/api";
import { NodeRegistryPanel } from "./node-registry";
import { EngineManagementPanel } from "./engine-management";
import { RoutingManagementPanel } from "./routing-management";
import { ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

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
type Confirmation = {
  title: string;
  label: string;
  cancelLabel?: string;
  description: string;
  run: () => void;
};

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

function Body({ children }: { children: ReactNode }) {
  return <div className="settings-body fill">{children}</div>;
}

function ConfirmationDialog({
  confirmation,
  busy,
  onClose,
}: {
  confirmation: Confirmation | null;
  busy: boolean;
  onClose: () => void;
}) {
  if (!confirmation) return null;
  return (
    <ConfirmDialog
      title={confirmation.title}
      confirmLabel={confirmation.label}
      cancelLabel={confirmation.cancelLabel}
      busy={busy}
      onCancel={onClose}
      onConfirm={() => {
        onClose();
        confirmation.run();
      }}
    >
      <p>{confirmation.description}</p>
    </ConfirmDialog>
  );
}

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
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);

  const validName = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name);

  function requestPoolProvider() {
    if (!profile || !preview || busy || !validName) return;
    // All mutations remain separate, owner-authorized operations; the server
    // independently checks pool inventory, route credential and name conflicts.
    setConfirmation({
      title: `Create provider ${name}?`,
      label: "Create provider",
      description: `Create one new Queen provider for pool ${profile.pool}? Existing aliases will not be moved.`,
      run: () => void createPoolProvider(profile, preview),
    });
  }

  async function createPoolProvider(target: Profile, selected: RoutePreview) {
    setBusy(true);
    setError("");
    try {
      await api("/infrastructure/pool-providers/" + encodeURIComponent(name), {
        method: "PUT",
        body: JSON.stringify({ pool: target.pool }),
      });
      setResult({ provider: name, model: selected.model, pool: target.pool });
      onCatalogChange();
      setStage(4);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  function close() {
    if (result || stage === 0) {
      onClose();
      return;
    }
    setConfirmation({
      title: "Leave setup?",
      label: "Leave setup",
      cancelLabel: "Stay",
      description:
        "Changes already saved remain in Queen; pending requests may still finish. Unsaved fields will be discarded.",
      run: onClose,
    });
  }

  return (
    <section className="panel stack" aria-label="Infrastructure setup wizard">
      <PanelHeading
        title="Infrastructure setup wizard"
        description="Each confirmed change is saved separately. Leaving the wizard never rolls back saved resources. No engine is installed, started or stopped by setup."
      >
        <button type="button" disabled={busy} onClick={close}>
          {result ? "Close wizard" : "Exit wizard"}
        </button>
      </PanelHeading>
      <Body>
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
      </Body>
      {stage === 0 && (
        <Body>
          <fieldset className="stack">
            <legend>How should Queen connect?</legend>
            <div className="option">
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
              <p className="hint">
                This path does not use Fleet admission, replica lifecycle, drain or routing
                policies. Do not use it for managed engines.
              </p>
            </div>
            <div className="option">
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
              <p className="hint">
                Requires dedicated configured endpoints, the deployment registry and a separate
                routing token. Monitoring-only nodes cannot become managed profiles from the UI.
              </p>
            </div>
          </fieldset>
          <div className="actions">
            <button type="button" className="primary" onClick={() => setStage(1)}>
              Start setup
            </button>
          </div>
        </Body>
      )}
      {mode === "direct" && stage === 1 && (
        <>
          <Body>
            <p>
              Choose an existing node or add a monitoring-only compute node using its independently
              verified SSH fingerprint.
            </p>
          </Body>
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
          <Body>
            <p>
              Selected node: <strong>{node}</strong>. Test and register an inference engine, then
              select an exact advertised model and explicitly create (or reuse) an alias.
            </p>
          </Body>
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
          <Body>
            <p>
              Profile: {profile.id} · node: {profile.node} · pool: {profile.pool}. Keep the current
              routing policy or make an explicit revision-checked edit, then preview an exact model
              ID. Preview is read-only and not a reservation.
            </p>
          </Body>
          <RoutingManagementPanel
            generation={generation}
            owner
            setupPool={profile.pool}
            onSetupPreview={(model, selected) => {
              setPreview({ model, selected });
              setStage(3);
            }}
          />
          <Body>
            <div className="actions">
              <button
                type="button"
                onClick={() => {
                  setProfile(null);
                  setStage(1);
                }}
              >
                Return to replica selection
              </button>
            </div>
          </Body>
        </>
      )}
      {mode === "pool" && stage === 3 && profile && preview && (
        <Body>
          <p>
            Pool: <strong>{profile.pool}</strong> · model: {preview.model} · preview selected:{" "}
            {preview.selected}. Availability may have changed.
          </p>
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              requestPoolProvider();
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
            <ErrorNote error={error} />
            <div className="actions">
              <button type="submit" className="primary" disabled={busy || !validName}>
                Save pool provider
              </button>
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
            </div>
          </form>
        </Body>
      )}
      {result && (
        <Body>
          <div role="status" className="notice">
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
        </Body>
      )}
      <ConfirmationDialog
        confirmation={confirmation}
        busy={busy}
        onClose={() => setConfirmation(null)}
      />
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
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);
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
  function requestAction(action: "register" | "resume") {
    if (!profile || busy || !inventory?.enabled) return;
    if (action === "register" && profile.registered) return;
    if (action === "resume" && (!profile.registered || !ready || replica?.state !== "drained"))
      return;
    setConfirmation(
      action === "register"
        ? {
            title: `Register ${profile.id}?`,
            label: "Register replica",
            description: `Register ${profile.id} as drained? No engine command will run.`,
            run: () => void act(profile, action),
          }
        : {
            title: `Resume ${profile.id}?`,
            label: "Resume replica",
            description: `Resume ${profile.id}? This enables new pool requests if the controller's readiness and safety checks pass.`,
            run: () => void act(profile, action),
          },
    );
  }
  async function act(target: Profile, action: "register" | "resume") {
    setBusy(true);
    setActionError("");
    try {
      await api(
        action === "register"
          ? "/infrastructure/deployment-profiles/" + encodeURIComponent(target.id)
          : "/infrastructure/replicas/" + encodeURIComponent(target.id) + "/resume",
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
    <Body>
      <p>
        Choose a dedicated profile configured by the operator. This binds the node, engine and pool
        together; no custom command or origin can be supplied here.
      </p>
      <ErrorNote error={error} />
      <ErrorNote error={actionError} />
      {!inventory && !error && (
        <p role="status" className="hint">
          Loading deployment inventory…
        </p>
      )}
      {inventory && (!inventory.enabled || !inventory.profiles.length) && (
        <p className="hint">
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
            <code className="mono">{profile.origin}</code>
          </p>
          {!profile.registered ? (
            <div className="actions">
              <button type="button" disabled={busy} onClick={() => requestAction("register")}>
                Register drained replica
              </button>
            </div>
          ) : (
            <>
              <p>
                Replica: {replica?.state ?? "Awaiting inventory"} ·{" "}
                {ready ? "Engine ready" : "Waiting for ready engine and models"}
              </p>
              <p>Discovered model IDs: {replica?.models.join(" · ") || "None yet"}</p>
              <p className="hint">
                Ensure the engine is already running. A cordoned, benchmarking, stopped or unready
                replica cannot be admitted by the wizard.
              </p>
              <div className="actions">
                {replica?.state !== "active" && (
                  <button
                    type="button"
                    disabled={busy || !ready || replica?.state !== "drained"}
                    onClick={() => requestAction("resume")}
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
              </div>
            </>
          )}
        </>
      )}
      <ConfirmationDialog
        confirmation={confirmation}
        busy={busy}
        onClose={() => setConfirmation(null)}
      />
    </Body>
  );
}
