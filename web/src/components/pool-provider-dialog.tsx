"use client";
import { useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote, Modal } from "./ui";

/** Creates the provider that sends requests to a pool, so that draining the pool really stops them. */
export function PoolProviderDialog({
  pools,
  suggestedName = "",
  onClose,
  onCreated,
}: {
  /** The pools to choose from, each with the model IDs seen on it. */
  pools: { name: string; models: string[] }[];
  suggestedName?: string;
  onClose: () => void;
  onCreated: (provider: string) => void;
}) {
  const [pool, setPool] = useState(pools[0]?.name ?? "");
  const [name, setName] = useState(suggestedName);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const chosen = pools.find((p) => p.name === pool);
  const valid = !!chosen && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name);

  async function create() {
    if (!valid || busy) return;
    setBusy(true);
    setError("");
    try {
      await api("/infrastructure/pool-providers/" + encodeURIComponent(name), {
        method: "PUT",
        body: JSON.stringify({ pool }),
      });
      onCreated(name);
    } catch (e) {
      setError(String(e));
      setBusy(false);
    }
  }

  return (
    <Modal
      title="Create pool provider"
      description="Route through Fleet using a separate routing credential. Existing direct aliases are never moved automatically."
      busy={busy}
      onClose={onClose}
      footer={
        <>
          <button type="button" disabled={busy} onClick={onClose}>
            Cancel
          </button>
          <button
            type="submit"
            form="pool-provider-form"
            className="primary"
            disabled={busy || !valid}
          >
            Save pool provider
          </button>
        </>
      }
    >
      <ErrorNote error={error} />
      <form
        id="pool-provider-form"
        className="stack"
        onSubmit={(e) => {
          e.preventDefault();
          void create();
        }}
      >
        <fieldset className="form-pair" disabled={busy}>
          <label className="field">
            Pool
            <select value={pool} onChange={(e) => setPool(e.target.value)}>
              {pools.map((p) => (
                <option key={p.name}>{p.name}</option>
              ))}
            </select>
          </label>
          <label className="field">
            Pool provider name
            <input value={name} maxLength={64} onChange={(e) => setName(e.target.value)} required />
          </label>
        </fieldset>
        <p>Discovered model IDs: {chosen?.models.join(" · ") || "None yet"}</p>
      </form>
    </Modal>
  );
}
