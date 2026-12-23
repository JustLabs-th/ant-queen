"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { number } from "./ui";
import type { EngineCapabilities } from "./engine-capabilities";

export type GPU = {
  name: string;
  index?: number;
  uuid?: string;
  pci_bus_id?: string;
  utilization_pct: number | null;
  temperature_c: number | null;
  power_w: number | null;
  memory_total_mib: number | null;
  memory_used_mib: number | null;
};
export type NodeSample = {
  id: string;
  kind: "gb10" | "nvidia";
  status: string;
  error?: string;
  observed_at: string;
  cpu_pct: number | null;
  memory_total_mib: number | null;
  memory_used_mib: number | null;
  gpus: GPU[];
  /** The last readings that worked, sent while the machine cannot be read. */
  last?: NodeSample;
  diagnostics?: {
    kernel?: string;
    driver?: string;
    interfaces: { name: string; state: string; speed_mbps: number | null }[];
    rdma: string[];
  };
  engine?: {
    status: string;
    type?: string;
    capabilities?: EngineCapabilities;
    running_requests: number | null;
    waiting_requests: number | null;
    kv_cache_ratio: number | null;
    generated_tokens_total: number | null;
  };
};
export type Snapshot = { enabled: boolean; nodes: NodeSample[] };
export const memory = (used: number | null, total: number | null) =>
  used == null || total == null ? "—" : number(used / 1024) + " / " + number(total / 1024, " GiB");

/** What is still known when the controller stops answering: the same readings, no longer current. */
const markStale = (sample: NodeSample): NodeSample =>
  sample.status === "online" || sample.status === "degraded"
    ? { ...sample, status: "stale" }
    : sample;

/** Live readings for every monitored machine, refreshed every five seconds. */
export function useNodeTelemetry(generation: number) {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      try {
        const data = await api<Snapshot>("/infrastructure/nodes", { signal: c.signal });
        if (!c.signal.aborted) {
          if (typeof data?.enabled !== "boolean" || !Array.isArray(data.nodes)) {
            throw new Error("Invalid node telemetry response");
          }
          setSnapshot(data);
          setError("");
        }
      } catch (e) {
        if (!c.signal.aborted) {
          setSnapshot((s) => s && { ...s, nodes: s.nodes.map(markStale) });
          setError(String(e));
        }
      }
      if (!c.signal.aborted) timer = setTimeout(refresh, 5000);
    }
    void refresh();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [generation]);
  return { snapshot, error };
}
