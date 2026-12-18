"use client";
import { useEffect, useState, type ReactNode } from "react";
import { api, type Catalog, type Policy } from "@/lib/api";
import { reachableAliases } from "@/lib/setup-progress";
import { hrefWith } from "@/lib/url-state";
import { useMachines } from "./machines-data";
import { NodeCard } from "./node-card";
import { PageActions } from "./page-actions";
import { Empty, ErrorNote, PanelHeading } from "./ui";

type Analytics = { enabled: boolean; alerts: { state: string }[] };

/** One read of an endpoint when the page opens. A failure is quiet: the tile says "unknown". */
function useRead<T>(path: string, generation: number) {
  const [data, setData] = useState<T | null>(null);
  useEffect(() => {
    const c = new AbortController();
    setData(null);
    void api<T>(path, { signal: c.signal })
      .then((value) => !c.signal.aborted && setData(value))
      .catch(() => undefined);
    return () => c.abort();
  }, [path, generation]);
  return data;
}

type Step = { title: string; detail: string; done?: boolean; action?: ReactNode };

/**
 * The Infrastructure start page: how the fleet is doing, what is left to set up and the machines.
 * It reads only; every change is made on the page it links to.
 */
export function InfrastructureOverview({
  generation,
  owner,
  onNavigate,
  onOpenNode,
}: {
  generation: number;
  owner: boolean;
  onNavigate: (section?: string) => void;
  onOpenNode: (id?: string) => void;
}) {
  const { machines, samples, engines, snapshot, telemetryError } = useMachines(generation);
  const catalog = useRead<Catalog>("/models", generation);
  const analytics = useRead<Analytics>("/infrastructure/analytics", generation);
  const policies = useRead<Policy[]>("/policies", generation);

  const online = samples.filter((s) => s.status === "online").length;
  const engineCount = Object.values(engines).reduce((sum, list) => sum + list.length, 0);
  const aliasCount = catalog ? Object.keys(catalog.models ?? {}).length : null;
  const firing = analytics?.enabled
    ? analytics.alerts.filter((a) => a.state === "firing").length
    : 0;
  const first = machines[0];
  // Known only once policies have loaded; until then the step is neither ticked nor next.
  const reachable =
    catalog && Array.isArray(policies)
      ? reachableAliases(
          catalog.models ?? {},
          Object.values(engines).flatMap((list) => list.map((e) => e.name)),
          policies,
        )
      : null;

  const go = (section: string, label: string, primary = false) => (
    <a
      className={primary ? "button primary" : "button"}
      href={hrefWith({ section, node: null, tab: null })}
      onClick={(e) => {
        e.preventDefault();
        onNavigate(section);
      }}
    >
      {label}
    </a>
  );
  const steps: Step[] = [
    {
      title: "Add a machine",
      detail: "Tell Queen which GPU server to watch. It only reads CPU, memory and GPU over SSH.",
      done: machines.length > 0,
      action: go("nodes", machines.length ? "See machines" : "Add a machine", !machines.length),
    },
    {
      title: "Register an engine on it",
      detail: "Point Queen at the engine that already runs on that machine.",
      done: engineCount > 0,
      action: first ? (
        <a
          className={engineCount ? "button" : "button primary"}
          href={hrefWith({ section: "nodes", node: first.id })}
          onClick={(e) => {
            e.preventDefault();
            onOpenNode(first.id);
          }}
        >
          {engineCount ? "See engines" : "Add an engine"}
        </a>
      ) : undefined,
    },
    {
      title: "Give its model a name",
      detail: "Clients ask for a name such as qwen4-35b, never for the engine itself.",
      done: !!aliasCount && engineCount > 0,
      action: go(
        "models",
        aliasCount ? "See aliases" : "Name a model",
        engineCount > 0 && !aliasCount,
      ),
    },
    {
      title: "Let people use it",
      detail: reachable?.length
        ? `A policy allows ${reachable.join(", ")}.`
        : "Allow a policy to list that name, so its keys can call it.",
      done: reachable ? reachable.length > 0 : undefined,
      action: (
        <a
          className={
            reachable && !reachable.length && engineCount > 0 ? "button primary" : "button"
          }
          href="?view=policies"
        >
          {reachable?.length ? "See policies" : "Choose access"}
        </a>
      ),
    },
    {
      title: "Check it is ready",
      detail: "Queen lists what it can verify and what is still yours to confirm.",
      action: go("readiness", "Check readiness"),
    },
  ];
  const next = steps.find((s) => s.done === false);

  return (
    <div className="stack-panels">
      {owner && (
        <PageActions>
          <button type="button" className="primary" onClick={() => onNavigate("setup")}>
            Start guided setup
          </button>
        </PageActions>
      )}
      <ErrorNote error={telemetryError ? `Node telemetry unavailable: ${telemetryError}` : ""} />
      {snapshot && !snapshot.enabled && (
        <section className="panel">
          <PanelHeading title="Infrastructure collector is not configured" />
          <div className="settings-body">
            <p>See docs/infrastructure.md to connect the optional monitoring service.</p>
          </div>
        </section>
      )}
      <section className="panel" aria-label="Fleet summary">
        <div className="metric-picker tiles">
          <div className="stat">
            <span className="stat-label">Machines online</span>
            <strong>{snapshot?.enabled ? `${online} of ${machines.length}` : "—"}</strong>
            <small>Watched over SSH</small>
          </div>
          <div className="stat">
            <span className="stat-label">Engines</span>
            <strong>{engineCount}</strong>
            <small>Registered with Queen</small>
          </div>
          <div className="stat">
            <span className="stat-label">Aliases</span>
            <strong>{aliasCount ?? "—"}</strong>
            <small>Names clients can use</small>
          </div>
          <div className="stat">
            <span className="stat-label">Alerts</span>
            <strong>{analytics ? (analytics.enabled ? firing : "Off") : "—"}</strong>
            <small>{firing ? "Need attention" : "Nothing firing"}</small>
          </div>
        </div>
      </section>

      <section className="panel" aria-label="Getting set up">
        <PanelHeading
          title={next ? `Next: ${next.title.toLowerCase()}` : "Everything Queen can see is set up"}
          description="In order, from a new machine to a model people can call. Queen ticks what it can see; the last step is yours to confirm."
        />
        <ol className="steps">
          {steps.map((step, i) => (
            <li key={step.title} data-done={step.done ? "true" : undefined}>
              <span className="step-mark" aria-hidden="true">
                {step.done ? "✓" : i + 1}
              </span>
              <div>
                <strong>{step.title}</strong>
                <p>{step.detail}</p>
              </div>
              <div className="step-action">{step.action}</div>
            </li>
          ))}
        </ol>
      </section>

      <section className="panel" aria-label="Your machines">
        <PanelHeading
          title="Your machines"
          description="Open one for its readings and to add engines to it."
        >
          {go("nodes", "All machines")}
        </PanelHeading>
        <div className="settings-body fill">
          {machines.length === 0 ? (
            <Empty title="No machines yet">
              {owner
                ? "Start guided setup, or add one under Machines & engines."
                : "An owner can add the first machine."}
            </Empty>
          ) : (
            <div className="node-grid">
              {machines.map((m) => (
                <NodeCard
                  key={m.id}
                  machine={m}
                  sample={samples.find((s) => s.id === m.id)}
                  engines={engines[m.id] ?? []}
                  href={hrefWith({ section: "nodes", node: m.id })}
                  onOpen={() => onOpenNode(m.id)}
                />
              ))}
            </div>
          )}
        </div>
      </section>
    </div>
  );
}
