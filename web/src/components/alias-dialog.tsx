"use client";
import { useState } from "react";
import { api, type Model } from "@/lib/api";
import { ModelEditor } from "./settings";
import { ErrorNote, Modal } from "./ui";

export type AliasTarget = { provider: string; model: string; kind: "pool" | "registered_engine" };

/** Names one exact model an engine serves. It only adds a name; an existing alias is never replaced. */
export function AliasDialog({
  target,
  taken,
  onClose,
  onCreated,
}: {
  target: AliasTarget;
  /** Alias names that already exist. */
  taken: string[];
  onClose: () => void;
  onCreated: (alias: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function save(alias: string, model: Model) {
    if (busy) return;
    if (taken.includes(alias)) {
      setError(
        "Alias already exists. Choose a new name; existing aliases are never replaced here.",
      );
      return;
    }
    if (model.provider !== target.provider || model.model !== target.model) {
      setError("Model selection changed. Refresh and select again.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const path =
        target.kind === "pool"
          ? "/infrastructure/pool-model-aliases"
          : "/infrastructure/engine-providers/" + encodeURIComponent(target.provider) + "/aliases";
      await api(path, { method: "POST", body: JSON.stringify({ alias, model }) });
      onCreated(alias);
    } catch (e) {
      setError(String(e));
      setBusy(false);
    }
  }

  return (
    <Modal
      title="Add alias"
      description={`${target.provider} → ${target.model}`}
      busy={busy}
      onClose={onClose}
    >
      <p>
        Enter explicit limits and any metadata you know; Queen rechecks the exact model and target
        before saving.
      </p>
      <ErrorNote error={error} />
      <ModelEditor
        name=""
        providers={[target.provider]}
        model={{
          provider: target.provider,
          model: target.model,
          max_input_tokens: 0,
          max_output_tokens: 0,
          input_usd_per_million: 0,
          output_usd_per_million: 0,
        }}
        fixedMapping
        bare
        onCancel={() => {
          if (!busy) onClose();
        }}
        onSave={save}
      />
    </Modal>
  );
}
