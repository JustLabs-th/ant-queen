"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

type Settings = { capture_encryption: boolean };

/** Gateway-wide settings. Everyone with Admin can read them; only an Owner can change them. */
export function SettingsPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const [settings, setSettings] = useState<Settings | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmOff, setConfirmOff] = useState(false);

  useEffect(() => {
    const c = new AbortController();
    api<Settings>("/settings", { signal: c.signal })
      .then((s) => {
        setSettings(s);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation]);

  async function save(on: boolean) {
    setBusy(true);
    try {
      const s = await api<Settings>("/settings", {
        method: "PUT",
        body: JSON.stringify({ capture_encryption: on }),
      });
      setSettings(s);
      setError("");
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setConfirmOff(false);
    }
  }

  const on = settings?.capture_encryption ?? true;
  return (
    <section className="panel">
      <PanelHeading
        title="Conversation logs"
        description="Every request and response through the gateway is recorded so it can be reviewed in Requests."
      />
      <ErrorNote error={error} />
      {settings === null && !error ? (
        <p role="status" className="loading">
          Loading settings…
        </p>
      ) : (
        <>
          <label className="checkbox">
            <input
              type="checkbox"
              checked={on}
              disabled={!canEdit || busy}
              onChange={(e) => (e.target.checked ? save(true) : setConfirmOff(true))}
            />
            Encrypt stored conversations
          </label>
          <p className="hint">
            {on
              ? "Prompts, replies and tool traffic are encrypted with the gateway encryption key before they are written to the database and archive. Without that key they cannot be read, even from a stolen backup."
              : "New conversations are stored as plain text. Anyone who can read the database, the archive files or a backup can read them, without the gateway encryption key and without an audit record."}
          </p>
          <p className="hint">
            A change applies to requests that start afterwards. Conversations already stored keep
            the way they were saved and stay readable. Provider API keys are always encrypted,
            whatever this setting says.
          </p>
          {!canEdit ? <p className="hint">Only an Owner can change this.</p> : null}
        </>
      )}
      {confirmOff ? (
        <ConfirmDialog
          title="Store new conversations unencrypted?"
          confirmLabel="Turn off encryption"
          busy={busy}
          onCancel={() => setConfirmOff(false)}
          onConfirm={() => save(false)}
        >
          <p>
            From now on, prompts and replies are written as plain text. Anyone with access to the
            database, the archive storage or a backup can read them, and those reads leave no record
            in the audit log. Conversations stored so far stay encrypted.
          </p>
          <p>This change is recorded in the audit log.</p>
        </ConfirmDialog>
      ) : null}
    </section>
  );
}
