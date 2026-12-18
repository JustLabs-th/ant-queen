"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { hrefWith } from "@/lib/url-state";
import { EngineManagementPanel } from "./engine-management";
import { HardwareArt } from "./hardware-art";
import { NodeEditor, RemoveNodeDialog, kindLabel, type NodeRecord } from "./node-editor";
import { NodeCard, detectedKind, hardwareName, quickReadings, type Machine } from "./node-card";
import { useNodeRegistry } from "./node-registry";
import { PageActions } from "./page-actions";
import { memory, useNodeTelemetry, type NodeSample } from "./node-telemetry";
import { engineCacheLabel } from "./engine-capabilities";
import { Empty, ErrorNote, PanelHeading, StatusPill, number } from "./ui";

type EngineRef = { name: string; engine: string };

/** Registered engines grouped by the machine they run on, for the engine chips on each card. */
function useEnginesByNode(generation: number) {
  const [byNode, setByNode] = useState<Record<string, EngineRef[]>>({});
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const view = await api<{ engines: (EngineRef & { node: string })[] }>(
          "/infrastructure/engine-providers",
          { signal: c.signal },
        );
        if (c.signal.aborted || !Array.isArray(view?.engines)) return;
        const grouped: Record<string, EngineRef[]> = {};
        for (const e of view.engines)
          (grouped[e.node] ??= []).push({ name: e.name, engine: e.engine });
        setByNode(grouped);
      } catch {
        // The engine panel on the machine's own page reports inventory errors; cards just show none.
      }
      if (!c.signal.aborted) timer = setTimeout(refresh, 10000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation]);
  return byNode;
}

const toMachine = (r: NodeRecord): Machine => ({
  id: r.id,
  kind: r.kind,
  host: r.host,
  port: r.port,
  user: r.user,
  cluster: r.cluster,
  source: r.source,
});

/**
 * Machines & engines. The list shows one card per machine; a card opens that machine's own page,
 * where its live readings are and where engines are added to it.
 */
