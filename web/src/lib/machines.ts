// What the Machines pages show, worked out from the controller's readings and capabilities.
// Plain functions of values: anything that was not observed stays unknown, never zero or green.

import type { ServiceOperation } from "./service-operations.ts";

export type ActionCapability = {
  allowed: boolean;
  reason?: string;
  message?: string;
  next?: string;
};
export type MachineService = {
  id: string;
  source: "fleet" | "engine";
  pool?: string;
  engine: string;
  profile: boolean;
  registered: boolean;
  managed: boolean;
  status: string;
  traffic: string;
  models: string[];
  in_flight: number;
  idle_known: boolean;
  observed_at?: string;
  error?: string;
  supervised?: boolean;
  placement?: string;
  devices?: string[];
  operation?: ServiceOperation;
  actions: Record<string, ActionCapability>;
};
export type MachineCheck = {
  id: string;
  status: "passed" | "failed" | "unknown" | "not_checked";
  detail: string;
  next?: string;
};
export type MachineCapabilities = {
  node_id: string;
  mode: "monitor" | "external" | "managed";
  checked_at: string;
  observed_at?: string;
  services: MachineService[];
  checks: MachineCheck[];
  actions: Record<string, ActionCapability>;
};

type GPUMemory = {
  index?: number;
  memory_used_mib: number | null;
  memory_total_mib: number | null;
};
type Reading = {
  kind: "gb10" | "nvidia";
  status: string;
  observed_at: string;
  memory_used_mib: number | null;
  memory_total_mib: number | null;
  gpus: GPUMemory[];
};
export type MachineSample = Reading & { last?: Reading };

export const modeLabel = {
  monitor: "Monitor only",
  external: "External engine",
  managed: "Managed",
} as const;

export const checkLabel: Record<string, string> = {
  ssh: "SSH connection",
  gpu: "GPU inventory",
  runtime: "GPU driver",
  profile: "Approved service",
  model_files: "Model files",
  endpoint: "Engine endpoint",
  metrics: "Request metrics",
};

const current = (status?: string) => status === "online" || status === "degraded";

/** The readings to show and whether they are old: a machine that dropped out keeps its last ones. */
export function lastReading<S extends Reading & { last?: S }>(sample?: S) {
  if (!sample || sample.status === "pending") return undefined;
  if (sample.status === "offline")
    return sample.last ? { reading: sample.last, stale: true } : undefined;
  return { reading: sample, stale: !current(sample.status) };
}

export function age(at: string, now: number) {
  const seconds = Math.max(0, Math.round((now - Date.parse(at)) / 1000));
  if (Number.isNaN(seconds)) return "at an unknown time";
  if (seconds < 60) return `${seconds}s ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`;
  return `${Math.floor(seconds / 86400)} d ago`;
}

/** When the machine was last read, in words. */
export function seenText(sample: MachineSample | undefined, now: number) {
  const last = lastReading(sample);
  if (!last) return "Never read";
  return last.stale
    ? `Stale · last seen ${age(last.reading.observed_at, now)}`
    : `Read ${age(last.reading.observed_at, now)}`;
}

const gib = (mib: number) =>
  (mib / 1024).toLocaleString(undefined, { maximumFractionDigits: mib < 10240 ? 1 : 0 });
const amount = (used: number | null, total: number | null) =>
  used == null || total == null ? "Unknown" : `${gib(used)} / ${gib(total)} GiB`;

/** Unified memory is one shared amount; a discrete GPU has its own, listed per card. */
export function memoryLines(sample?: MachineSample) {
  const reading = lastReading(sample)?.reading;
  if (!reading) return ["Unknown"];
  if (reading.kind === "gb10")
    return [`Shared ${amount(reading.memory_used_mib, reading.memory_total_mib)}`];
  if (!reading.gpus.length) return ["Unknown"];
  return reading.gpus.map(
    (gpu, i) => `GPU ${gpu.index ?? i} · ${amount(gpu.memory_used_mib, gpu.memory_total_mib)}`,
  );
}

