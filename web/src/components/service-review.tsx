"use client";
import type { ReactNode } from "react";
import { useImpact } from "./change-impact";
import { memory, useNodeTelemetry } from "./node-telemetry";

/** What a review needs to know about a replica. */
export type ReviewedReplica = {
  id: string;
  node: string;
  pool: string;
  engine?: string;
  state: string;
  ready: boolean;
  models: string[];
  in_flight: number;
  benchmark_model?: string;
  supervised?: boolean;
  devices?: string[];
  model_revision?: string;
};

const Facts = ({ facts }: { facts: [string, ReactNode][] }) => (
  <dl className="facts compact">
    {facts.map(([label, value]) => (
      <div key={label}>
        <dt>{label}</dt>
        <dd>{value}</dd>
      </div>
    ))}
  </dl>
);

/** Exactly what a start would run and where, and who shares the machine with it. */
export function StartReview({
  replica: r,
  replicas,
}: {
  replica: ReviewedReplica;
  replicas: ReviewedReplica[];
}) {
  const { snapshot } = useNodeTelemetry(0);
  const machine = snapshot?.nodes.find((n) => n.id === r.node);
  const readable = machine?.status === "online" || machine?.status === "degraded";
  const gpus = r.devices?.map((uuid) => {
    const gpu = machine?.gpus.find((g) => g.uuid === uuid);
    return gpu ? `${gpu.name} (${uuid})` : uuid;
  });
  const neighbours = replicas.filter((o) => o.node === r.node && o.id !== r.id);
  const impact = useImpact("pool", r.pool);
  return (
    <div className="stack">
      <Facts
        facts={[
          ["Machine", r.node],
          ["Service", r.id],
          ["Engine", r.engine ?? "vllm"],
          ["Model", r.benchmark_model || r.models.join(", ") || "Not read yet"],
          ["Model revision", r.model_revision || "Not checked by this profile"],
          ["GPUs", gpus?.join(", ") || "Not checked by this profile"],
          [
            machine?.kind === "gb10" ? "Shared memory in use" : "System memory in use",
            readable ? memory(machine.memory_used_mib, machine.memory_total_mib) : "Unknown",
          ],
          ["Pool", r.pool],
          [
            "Also on this machine",
            neighbours.map((o) => `${o.id} (${o.state})`).join(", ") || "No other service in Queen",
          ],
        ]}
      />
      {impact.panel}
    </div>
  );
}

/** Who loses what when this replica stops taking requests. */
export function StopReview({
  replica: r,
  replicas,
}: {
  replica: ReviewedReplica;
  replicas: ReviewedReplica[];
}) {
  const others = replicas.filter(
    (o) =>
      o.pool === r.pool &&
      o.id !== r.id &&
      o.state === "active" &&
      o.ready &&
      r.models.some((m) => o.models.includes(m)),
  );
  const impact = useImpact("pool", r.pool);
  return (
    <div className="stack">
      <Facts
        facts={[
          ["Machine", r.node],
          ["Pool", r.pool],
          ["Requests in progress", r.in_flight],
          ["Ready to take over", others.map((o) => o.id).join(", ") || "None"],
        ]}
      />
      {impact.panel}
    </div>
  );
}
