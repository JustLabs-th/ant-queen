import { HardwareArt, type HardwareKind } from "./hardware-art";
import { lastReading, seenText } from "@/lib/machines";
import { memory, type NodeSample } from "./node-telemetry";
import { StatusPill, number, sentence } from "./ui";

/** What the card shows of one machine; the address is unknown for machines that only the config owns. */
export type Machine = {
  id: string;
  kind: HardwareKind;
  host?: string;
  port?: number;
  user?: string;
  cluster?: string;
  source: "config" | "registry";
};

export const hardwareName = (kind: HardwareKind, sample?: NodeSample) =>
  kind === "gb10"
    ? "DGX Spark"
    : kind === "nvidia"
      ? (lastReading(sample)?.reading.gpus[0]?.name ?? "NVIDIA GPU")
      : "Hardware not detected yet";

/** The hardware the machine really is: the collector's reading wins over what was entered. */
export const detectedKind = (machine: Machine, sample?: NodeSample): HardwareKind =>
  sample?.kind ?? machine.kind;

const highest = (values: (number | null)[]) => {
  const known = values.filter((v): v is number => v !== null);
  return known.length ? Math.max(...known) : null;
};

/** The readings worth seeing without opening the machine: the last ones that worked. */
export function quickReadings(latest?: NodeSample) {
  const sample = lastReading(latest)?.reading;
  return [
    {
      label: "GPU load",
      value: number(highest(sample?.gpus.map((g) => g.utilization_pct) ?? []), "%"),
    },
    {
      label: "GPU temperature",
      value: number(highest(sample?.gpus.map((g) => g.temperature_c) ?? []), " °C"),
    },
    {
      label: sample?.kind === "nvidia" ? "System memory" : "Memory",
      value: memory(sample?.memory_used_mib ?? null, sample?.memory_total_mib ?? null),
    },
    { label: "CPU", value: number(sample?.cpu_pct ?? null, "%") },
  ];
}

/** One machine as a card: picture, name and state, the quick readings and its engines. Opens its page. */
export function NodeCard({
  machine,
  sample,
  engines,
  href,
  action = "open machine",
  onOpen,
}: {
  machine: Machine;
  sample?: NodeSample;
  engines: { name: string; engine: string }[];
  href: string;
  /** What a click does, for the link's name and the hint on the card. */
  action?: string;
  onOpen: () => void;
}) {
  const kind = detectedKind(machine, sample);
  return (
    <a
      className="node-card"
      href={href}
      aria-label={`${machine.id}, ${action}`}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
        e.preventDefault();
        onOpen();
      }}
    >
      <div className="node-card-art">
        <HardwareArt kind={kind} />
      </div>
      <div className="node-card-body">
        <header className="node-card-head">
          <h3>{machine.id}</h3>
          <StatusPill state={sample?.status ?? "pending"} />
        </header>
        <p className="hint">
          {hardwareName(kind, sample)}
          {machine.host ? ` · ${machine.host}` : ""}
        </p>
        <p className="hint">{seenText(sample, Date.now())}</p>
        {sample?.error && <p className="error">{sample.error}</p>}
        <dl className="facts compact">
          {quickReadings(sample).map((r) => (
            <div key={r.label}>
              <dt>{r.label}</dt>
              <dd>{r.value}</dd>
            </div>
          ))}
        </dl>
        <p className="node-card-engines">
          {engines.length ? (
            <span className="chips">
              {engines.map((e) => (
                <span className="chip" key={e.name}>
                  {e.name} · {e.engine}
                </span>
              ))}
            </span>
          ) : (
            <span className="hint">No engines yet</span>
          )}
        </p>
        {action !== "open machine" && (
          <span className="button node-card-cta" aria-hidden="true">
            {sentence(action)}
          </span>
        )}
      </div>
    </a>
  );
}