const trafficLabels: Record<string, string> = {
  serving: "Serving",
  draining: "Draining",
  not_ready: "Not ready",
  direct: "Direct provider",
  off: "Off",
};
export const trafficLabel = (traffic: string) => trafficLabels[traffic] ?? "Unknown";

/** One word for all services of a machine; the busiest one decides. */
export function machineTraffic(capabilities?: MachineCapabilities) {
  if (!capabilities) return "unknown";
  const order = ["serving", "draining", "not_ready", "direct", "off"];
  return order.find((t) => capabilities.services.some((s) => s.traffic === t)) ?? "off";
}

export type MachineState = "serving" | "ready" | "attention" | "idle";
export const machineStates: { id: MachineState; label: string }[] = [
  { id: "serving", label: "Serving" },
  { id: "ready", label: "Ready to start" },
  { id: "attention", label: "Needs attention" },
  { id: "idle", label: "No service running" },
];

/** A service that Queen may start and that is not already answering. */
export const startableService = (capabilities?: MachineCapabilities) =>
  capabilities?.services.find((s) => s.status !== "running" && s.actions.start?.allowed);

/** A machine that cannot be read comes first: whatever else is known about it may be out of date. */
export function machineState(
  sample: MachineSample | undefined,
  capabilities?: MachineCapabilities,
): MachineState {
  if (sample && sample.status !== "pending" && sample.status !== "online") return "attention";
  if (capabilities?.services.some((s) => s.error || s.traffic === "not_ready")) return "attention";
  if (machineTraffic(capabilities) === "serving") return "serving";
  return startableService(capabilities) ? "ready" : "idle";
}

export type MachineFilter = { text: string; state: string; pool: string };
export function matchesFilter(
  machine: { id: string; host?: string },
  capabilities: MachineCapabilities | undefined,
  state: MachineState,
  filter: MachineFilter,
) {
  const services = capabilities?.services ?? [];
  if (filter.state && filter.state !== state) return false;
  if (filter.pool && !services.some((s) => s.pool === filter.pool)) return false;
  const words = [machine.id, machine.host ?? "", ...services.flatMap((s) => [s.id, ...s.models])];
  const text = filter.text.trim().toLowerCase();
  return !text || words.some((word) => word.toLowerCase().includes(text));
}

/** Enough of a GPU's UUID to tell cards apart; the full value stays available to copy. */
export const shortUUID = (uuid: string) => (uuid.length > 16 ? `${uuid.slice(0, 12)}…` : uuid);

/**
 * The controller configuration an operator fills in to let Queen manage a service on a machine.
 * Angle brackets mark what only the operator knows; nothing here is applied by the console.
 */
export function profileRequest(machine: {
  id: string;
  kind: string;
  host?: string;
  port?: number;
  user?: string;
  /** UUIDs read from the machine; the operator keeps the ones this service may use. */
  gpus?: string[];
}) {
  const port = machine.port && machine.port !== 22 ? { ssh_port: machine.port } : {};
  return JSON.stringify(
    {
      nodes: [
        {
          id: machine.id,
          kind: machine.kind === "auto" ? "<gb10 or nvidia>" : machine.kind,
          host: machine.host ?? "<address>",
          user: machine.user ?? "<restricted SSH account>",
          ...port,
        },
      ],
      analytics: { benchmark: true },
      operation_journal_path: "<private file on the controller>",
      deployment_registry_path: "<private file on the controller>",
      deployment_profiles: [
        {
          id: "<service name>",
          node: machine.id,
          pool: "<pool>",
          engine: "<vllm, sglang, tensorfold or llama.cpp>",
          engine_url: "<engine origin the controller can reach>",
          benchmark_model: "<exact model ID>",
          start_script: "<approved start wrapper on the machine>",
          stop_script: "<approved stop wrapper on the machine>",
          status_script: "<approved status wrapper on the machine>",
          devices: machine.gpus?.length ? machine.gpus : ["<GPU UUID>"],
          model_revision: "<approved revision>",
        },
      ],
    },
    null,
    2,
  );
}
