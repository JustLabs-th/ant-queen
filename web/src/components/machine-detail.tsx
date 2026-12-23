"use client";
import {
  lastReading,
  modeLabel,
  seenText,
  shortUUID,
  type MachineCapabilities,
  type MachineService,
} from "@/lib/machines";
import { CopyButton } from "./copy-button";
import { engineCacheLabel } from "./engine-capabilities";
import { EngineManagementPanel } from "./engine-management";
import { HardwareArt } from "./hardware-art";
import { AnalyticsPanel } from "./infrastructure-analytics";
import { MachineNextStep, type MachineDialog } from "./machine-next-step";
import { MachineChecks, MachineServices, MachineStatus } from "./machine-services";
import { detectedKind, hardwareName, quickReadings, type Machine } from "./node-card";
import { memory, type NodeSample } from "./node-telemetry";
import { Tabs } from "./tabs";
import { ErrorNote, PanelHeading, number } from "./ui";

/** One machine: whether it is connected, what runs on it, whether it gets requests and what to fix. */
export function MachineDetail({
  machine,
  sample,
  capabilities,
  telemetryError,
  owner,
  generation,
  now,
  tab,
  onTab,
  onCatalogChange,
  onDialog,
  onEdit,
  onRemove,
}: {
  machine: Machine;
  sample?: NodeSample;
  capabilities?: MachineCapabilities;
  telemetryError: string;
  owner: boolean;
  generation: number;
  now: number;
  tab?: string;
  onTab: (id: string) => void;
  onCatalogChange: () => void;
  onDialog: (dialog: MachineDialog, service?: MachineService) => void;
  /** Absent when this machine cannot be changed here. */
  onEdit?: () => void;
  onRemove?: () => void;
}) {
  const kind = detectedKind(machine, sample);
  const start = capabilities?.actions.start;
  const connection = capabilities?.checks.find((c) => c.id === "ssh");
  // The connection's own message already covers a refusal that has the same way out.
  const showReason = start && !start.allowed && !(start.next && start.next === connection?.next);
  const refusing = capabilities?.services.find((s) => s.actions.start?.reason === start?.reason);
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
              <span className="hint">
                {capabilities ? modeLabel[capabilities.mode] : "Control unknown"} ·{" "}
                {seenText(sample, now)}
              </span>
            </header>
            <ErrorNote error={sample?.error ?? ""} />
            <MachineNextStep next={connection?.next} onDialog={onDialog} />
            <MachineStatus connection={sample?.status ?? "pending"} capabilities={capabilities} />
            {showReason && (
              <div className="machine-reason">
                <p>{start.message}</p>
                <MachineNextStep
                  next={start.next}
                  onDialog={(dialog) => onDialog(dialog, refusing)}
                />
              </div>
            )}
          </div>
        </div>
      </section>
      <Tabs
        label="Machine sections"
        tab={tab}
        onTab={onTab}
        tabs={[
          {
            id: "services",
            label: "Services",
            content: (
              <>
                <MachineServices capabilities={capabilities} onDialog={onDialog} />
                <MachineChecks capabilities={capabilities} onDialog={onDialog} />
                <EngineManagementPanel
                  generation={generation}
                  owner={owner}
                  onCatalogChange={onCatalogChange}
                  node={machine.id}
                />
              </>
            ),
          },
          {
            id: "gpus",
            label: "GPUs & memory",
            content: <LiveReadings sample={sample} telemetryError={telemetryError} now={now} />,
          },
          {
            id: "activity",
            label: "Activity",
            content: <AnalyticsPanel generation={generation} machine={machine.id} />,
          },
          {
            id: "settings",
            label: "Settings",
            content: <MachineSettings machine={machine} onEdit={onEdit} onRemove={onRemove} />,
          },
        ]}
      />
    </div>
  );
}