export function MachinesPage({
  generation,
  owner,
  node,
  onOpenNode,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  node?: string;
  onOpenNode: (id?: string) => void;
  onCatalogChange: () => void;
}) {
  const { snapshot, error: telemetryError } = useNodeTelemetry(generation);
  const [revision, setRevision] = useState(0);
  const { registry, error: registryError } = useNodeRegistry(generation, revision);
  const engines = useEnginesByNode(generation);
  const [editing, setEditing] = useState<NodeRecord | "new" | null>(null);
  const [removing, setRemoving] = useState<NodeRecord | null>(null);
  const [notice, setNotice] = useState("");

  const samples = snapshot?.nodes ?? [];
  const records = registry?.nodes ?? [];
  // Machines only the config knows about still show, from their readings, without an address.
  const machines: Machine[] = [
    ...records.map(toMachine),
    ...samples
      .filter((s) => !records.some((r) => r.id === s.id))
      .map((s): Machine => ({ id: s.id, kind: s.kind, source: "config" })),
  ];
  // An engine registered on a machine Queen no longer monitors must stay reachable, so it gets a card too.
  for (const id of Object.keys(engines))
    if (!machines.some((x) => x.id === id)) machines.push({ id, kind: "auto", source: "config" });
  const canManage = owner && !!registry?.enabled;
  const machine = node ? machines.find((m) => m.id === node) : undefined;
  const record = records.find((r) => r.id === node);

  const dialogs = (
    <>
      {editing && canManage && (
        <NodeEditor
          node={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={(saved) => {
            setEditing(null);
            setNotice(`${saved.id} saved. Live monitoring updates automatically.`);
            setRevision((n) => n + 1);
          }}
        />
      )}
      {removing && (
        <RemoveNodeDialog
          node={removing}
          onClose={() => setRemoving(null)}
          onRemoved={(removed) => {
            setRemoving(null);
            setNotice(`${removed.id} removed from monitoring.`);
            setRevision((n) => n + 1);
            onOpenNode(undefined);
          }}
        />
      )}
    </>
  );

  if (node) {
    return (
      <>
        <PageActions>
          <a
            className="button"
            href={hrefWith({ node: null })}
            onClick={(e) => {
              e.preventDefault();
              onOpenNode(undefined);
            }}
          >
            All machines
          </a>
          {canManage && record?.source === "registry" && (
            <>
              <button type="button" onClick={() => setEditing(record)}>
                Edit
              </button>
              <button type="button" className="danger" onClick={() => setRemoving(record)}>
                Remove
              </button>
            </>
          )}
        </PageActions>
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        {machine ? (
          <MachineDetail
            machine={machine}
            sample={samples.find((s) => s.id === machine.id)}
            telemetryError={telemetryError}
            owner={owner}
            generation={generation}
            onCatalogChange={onCatalogChange}
          />
        ) : registry || registryError ? (
          <section className="panel">
            <Empty title="That machine is not registered">
              It may have been removed. Go back to all machines to pick another one.
            </Empty>
          </section>
        ) : (
          <p role="status">Loading machine…</p>
        )}
        {dialogs}
      </>
    );
  }

  return (
    <>
      {canManage && (
        <PageActions>
          <button
            type="button"
            className="primary"
            disabled={!!registryError}
            onClick={() => {
              setNotice("");
              setEditing("new");
            }}
          >
            Add node
          </button>
        </PageActions>
      )}
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      <ErrorNote error={registryError ? `Node inventory unavailable: ${registryError}` : ""} />
      <ErrorNote error={telemetryError ? `Node telemetry unavailable: ${telemetryError}` : ""} />
      {registry && !registry.enabled && (
        <p className="hint">
          Node registry is disabled. Set the operator-owned node_registry_path and
          node_registry_cidrs to enable UI-managed nodes. Config-owned nodes remain read-only.
        </p>
      )}
      {!registry && !registryError && (
        <p role="status" className="hint">
          Loading machines…
        </p>
      )}
      {machines.length > 0 && (
        <div className="node-grid">
          {machines.map((m) => (
            <NodeCard
              key={m.id}
              machine={m}
              sample={samples.find((s) => s.id === m.id)}
              engines={engines[m.id] ?? []}
              href={hrefWith({ node: m.id })}
              onOpen={() => onOpenNode(m.id)}
            />
          ))}
        </div>
      )}
      {registry && machines.length === 0 && (
        <section className="panel">
          <Empty title="No machines yet">
            {canManage
              ? "Add the first GPU server with Add node. You can add engines to it afterwards."
              : "Nothing is being monitored. An owner can add a machine here."}
          </Empty>
        </section>
      )}
      {dialogs}
    </>
  );
}

function MachineDetail({
  machine,
  sample,
  telemetryError,
  owner,
  generation,
  onCatalogChange,
}: {
  machine: Machine;
  sample?: NodeSample;
  telemetryError: string;
  owner: boolean;
  generation: number;
  onCatalogChange: () => void;
}) {
  const kind = detectedKind(machine, sample);
  const facts = [
    ["Address", machine.host ? `${machine.host}:${machine.port}` : "Not registered with Queen"],
    ["SSH user", machine.user ?? "—"],
    ["Cluster", machine.cluster || "default"],
    ["Managed by", machine.source === "config" ? "Controller config (read-only)" : "Node registry"],
  ];
  return (
    <div className="stack-panels">
      <section className="panel" aria-label="Machine">
        <div className="machine-summary">
          <div className="node-card-art large">
            <HardwareArt kind={kind} />
          </div>
          <div className="machine-summary-body">
            <header className="node-card-head">
              <h2>{hardwareName(kind, sample)}</h2>
              <StatusPill state={sample?.status ?? "pending"} />
            </header>
            <ErrorNote error={sample?.error ?? ""} />
            <dl className="facts">
              {facts.map(([label, value]) => (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>{value}</dd>
                </div>
              ))}
            </dl>
          </div>
        </div>
      </section>
      <section className="panel" aria-label="Live readings">
        <PanelHeading
          title="Live readings"
          description={
            sample && sample.status !== "pending"
              ? `Last read ${new Date(sample.observed_at).toLocaleString()}`
              : "Waiting for the first reading."
          }
        />
        <ErrorNote error={telemetryError ? `Node telemetry unavailable: ${telemetryError}` : ""} />
        <div className="settings-body fill">
          <dl className="facts">
            {quickReadings(sample).map((r) => (
              <div key={r.label}>
                <dt>{r.label}</dt>
                <dd className="reading">{r.value}</dd>
              </div>
            ))}
          </dl>
        </div>
        {sample && sample.gpus.length > 0 && (
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th>GPU</th>
                  <th>Utilization</th>
                  <th>Temperature</th>
                  <th>Power</th>
                  {sample.kind === "nvidia" && <th>VRAM (used / total)</th>}
                </tr>
              </thead>
              <tbody>
                {sample.gpus.map((gpu, i) => (
                  <tr key={i}>
                    <td>{gpu.name}</td>
                    <td>{number(gpu.utilization_pct, "%")}</td>
                    <td>{number(gpu.temperature_c, " °C")}</td>
                    <td>{number(gpu.power_w, " W")}</td>
                    {sample.kind === "nvidia" && (
                      <td>{memory(gpu.memory_used_mib, gpu.memory_total_mib)}</td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {sample?.diagnostics && (
          <div className="settings-body fill">
            <h3>Host and network</h3>
            <p>
              Kernel: {sample.diagnostics.kernel || "Unknown"} · NVIDIA driver:{" "}
              {sample.diagnostics.driver || "Unknown"} · RDMA devices:{" "}
              {sample.diagnostics.rdma.join(", ") || "None detected"}
            </p>
            <ul>
              {sample.diagnostics.interfaces.map((link) => (
                <li key={link.name}>
                  {link.name} · {link.state} · {number(link.speed_mbps, " Mbps")}
                </li>
              ))}
            </ul>
          </div>
        )}
        {sample?.engine && (
          <div className="settings-body fill">
            <h3>
              {sample.engine.type ?? "vllm"} — {sample.engine.status}
            </h3>
            <p>
              Running: {number(sample.engine.running_requests)} · Waiting:{" "}
              {number(sample.engine.waiting_requests)} · {engineCacheLabel(sample.engine.type)}:{" "}
              {number(
                sample.engine.kv_cache_ratio == null ? null : sample.engine.kv_cache_ratio * 100,
                "%",
              )}{" "}
              · Generated tokens: {number(sample.engine.generated_tokens_total)}
            </p>
          </div>
        )}
      </section>
      <EngineManagementPanel
        generation={generation}
        owner={owner}
        onCatalogChange={onCatalogChange}
        node={machine.id}
      />
    </div>
  );
}
