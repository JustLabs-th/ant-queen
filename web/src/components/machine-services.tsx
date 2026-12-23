"use client";
import {
  checkLabel,
  machineTraffic,
  trafficLabel,
  type MachineCapabilities,
  type MachineService,
} from "@/lib/machines";
import type { ParamPatch } from "@/lib/url-state";
import { PageLink } from "./page-link";
import { Empty, ErrorNote, PanelHeading, StatusPill, sentence } from "./ui";

/** The existing page that starts this service; this list itself never sends a command. */
export const startLink = (service: MachineService): ParamPatch =>
  service.profile
    ? { section: "placement", tab: "activate", node: null }
    : { section: "replicas", tab: "replicas", node: null };

/** Whether a service runs. "Running" is good news here; for a request the same word means unfinished. */
export const ServiceStatus = ({ status }: { status: string }) => (
  <StatusPill state={status === "running" ? "completed" : status} label={sentence(status)} />
);

/** Where a refusal is resolved. Reasons without a page of their own only show their message. */
const nextLinks: Record<string, { label: string; to: ParamPatch }> = {
  register_profile: { label: "Register profile", to: { section: "replicas", tab: "replicas" } },
  drain_first: { label: "Open replicas", to: { section: "replicas", tab: "replicas" } },
  open_operations: { label: "Open maintenance", to: { section: "operations", tab: "maintenance" } },
  open_deployments: { label: "Open activation", to: { section: "placement", tab: "activate" } },
  check_metrics: { label: "Check metrics", to: { section: "replicas", tab: "replicas" } },
};

/** The services of one machine: what each is doing, whether it gets requests, and what is possible. */
export function MachineServices({
  capabilities,
  onRequirements,
}: {
  capabilities?: MachineCapabilities;
  onRequirements: () => void;
}) {
  const services = capabilities?.services ?? [];
  const running = services.some((s) => s.source === "fleet" && s.status === "running");
  return (
    <section className="panel" aria-label="Services">
      <PanelHeading
        title="Services"
        description="A service can be running without receiving requests, so the two are shown apart."
      />
      {!capabilities ? (
        <Empty title="Services unknown">
          The controller has not answered, so Queen offers no action on this machine.
        </Empty>
      ) : services.length === 0 ? (
        <Empty title="No service assigned">
          <p>{capabilities.actions.start?.message}</p>
          <button type="button" onClick={onRequirements}>
            View requirements
          </button>
        </Empty>
      ) : (
        <table className="machine-table">
          <thead>
            <tr>
              <th scope="col">Service</th>
              <th scope="col">Engine</th>
              <th scope="col">Traffic</th>
              <th scope="col">Start</th>
              <th scope="col">Stop</th>
            </tr>
          </thead>
          <tbody>
            {services.map((s) => (
              <tr key={`${s.source}/${s.id}`}>
                <td>
                  <strong>{s.id}</strong>
                  <small>{s.pool ? `Pool ${s.pool}` : "Not in a pool"}</small>
                  {s.models.length > 0 && <small>{s.models.join(", ")}</small>}
                  <ErrorNote error={s.error ?? ""} />
                </td>
                <td data-label="Engine">
                  {s.engine} <ServiceStatus status={s.status} />
                </td>
                <td data-label="Traffic">
                  {trafficLabel(s.traffic)}
                  {s.in_flight > 0 && <small>{s.in_flight} in progress</small>}
                </td>
                <td data-label="Start">
                  <ActionState service={s} action="start" onRequirements={onRequirements} />
                </td>
                <td data-label="Stop">
                  <ActionState service={s} action="stop" onRequirements={onRequirements} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {running && (
        <p className="hint panel-note">
          Placement unverified: Queen has not confirmed which GPU a running service uses.
        </p>
      )}
    </section>
  );
}

function ActionState({
  service,
  action,
  onRequirements,
}: {
  service: MachineService;
  action: "start" | "stop";
  onRequirements: () => void;
}) {
  const capability = service.actions[action];
  if (!capability) return <>Unknown</>;
  if (action === "start" && service.status === "running") return <>Already running</>;
  if (capability.allowed)
    return (
      <PageLink
        className="button"
        to={
          action === "start"
            ? startLink(service)
            : { section: "replicas", tab: "replicas", node: null }
        }
        label={`${sentence(action)} ${service.id}`}
      >
        {sentence(action)}
      </PageLink>
    );
  const next = capability.next ? nextLinks[capability.next] : undefined;
  return (
    <>
      <span>{capability.message}</span>
      {capability.next === "view_profile_requirements" && (
        <button type="button" className="text-link" onClick={onRequirements}>
          View requirements
        </button>
      )}
      {next && (
        <PageLink className="text-link" to={{ ...next.to, node: null }}>
          {next.label}
        </PageLink>
      )}
    </>
  );
}

const checkTone = {
  passed: "completed",
  failed: "failed",
  unknown: "pending",
  not_checked: "pending",
};

/** Every prerequisite with its own result, so a good connection is not read as ready to run. */
export function MachineChecks({ capabilities }: { capabilities?: MachineCapabilities }) {
  if (!capabilities) return null;
  return (
    <section className="panel" aria-label="Checks">
      <PanelHeading
        title="Checks"
        description="Made by the controller, from the address it would send commands to."
      />
      <ul className="check-list divided">
        {capabilities.checks.map((c) => (
          <li key={c.id}>
            <StatusPill state={checkTone[c.status]} label={sentence(c.status)} />
            <strong>{checkLabel[c.id] ?? c.id}</strong>
            <span>{c.detail}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** Connection, service and traffic side by side: each can be fine while another is not. */
export function MachineStatus({
  connection,
  capabilities,
}: {
  connection: string;
  capabilities?: MachineCapabilities;
}) {
  const services = capabilities?.services ?? [];
  const running = services.filter((s) => s.status === "running").length;
  const service = !capabilities
    ? "Unknown"
    : !services.length
      ? "None assigned"
      : running
        ? `${running} of ${services.length} running`
        : services.every((s) => s.status === "stopped")
          ? "Stopped"
          : "Unknown";
  return (
    <dl className="facts">
      <div>
        <dt>Connection</dt>
        <dd>
          <StatusPill state={connection} />
        </dd>
      </div>
      <div>
        <dt>Service</dt>
        <dd>{service}</dd>
      </div>
      <div>
        <dt>Traffic</dt>
        <dd>{trafficLabel(machineTraffic(capabilities))}</dd>
      </div>
    </dl>
  );
}
