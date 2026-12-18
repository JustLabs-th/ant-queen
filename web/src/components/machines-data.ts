"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import type { Machine } from "./node-card";
import type { NodeRecord } from "./node-editor";
import { useNodeRegistry } from "./node-registry";
import { useNodeTelemetry } from "./node-telemetry";

export type EngineRef = { name: string; engine: string };

/** Registered engines grouped by the machine they run on, for the engine chips on each card. */
export function useEnginesByNode(generation: number) {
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

export const toMachine = (r: NodeRecord): Machine => ({
  id: r.id,
  kind: r.kind,
  host: r.host,
  port: r.port,
  user: r.user,
  cluster: r.cluster,
  source: r.source,
});

/**
 * Every machine Queen knows, with its latest readings and engines. Machines only the config knows
 * about show without an address, and an engine on a machine that is no longer monitored still gets a
 * machine so it stays reachable. `revision` re-reads the node registry after a change.
 */
export function useMachines(generation: number, revision = 0) {
  const { snapshot, error: telemetryError } = useNodeTelemetry(generation);
  const { registry, error: registryError } = useNodeRegistry(generation, revision);
  const engines = useEnginesByNode(generation);
  const samples = snapshot?.nodes ?? [];
  const records = registry?.nodes ?? [];
  const machines: Machine[] = [
    ...records.map(toMachine),
    ...samples
      .filter((s) => !records.some((r) => r.id === s.id))
      .map((s): Machine => ({ id: s.id, kind: s.kind, source: "config" })),
  ];
  for (const id of Object.keys(engines))
    if (!machines.some((x) => x.id === id)) machines.push({ id, kind: "auto", source: "config" });
  return { machines, samples, records, registry, engines, snapshot, telemetryError, registryError };
}
