"use client";
import { checkLabel, profileRequest, type MachineCapabilities } from "@/lib/machines";
import { CopyButton } from "./copy-button";
import type { Machine } from "./node-card";
import { Modal } from "./ui";

/** What is missing before Queen may start a service here, and the request to give the operator. */
export function ProfileRequirements({
  machine,
  gpus,
  capabilities,
  onClose,
}: {
  machine: Machine;
  gpus: string[];
  capabilities?: MachineCapabilities;
  onClose: () => void;
}) {
  const request = profileRequest({ ...machine, gpus });
  const open = capabilities?.checks.filter((c) => c.status !== "passed") ?? [];
  return (
    <Modal
      title={`Let Queen manage services on ${machine.id}`}
      description="Only the controller's operator can allow this. Adding a machine here never gives Queen permission to run anything on it."
      onClose={onClose}
      footer={
        <button type="button" onClick={onClose}>
          Close
        </button>
      }
    >
      {open.length > 0 && (
        <>
          <h3>Still to confirm</h3>
          <ul className="check-list">
            {open.map((c) => (
              <li key={c.id}>
                <strong>{checkLabel[c.id] ?? c.id}</strong> {c.detail}
              </li>
            ))}
          </ul>
        </>
      )}
      <h3>Request for the operator</h3>
      <ol className="request-steps">
        <li>
          Prepare the service, model files and start, stop wrappers on the machine. The check script
          in deploy/infrastructure/pilot reports what is missing without changing anything.
        </li>
        {machine.source === "registry" && (
          <li>
            Remove {machine.id} from this page first. A machine belongs either to this list or to
            the controller configuration, and the controller refuses to start when both name it.
          </li>
        )}
        <li>
          Fill in the values in angle brackets, keep only the GPUs this service may use, merge this
          into the controller configuration and restart the controller.
        </li>
      </ol>
      <pre className="mono request-text" tabIndex={0} aria-label="Controller configuration request">
        {request}
      </pre>
      <div className="actions">
        <CopyButton value={request} label="Copy the configuration request" />
      </div>
    </Modal>
  );
}