function MachineSettings({
  machine,
  onEdit,
  onRemove,
}: {
  machine: Machine;
  onEdit?: () => void;
  onRemove?: () => void;
}) {
  const facts = [
    ["Address", machine.host ? `${machine.host}:${machine.port}` : "Not registered with Queen"],
    ["SSH user", machine.user ?? "—"],
    ["Cluster", machine.cluster || "default"],
    ["Managed by", machine.source === "config" ? "Controller config (read-only)" : "Node registry"],
  ];
  return (
    <section className="panel" aria-label="Connection settings">
      <PanelHeading
        title="Connection"
        description="Readings and service commands use the same address, port, account and pinned host key."
      >
        {onEdit && (
          <button type="button" onClick={onEdit}>
            Edit
          </button>
        )}
        {onRemove && (
          <button type="button" className="danger" onClick={onRemove}>
            Remove
          </button>
        )}
      </PanelHeading>
      <div className="settings-body fill">
        <dl className="facts">
          {facts.map(([label, value]) => (
            <div key={label}>
              <dt>{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      </div>
    </section>
  );
}

function LiveReadings({
  sample,
  telemetryError,
  now,
}: {
  sample?: NodeSample;
  telemetryError: string;
  now: number;
}) {
  const reading = lastReading(sample)?.reading;
  return (
    <section className="panel" aria-label="Live readings">
      <PanelHeading
        title="Live readings"
        description={
          reading
            ? `${seenText(sample, now)} · ${new Date(reading.observed_at).toLocaleString()}`
            : "This machine has never been read."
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
      {reading && reading.gpus.length > 0 && (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>GPU</th>
                <th>UUID</th>
                <th>Utilization</th>
                <th>Temperature</th>
                <th>Power</th>
                {reading.kind === "nvidia" && <th>VRAM (used / total)</th>}
              </tr>
            </thead>
            <tbody>
              {reading.gpus.map((gpu, i) => (
                <tr key={gpu.uuid ?? i}>
                  <td>
                    {gpu.name}
                    <small>
                      GPU {gpu.index ?? i}
                      {gpu.pci_bus_id ? ` · ${gpu.pci_bus_id}` : ""}
                    </small>
                  </td>
                  <td>
                    {gpu.uuid ? (
                      <span className="uuid">
                        <code title={gpu.uuid}>{shortUUID(gpu.uuid)}</code>
                        <CopyButton
                          value={gpu.uuid}
                          label={`Copy the full UUID of GPU ${gpu.index ?? i}`}
                        />
                      </span>
                    ) : (
                      "Unknown"
                    )}
                  </td>
                  <td>{number(gpu.utilization_pct, "%")}</td>
                  <td>{number(gpu.temperature_c, " °C")}</td>
                  <td>{number(gpu.power_w, " W")}</td>
                  {reading.kind === "nvidia" && (
                    <td>{memory(gpu.memory_used_mib, gpu.memory_total_mib)}</td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {reading?.kind === "gb10" && (
        <p className="hint panel-note">
          The CPU and GPU share this memory, so it is counted once. It includes what the operating
          system and other services use.
        </p>
      )}
      {reading?.diagnostics && (
        <div className="settings-body fill">
          <h3>Host and network</h3>
          <p>
            Kernel: {reading.diagnostics.kernel || "Unknown"} · NVIDIA driver:{" "}
            {reading.diagnostics.driver || "Unknown"} · RDMA devices:{" "}
            {reading.diagnostics.rdma.join(", ") || "None detected"}
          </p>
          <ul>
            {reading.diagnostics.interfaces.map((link) => (
              <li key={link.name}>
                {link.name} · {link.state} · {number(link.speed_mbps, " Mbps")}
              </li>
            ))}
          </ul>
        </div>
      )}
      {reading?.engine && (
        <div className="settings-body fill">
          <h3>
            {reading.engine.type ?? "vllm"} — {reading.engine.status}
          </h3>
          <p>
            Running: {number(reading.engine.running_requests)} · Waiting:{" "}
            {number(reading.engine.waiting_requests)} · {engineCacheLabel(reading.engine.type)}:{" "}
            {number(
              reading.engine.kv_cache_ratio == null ? null : reading.engine.kv_cache_ratio * 100,
              "%",
            )}{" "}
            · Generated tokens: {number(reading.engine.generated_tokens_total)}
          </p>
        </div>
      )}
    </section>
  );
}
