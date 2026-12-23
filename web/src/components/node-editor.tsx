"use client";

import { useState, type ReactNode } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, Modal } from "./ui";

export type Hardware = "auto" | "gb10" | "nvidia";
type Draft = {
  id: string;
  host: string;
  port: number;
  user: string;
  kind: Hardware;
  cluster: string;
  fingerprint: string;
  revision: string;
};
export type NodeRecord = Draft & { source: "config" | "registry" };
export type Registry = { enabled: boolean; nodes: NodeRecord[] };
type Connection = {
  fingerprint: string;
  verified: boolean;
  kind?: Hardware;
  sample?: {
    gpus: { name: string }[];
    memory_total_mib: number | null;
    cpu_pct: number | null;
  };
};

export const nodeEndpoint = "/infrastructure/node-registry";
const freshDraft = (): Draft => ({
  id: "",
  host: "",
  port: 22,
  user: "queen-infra",
  kind: "auto",
  cluster: "",
  fingerprint: "",
  revision: "",
});
export const kindLabel = (kind: Hardware) =>
  kind === "gb10" ? "GB10 / unified memory" : kind === "nvidia" ? "NVIDIA GPU" : "Auto detect";

/** The dialog that adds a node, or edits a registry node, from connection details to a saved record. */
export function NodeEditor({
  node,
  intro,
  onClose,
  onSaved,
}: {
  node?: NodeRecord;
  /** Shown above the connection details, for a page that has something to say or ask first. */
  intro?: ReactNode;
  onClose: () => void;
  onSaved: (saved: NodeRecord) => void;
}) {
  const [draft, setDraft] = useState<Draft>(() => {
    if (!node) return freshDraft();
    // Omit the source marker from the strict request body.
    const { source, ...fields } = node;
    void source;
    return { ...freshDraft(), ...fields };
  });
  const [connection, setConnection] = useState<Connection | null>(null);
  const [confirmFingerprint, setConfirmFingerprint] = useState("");
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");

  function update(patch: Partial<Draft>) {
    setDraft((d) => ({ ...d, ...patch, fingerprint: "" }));
    setConnection(null);
    setConfirmFingerprint("");
    setActionError("");
  }

  async function test(verified: boolean) {
    setBusy(true);
    setActionError("");
    // Always begin with unauthenticated discovery. The independently obtained
    // fingerprint must match the displayed candidate before authentication.
    const fingerprint = verified ? confirmFingerprint.trim() : "";
    try {
      const result = await api<Connection>(nodeEndpoint + "/test", {
        method: "POST",
        body: JSON.stringify({ ...draft, fingerprint }),
      });
      setConnection(result);
      if (!verified) setConfirmFingerprint("");
      else setDraft({ ...draft, fingerprint: result.fingerprint });
    } catch (e) {
      setActionError(String(e));
      if (verified) setConnection((c) => (c ? { ...c, verified: false } : null));
      else setConnection(null);
    } finally {
      setBusy(false);
    }
  }

  async function save() {
    if (!connection?.verified) return;
    setBusy(true);
    setActionError("");
    try {
      const saved = await api<NodeRecord>(nodeEndpoint + "/" + encodeURIComponent(draft.id), {
        method: "PUT",
        body: JSON.stringify({
          ...draft,
          kind: connection.kind,
          fingerprint: connection.fingerprint,
        }),
      });
      onSaved(saved);
    } catch (e) {
      setActionError(String(e));
      // A failed revalidation invalidates the successful test.
      setConnection((c) => (c ? { ...c, verified: false } : null));
      setBusy(false);
    }
  }

  // Kept by hand in step with nodeID and sshUser in internal/infrastructure
  // (monitor.go, node_registry.go): change them together.
  const valid =
    /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(draft.id) &&
    draft.host.trim() !== "" &&
    Number.isInteger(draft.port) &&
    draft.port >= 1 &&
    draft.port <= 65535 &&
    /^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(draft.user) &&
    (!draft.cluster || /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(draft.cluster));

  return (
    <Modal
      title={draft.revision ? "Edit node" : "Add compute node"}
      description="Enter the connection details, verify the host identity, then test and save."
      busy={busy}
      onClose={onClose}
      footer={
        <>
          <button type="button" disabled={busy} onClick={onClose}>
            Cancel
          </button>
          <button
            type="button"
            className="primary"
            disabled={busy || !connection?.verified}
            onClick={() => void save()}
          >
            Save node
          </button>
        </>
      }
    >
      <ErrorNote error={actionError} />
      {intro}
      <fieldset className="stack" disabled={busy}>
        <legend className="visually-hidden">Connection details</legend>
        <div className="form-pair">
          <label className="field">
            Node ID
            <input
              value={draft.id}
              maxLength={64}
              readOnly={!!draft.revision}
              onChange={(e) => update({ id: e.target.value })}
              placeholder="gpu-server-01"
            />
          </label>
          <label className="field">
            IP address
            <input
              value={draft.host}
              onChange={(e) => update({ host: e.target.value })}
              placeholder="192.0.2.10"
            />
          </label>
        </div>
        <div className="form-pair">
          <label className="field">
            SSH port
            <input
              type="number"
              min={1}
              max={65535}
              value={draft.port || ""}
              onChange={(e) => update({ port: Number(e.target.value) })}
            />
          </label>
          <label className="field">
            SSH user
            <input value={draft.user} onChange={(e) => update({ user: e.target.value })} />
          </label>
        </div>
        <div className="form-pair">
          <label className="field">
            Hardware type
            <select
              value={draft.kind}
              onChange={(e) => update({ kind: e.target.value as Hardware })}
            >
              <option value="auto">Auto detect</option>
              <option value="gb10">DGX Spark / GB10</option>
              <option value="nvidia">NVIDIA discrete GPU</option>
            </select>
          </label>
          <label className="field">
            Cluster (optional)
            <input
              value={draft.cluster ?? ""}
              onChange={(e) => update({ cluster: e.target.value })}
              placeholder="coding-lab"
            />
          </label>
        </div>
      </fieldset>
      <p className="hint">
        Use a literal allowed IP and a preconfigured dedicated SSH account. Private keys stay on the
        controller.
      </p>
      <div className="actions">
        <button type="button" disabled={busy || !valid} onClick={() => void test(false)}>
          Discover host fingerprint
        </button>
      </div>
      {connection && (
        <div className="stack">
          <h4>Verify SSH host identity</h4>
          <p>
            {connection.verified ? "Verified fingerprint" : "Candidate (unverified)"}:{" "}
            <code className="mono">{connection.fingerprint}</code>
          </p>
          <p className="hint">On the intended server or a trusted console, run:</p>
          <pre className="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256</pre>
          <label className="field">
            Paste the independently verified SHA256 fingerprint
            <input
              value={confirmFingerprint}
              disabled={busy}
              onChange={(e) => {
                setConfirmFingerprint(e.target.value);
                setConnection((c) => (c ? { ...c, verified: false } : null));
              }}
              placeholder="SHA256:…"
            />
          </label>
          <div className="actions">
            <button
              type="button"
              disabled={busy || confirmFingerprint.trim() !== connection.fingerprint}
              onClick={() => void test(true)}
            >
              Test connection
            </button>
          </div>
          {connection.verified && (
            <div role="status" className="notice">
              <p>Connection verified · {kindLabel(connection.kind ?? "auto")}</p>
              <p>GPU: {connection.sample?.gpus.map((g) => g.name).join(", ") || "—"}</p>
              <p>
                System memory:{" "}
                {connection.sample?.memory_total_mib == null
                  ? "—"
                  : (connection.sample.memory_total_mib / 1024).toFixed(1) + " GiB"}
              </p>
            </div>
          )}
        </div>
      )}
      <p className="hint">
        {busy
          ? "Working… bounded SSH connection check in progress."
          : "Save rechecks the pinned host and detected hardware."}
      </p>
    </Modal>
  );
}

/** Confirms and performs the removal of a registry node from monitoring. */
export function RemoveNodeDialog({
  node,
  onClose,
  onRemoved,
}: {
  node: NodeRecord;
  onClose: () => void;
  onRemoved: (removed: NodeRecord) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function remove() {
    setBusy(true);
    setError("");
    try {
      await api(nodeEndpoint + "/" + encodeURIComponent(node.id), {
        method: "DELETE",
        body: JSON.stringify({ revision: node.revision }),
      });
      onRemoved(node);
    } catch (e) {
      setError(String(e));
      setBusy(false);
    }
  }
  return (
    <ConfirmDialog
      title={`Remove ${node.id}?`}
      confirmLabel="Remove"
      busy={busy}
      onCancel={onClose}
      onConfirm={() => void remove()}
    >
      <p>It leaves monitoring. This will not stop its services or delete files on the host.</p>
      <ErrorNote error={error} />
    </ConfirmDialog>
  );
}
