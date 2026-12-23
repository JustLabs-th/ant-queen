"use client";
import {
  machineState,
  machineStates,
  machineTraffic,
  matchesFilter,
  memoryLines,
  modeLabel,
  seenText,
  startableService,
  trafficLabel,
  type MachineCapabilities,
  type MachineService,
} from "@/lib/machines";
import { useUrlState } from "@/lib/url-state";
import { HardwareArt } from "./hardware-art";
import { ServiceStatus, startLink } from "./machine-services";
import type { EngineRef } from "./machines-data";
import { detectedKind, hardwareName, type Machine } from "./node-card";
import type { NodeSample } from "./node-telemetry";
import { PageLink } from "./page-link";
import { Empty } from "./ui";

type Row = {
  machine: Machine;
  sample?: NodeSample;
  capabilities?: MachineCapabilities;
  engines: EngineRef[];
};

/** Every machine with what it is doing now and the one thing to do next. */
export function MachineTable({ rows, now }: { rows: Row[]; now: number }) {
  const [params, setParams] = useUrlState();
  const filter = { text: params.q ?? "", state: params.state ?? "", pool: params.pool ?? "" };
  const known = rows.map((row) => ({ ...row, state: machineState(row.sample, row.capabilities) }));
  const pools = [
    ...new Set(rows.flatMap((r) => r.capabilities?.services.flatMap((s) => s.pool ?? []) ?? [])),
  ].sort();
  const shown = known.filter((r) => matchesFilter(r.machine, r.capabilities, r.state, filter));
  return (
    <section className="panel" aria-label="Machines">
      <p className="machine-counts" role="status">
        <strong>
          {rows.length} {rows.length === 1 ? "machine" : "machines"}
        </strong>
        {machineStates.map(({ id, label }) => {
          const count = known.filter((r) => r.state === id).length;
          return count ? (
            <span key={id}>
              {label}: {count}
            </span>
          ) : null;
        })}
      </p>
      <div className="machine-filters">
        <label className="field">
          Search
          <input
            type="search"
            value={filter.text}
            placeholder="Machine or model"
            onChange={(e) => setParams({ q: e.target.value })}
          />
        </label>
        <label className="field">
          State
          <select value={filter.state} onChange={(e) => setParams({ state: e.target.value })}>
            <option value="">All states</option>
            {machineStates.map((s) => (
              <option key={s.id} value={s.id}>
                {s.label}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          Pool
          <select value={filter.pool} onChange={(e) => setParams({ pool: e.target.value })}>
            <option value="">All pools</option>
            {pools.map((pool) => (
              <option key={pool} value={pool}>
                {pool}
              </option>
            ))}
          </select>
        </label>
      </div>
      {shown.length ? (
        <table className="machine-table">
          <thead>
            <tr>
              <th scope="col">Machine</th>
              <th scope="col">Memory</th>
              <th scope="col">Service</th>
              <th scope="col">Traffic</th>
              <th scope="col">Action</th>
            </tr>
          </thead>
          <tbody>
            {shown.map((row) => (
              <MachineRow key={row.machine.id} {...row} now={now} />
            ))}
          </tbody>
        </table>
      ) : (
        <Empty title="No machine matches">
          <button type="button" onClick={() => setParams({ q: null, state: null, pool: null })}>
            Clear filters
          </button>
        </Empty>
      )}
    </section>
  );
}

function MachineRow({
  machine,
  sample,
  capabilities,
  engines,
  state,
  now,
}: Row & { state: string; now: number }) {
  const kind = detectedKind(machine, sample);
  const open = { node: machine.id, tab: null };
  const startable = startableService(capabilities);
  return (
    <tr>
      <td>
        <div className="machine-cell">
          <div className="machine-thumb">
            <HardwareArt kind={kind} />
          </div>
          <div>
            <PageLink to={open} label={`${machine.id}, open machine`}>
              <strong>{machine.id}</strong>
            </PageLink>
            <small>{hardwareName(kind, sample)}</small>
            <small>
              {capabilities ? modeLabel[capabilities.mode] : "Control unknown"} ·{" "}
              {seenText(sample, now)}
            </small>
          </div>
        </div>
      </td>
      <td data-label="Memory">
        {memoryLines(sample).map((line) => (
          <div key={line}>{line}</div>
        ))}
      </td>
      <td data-label="Service">
        <ServiceNames capabilities={capabilities} engines={engines} />
      </td>
      <td data-label="Traffic">{trafficLabel(machineTraffic(capabilities))}</td>
      <td>
        {state === "attention" ? (
          <PageLink to={open} className="button" label={`Diagnose ${machine.id}`}>
            Diagnose
          </PageLink>
        ) : startable ? (
          <PageLink
            to={startLink(startable)}
            className="button primary"
            label={`Start model on ${machine.id}`}
          >
            Start model
          </PageLink>
        ) : (
          <PageLink to={open} className="button" label={`Open ${machine.id}`}>
            Open
          </PageLink>
        )}
      </td>
    </tr>
  );
}

const serviceLine = (s: MachineService) => (s.source === "engine" ? `${s.id} · ${s.engine}` : s.id);

/** Services from the controller, or the registered engines while the controller's answer is missing. */
function ServiceNames({
  capabilities,
  engines,
}: {
  capabilities?: MachineCapabilities;
  engines: EngineRef[];
}) {
  if (!capabilities)
    return engines.length ? (
      engines.map((e) => (
        <div key={e.name}>
          {e.name} · {e.engine}
        </div>
      ))
    ) : (
      <>Unknown</>
    );
  if (!capabilities.services.length) return <span className="hint">No service assigned</span>;
  return capabilities.services.map((s) => (
    <div key={`${s.source}/${s.id}`} className="service-line">
      <span>{serviceLine(s)}</span> <ServiceStatus status={s.status} />
    </div>
  ));
}
