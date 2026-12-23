"use client";
import type { Machine } from "./node-card";
import type { NodeRecord } from "./node-editor";
import { Modal } from "./ui";

/** What a changed SSH identity means and how to settle it. Queen never accepts a new key by itself. */
export function IdentityReview({
  machine,
  record,
  onCheck,
  onClose,
}: {
  machine: Machine;
  record?: NodeRecord;
  /** Opens the connection check. Absent when this person or this page cannot change the machine. */
  onCheck?: () => void;
  onClose: () => void;
}) {
  return (
    <Modal
      title={`Review the identity of ${machine.id}`}
      description="The machine answered with a different SSH key than the one Queen trusts, so Queen stopped connecting to it."
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose}>
            Close
          </button>
          {onCheck && (
            <button type="button" className="primary" onClick={onCheck}>
              Check the new identity
            </button>
          )}
        </>
      }
    >
      <p>
        This is expected after the machine was reinstalled or its SSH keys were replaced. Otherwise
        something else may be answering at this address: do not continue.
      </p>
      {record?.fingerprint && (
        <p>
          Trusted until now: <code className="mono">{record.fingerprint}</code>
        </p>
      )}
      <ol className="request-steps">
        <li>Ask the machine&apos;s administrator whether its SSH key was changed, and when.</li>
        <li>
          Have them read the new fingerprint on the machine or a trusted console, not over this
          connection:
          <pre className="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256</pre>
        </li>
        {machine.source === "config" ? (
          <li>
            This machine belongs to the controller configuration. Its operator replaces the
            machine&apos;s line in the known_hosts file named there; Queen reads it on the next
            connection.
          </li>
        ) : onCheck ? (
          <li>Check the new identity here and paste that fingerprint to confirm it.</li>
        ) : (
          <li>An owner then confirms that fingerprint on this page.</li>
        )}
      </ol>
    </Modal>
  );
}
