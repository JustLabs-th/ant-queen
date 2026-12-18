"use client";

import { useEffect, useState, type ReactNode } from "react";
import { api } from "@/lib/api";
import { useMachines } from "./machines-data";
import { NodeCard } from "./node-card";
import { NodeEditor } from "./node-editor";
import { PageActions } from "./page-actions";
import { EngineManagementPanel } from "./engine-management";
import { RoutingManagementPanel } from "./routing-management";
import { ConfirmDialog, Empty, ErrorNote } from "./ui";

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
type Props = {
  generation: number;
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
  direct: ["Choose connection", "Choose a machine", "Engine & model alias", "Review"],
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

/** The steps of the wizard as a row: finished ones ticked, the current one marked, the rest numbered. */
function Stepper({ labels, current }: { labels: string[]; current: number }) {
  return (
    <ol className="stepper" aria-label="Setup progress">
      {labels.map((label, i) => (
        <li
          key={label}
          data-state={i < current ? "done" : i === current ? "current" : "todo"}
          aria-current={i === current ? "step" : undefined}
        >
          <span className="step-mark" aria-hidden="true">
            {i < current ? "✓" : i + 1}
          </span>
          <span>{label}</span>
        </li>
      ))}
    </ol>
  );
}

const choices: { mode: Mode; title: string; lead: string; fits: string; needs: string }[] = [
  {
    mode: "direct",
    title: "Direct engine",
    lead: "Register an engine that is already running, discover its model and create an alias.",
    fits: "One engine, or engines you start yourself. The usual choice.",
    needs: "A machine Queen can read over SSH, and the engine's address and key.",
  },
  {
    mode: "pool",
    title: "Managed pool",
    lead: "Use a deployment profile, register a drained replica, verify routing and create a pool provider.",
    fits: "Several replicas of one model that Queen drains and routes between.",
    needs: "Dedicated configured endpoints, the deployment registry and a separate routing token.",
  },
];

/** Step 2 of a direct setup: pick the machine the engine runs on, or add one. */
function MachineStep({ generation, onPick }: { generation: number; onPick: (id: string) => void }) {
  const [revision, setRevision] = useState(0);
  const [adding, setAdding] = useState(false);
  const { machines, samples, engines, registry, registryError } = useMachines(generation, revision);
  return (
    <div className="panel stack">
      <Body>
        <p>
          Choose the machine the engine runs on, or add one. A new machine is checked over SSH with
          its independently verified fingerprint, and only its CPU, memory and GPU are read.
        </p>
        <ErrorNote error={registryError ? `Node inventory unavailable: ${registryError}` : ""} />
        {registry && !registry.enabled && (
          <p className="hint">
            Node registry is disabled. Set the operator-owned node_registry_path and
            node_registry_cidrs to add machines here; machines from the config can still be chosen.
          </p>
        )}
        {registry?.enabled && (
          <div className="actions">
            <button type="button" className="primary" onClick={() => setAdding(true)}>
              Add node
            </button>
          </div>
        )}
        {machines.length > 0 ? (
          <div className="node-grid">
            {machines.map((m) => (
              <NodeCard
                key={m.id}
                machine={m}
                sample={samples.find((s) => s.id === m.id)}
                engines={engines[m.id] ?? []}
                href="#"
                action="use this machine"
                onOpen={() => onPick(m.id)}
              />
            ))}
          </div>
        ) : (
          registry && <Empty title="No machines yet">Add the first one with Add node.</Empty>
        )}
      </Body>
      {adding && (
        <NodeEditor
          onClose={() => setAdding(false)}
          onSaved={(saved) => {
            setAdding(false);
            setRevision((n) => n + 1);
            onPick(saved.id);
          }}
        />
      )}
    </div>
  );
}

/** What was created, and what to do next; nothing here has sent a request to the model. */
function SetupResult({ result }: { result: Result }) {
  const next = [
    {
      title: "Let people use it",
      detail: (
        <>
          Grant access explicitly in <a href="/admin?view=policies">Policies</a> or API keys before
          client use. Existing model access was not changed.
        </>
      ),
    },
    {
      title: "Try it",
      detail: (
        <>
          No generation request was sent. Open the <a href="/admin?view=playground">Playground</a>{" "}
          and ask the alias a question.
        </>
      ),
    },
    {
      title: "Check it is ready",
      detail: (
        <>
          <a href="/admin?view=infrastructure&section=readiness">Production readiness</a> lists what
          Queen can verify and what is still yours to confirm.
        </>
      ),
    },
  ];
  return (
    <section className="panel setup-result" role="status" aria-label="Setup result">
      <div className="verdict-body">
        <h2>
          {result.alias
            ? "Direct provider and alias ready in catalog"
            : "Managed pool provider created"}
        </h2>
        <p>
          Provider: {result.provider} · Exact model ID: {result.model}
        </p>
        {result.alias ? (
          <p>Queen alias: {result.alias}. Direct routing bypasses Fleet; no replica was created.</p>
        ) : (
          <p>
            Pool: {result.pool}. Routing preview succeeded earlier; this is not proof of current
            readiness. Next, create a new alias or deliberately remap one in{" "}
            <a href="/admin?view=models">Models</a> using this provider and exact model ID. No alias
            was overwritten or automatically created.
          </p>
        )}
      </div>
      <ol className="steps">
        {next.map((step, i) => (
          <li key={step.title}>
            <span className="step-mark" aria-hidden="true">
              {i + 1}
            </span>
            <div>
              <strong>{step.title}</strong>
              <p>{step.detail}</p>
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}

export function InfrastructureSetupWizard({ generation, onCatalogChange, onClose }: Props) {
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
    <section className="wizard" aria-label="Infrastructure setup wizard">
      <PageActions>
        <button type="button" disabled={busy} onClick={close}>
          {result ? "Close wizard" : "Exit wizard"}
        </button>
      </PageActions>
      <Stepper labels={steps[mode]} current={result ? steps[mode].length - 1 : stage} />
      <p className="hint">
        Each confirmed change is saved separately. Leaving the wizard never rolls back saved
        resources. No engine is installed, started or stopped by setup.
      </p>
      {stage === 0 && (
        <div className="panel stack">
          <Body>
            <fieldset className="stack choices">
              <legend>How should Queen connect?</legend>
              {choices.map((choice) => (
                <label className="choice" key={choice.mode} data-selected={mode === choice.mode}>
                  <input
                    type="radio"
                    name="setup-mode"
                    checked={mode === choice.mode}
                    onChange={() => setMode(choice.mode)}
                  />
                  <span>
                    <strong>{choice.title}</strong>
                    <span>{choice.lead}</span>
                    <small>Good for: {choice.fits}</small>
                    <small>Needs: {choice.needs}</small>
                  </span>
                </label>
              ))}
            </fieldset>
            <div className="actions">
              <button type="button" className="primary" onClick={() => setStage(1)}>
                Start setup
              </button>
            </div>
          </Body>
        </div>
      )}
      {mode === "direct" && stage === 1 && (
        <MachineStep
          generation={generation}
          onPick={(id) => {
            setNode(id);
            setStage(2);
          }}
        />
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
        <div className="panel stack">
          <ManagedReplicaStep
            generation={generation}
            onContinue={(p) => {
              setProfile(p);
              setStage(2);
            }}
          />
        </div>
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
        <div className="panel stack">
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
        </div>
      )}
      {result && <SetupResult result={result} />}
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
