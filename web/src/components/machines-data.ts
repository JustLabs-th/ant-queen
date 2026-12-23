"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import type { MachineCapabilities } from "@/lib/machines";
import type { Machine } from "./node-card";
import { nodeEndpoint, type NodeRecord, type Registry } from "./node-editor";
import { useNodeTelemetry } from "./node-telemetry";

/** The registered nodes, refreshed every ten seconds and again whenever `revision` changes. */
export function useNodeRegistry(generation: number, revision: number) {
  const [registry, setRegistry] = useState<Registry | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const data = await api<Registry>(nodeEndpoint, { signal: c.signal });
        if (!c.signal.aborted) {
          if (typeof data?.enabled !== "boolean" || !Array.isArray(data.nodes)) {
            throw new Error("Invalid node inventory response");
          }
          setRegistry(data);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) setError(String(e));
      }
      if (!c.signal.aborted) timer = setTimeout(refresh, 10000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, revision]);
  return { registry, error };
}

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

/**
 * What Queen may do on each machine, by machine ID. Empty while the controller does not answer: an
 * old answer is dropped, not kept, so no action is ever offered from one.
 */
export function useCapabilities(generation: number, revision: number) {
  const [byNode, setByNode] = useState<Record<string, MachineCapabilities>>({});
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const view = await api<{ nodes: MachineCapabilities[] }>("/infrastructure/capabilities", {
          signal: c.signal,
        });
        if (c.signal.aborted) return;
        if (!Array.isArray(view?.nodes)) throw new Error("Invalid machine capabilities response");
        setByNode(Object.fromEntries(view.nodes.map((n) => [n.node_id, n])));
        setError("");
      } catch (e) {
        if (c.signal.aborted) return;
        setByNode({});
        setError(String(e));
      }
      timer = setTimeout(refresh, 5000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation, revision]);
  return { byNode, error };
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
