"use client";
import type { MachineService } from "@/lib/machines";
import type { ParamPatch } from "@/lib/url-state";
import { PageLink } from "./page-link";
import { Modal } from "./ui";

const elsewhere = { section: null, node: null, tab: null };
const providers: ParamPatch = { ...elsewhere, view: "providers" };
const models: ParamPatch = { ...elsewhere, view: "models" };
const replicas: ParamPatch = { section: "replicas", tab: "replicas", node: null };

/** Why a direct provider blocks start and stop, and the order in which to move it to the pool. */
export function DirectProviderSteps({
  service,
  onClose,
}: {
  service: MachineService;
  onClose: () => void;
}) {
  return (
    <Modal
      title={`Send all requests for ${service.id} through its pool`}
      description="A provider calls this engine directly. Draining the pool would not stop those requests, so Queen will not start or stop the service."
      onClose={onClose}
      footer={
        <button type="button" onClick={onClose}>
          Close
        </button>
      }
    >
      <p>{service.actions.stop?.message ?? service.actions.start?.message}</p>
      <ol className="request-steps">
        <li>
          Create a provider for pool {service.pool}, unless there is one.{" "}
          <PageLink to={replicas}>Open replicas</PageLink>
        </li>
        <li>
          Point every model alias that uses the direct provider at the pool provider. Prices and
          limits stay with the alias, so check them there.{" "}
          <PageLink to={models}>Open models</PageLink>
        </li>
        <li>
          Delete the direct provider. Queen refuses while an alias still uses it. One that comes
          from the gateway configuration is removed there by its operator.{" "}
          <PageLink to={providers}>Open providers</PageLink>
        </li>
      </ol>
    </Modal>
  );
}
