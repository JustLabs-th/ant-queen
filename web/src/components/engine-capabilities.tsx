import { StatusPill } from "./ui";

export type EngineDescriptor = { name: string; protocol: string; metric_contract: boolean };

export function isEngineRegistry(value: unknown): value is EngineDescriptor[] {
  return (
    Array.isArray(value) &&
    value.every(
      (entry) =>
        entry != null &&
        typeof entry.name === "string" &&
        typeof entry.protocol === "string" &&
        typeof entry.metric_contract === "boolean",
    )
  );
}

export type EngineCapabilities = {
  health: boolean;
  discovery: boolean;
  metrics: boolean;
  idle_metrics: boolean;
  kv_cache: boolean;
  generated_tokens: boolean;
};

const observations = {
  health: "Health",
  discovery: "Model discovery",
  metrics: "Metrics scrape",
  idle_metrics: "Idle gauges",
  kv_cache: "Cache utilization",
  generated_tokens: "Generated tokens",
} as const;

export function engineCacheLabel(engine?: string) {
  return engine === "sglang" ? "Token pool utilization" : "KV cache";
}

export function EngineCapabilityStatus({ capabilities }: { capabilities?: EngineCapabilities }) {
  return (
    <div className="actions" role="group" aria-label="Engine capabilities">
      {Object.entries(observations).map(([key, label]) => {
        const observed = capabilities?.[key as keyof EngineCapabilities] === true;
        return (
          <StatusPill
            key={key}
            state={observed ? "online" : "unknown"}
            label={label + (observed ? ": Observed" : ": Unknown")}
          />
        );
      })}
    </div>
  );
}
