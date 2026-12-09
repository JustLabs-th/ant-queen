"use client";

import { useEffect, useId, useState } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog, PanelHeading } from "./ui";

type Preview = {
  policy: {
    sandbox: string;
    approvals: string;
    web_search: string;
    writable_roots: string[];
    network: { enabled: boolean };
    commands: { enabled: boolean; rules: { prefix: string[]; decision: string }[] };
  };
  unmapped: string[];
  dropped: string[];
};

type SavedDraft = { policy: Preview["policy"]; reviewed: boolean };

type PreviewResult = {
  active: boolean;
  unpublished: string[];
  company: Preview;
  drafts: Record<string, SavedDraft>;
  roles: { role: string; tool_set: string; preview: Preview }[];
};

function Policy({ preview }: { preview: Preview }) {
  const { policy, unmapped, dropped } = preview;
  return (
    <>
      <dl className="inspector-metrics">
        <div>
          <dt>Sandbox</dt>
          <dd>{policy.sandbox}</dd>
        </div>
        <div>
          <dt>Approvals</dt>
          <dd>{policy.approvals}</dd>
        </div>
        <div>
          <dt>Network</dt>
          <dd>{policy.network.enabled ? "Enabled" : "Disabled"}</dd>
        </div>
        <div>
          <dt>Commands</dt>
          <dd>{policy.commands.enabled ? "Enabled" : "Disabled"}</dd>
        </div>
        <div>
          <dt>Web search</dt>
          <dd>{policy.web_search}</dd>
        </div>
      </dl>
      {policy.writable_roots.length > 0 && (
        <p>Additional writable folders: {policy.writable_roots.join(", ")}</p>
      )}
      {policy.commands.rules.length > 0 && (
        <ul aria-label="Command rules">
          {policy.commands.rules.map((rule, index) => (
            <li key={index}>
              <code>{rule.prefix.join(" ")}</code> · {rule.decision}
            </li>
          ))}
        </ul>
      )}
      {unmapped.length > 0 ? (
        <>
          <p>Needs review before migration</p>
          <ul>
            {unmapped.map((restriction, index) => (
              <li key={index}>{restriction}</li>
            ))}
          </ul>
        </>
      ) : (
        <p>All checked settings can be converted.</p>
      )}
      {dropped.length > 0 && (
        <>
          <p>Dropped (Codex has no counterpart)</p>
          <ul aria-label="Dropped settings">
            {dropped.map((setting, index) => (
              <li key={index}>{setting}</li>
            ))}
          </ul>
        </>
      )}
    </>
  );
}

function DraftEditor({
  label,
  role,
  initial,
  savedDraft,
  onDraft,
}: {
  label: string;
  role?: string;
  initial: Preview["policy"];
  savedDraft?: SavedDraft;
  onDraft: (draft: SavedDraft) => void;
}) {
  const id = useId();
  const [text, setText] = useState(() => JSON.stringify(savedDraft?.policy ?? initial, null, 2));
  const [saved, setSaved] = useState(savedDraft);
  const [confirming, setConfirming] = useState(false);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");

  async function save() {
    setSaving(true);
    setMessage("");
    setError("");
    try {
      const policy: unknown = JSON.parse(text);
      const saved = await api<Preview["policy"]>("/settings/drones-policy-draft", {
        method: "PUT",
        body: JSON.stringify({ role, policy }),
      });
      setText(JSON.stringify(saved, null, 2));
      const draft = { policy: saved, reviewed: false };
      setSaved(draft);
      onDraft(draft);
      setMessage("Draft saved.");
    } catch (cause) {
      setError(String(cause));
    } finally {
      setSaving(false);
    }
  }

  async function confirmReview() {
    if (!saved) return;
    setSaving(true);
    setMessage("");
    setError("");
    try {
      await api("/settings/drones-policy-draft/review", {
        method: "POST",
        body: JSON.stringify({ role, policy: saved.policy }),
      });
      const draft = { ...saved, reviewed: true };
      setSaved(draft);
      onDraft(draft);
      setConfirming(false);
      setMessage("Draft review confirmed.");
    } catch (cause) {
      setConfirming(false);
      setError(String(cause));
    } finally {
      setSaving(false);
    }
  }

  const savedVersionIsOpen = !!saved && text === JSON.stringify(saved.policy, null, 2);
  return (
    <details>
      <summary>Edit draft</summary>
      <label className="option" htmlFor={id}>
        {label} draft
      </label>
      <textarea
        id={id}
        rows={12}
        value={text}
        onChange={(event) => setText(event.target.value)}
        disabled={saving}
      />
      <button type="button" className="button" disabled={saving} onClick={() => void save()}>
        {saving ? "Saving…" : "Save draft"}
      </button>
      {savedVersionIsOpen &&
        (saved?.reviewed ? (
          <p>Reviewed draft</p>
        ) : (
          <button
            type="button"
            className="button"
            disabled={saving}
            onClick={() => setConfirming(true)}
          >
            Review draft
          </button>
        ))}
      {confirming && (
        <ConfirmDialog
          title="Confirm Drones policy review?"
          confirmLabel="Confirm review"
          busy={saving}
          onConfirm={() => void confirmReview()}
          onCancel={() => {
            if (!saving) setConfirming(false);
          }}
        >
          <p>
            Confirm that you reviewed this saved draft and the settings that need migration review.
            Active policy stays in place.
          </p>
        </ConfirmDialog>
      )}
      {message && <p role="status">{message}</p>}
      {error && <p role="alert">{error}</p>}
    </details>
  );
}

function PolicyRelease({ data, onPublished }: { data: PreviewResult; onPublished: () => void }) {
  const [open, setOpen] = useState(false);
  const [decision, setDecision] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const required = [
    { scope: "company", label: "Company defaults" },
    ...data.roles
      .filter((role) => role.tool_set)
      .map(({ role }) => ({ scope: "role:" + role, label: role })),
  ];
  const missing = required.filter(({ scope }) => !data.drafts[scope]?.reviewed);

  async function publish() {
    if (busy || !decision.trim() || missing.length) return;
    setBusy(true);
    setError("");
    try {
      const policies = Object.fromEntries(
        required.map(({ scope }) => [scope, data.drafts[scope].policy]),
      );
      await api("/settings/drones-policy-release", {
        method: "POST",
        body: JSON.stringify({ policies, decision }),
      });
      setOpen(false);
      onPublished();
    } catch (cause) {
      setError(String(cause));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="option">
      {data.active && <p role="status">A Drones policy release is active.</p>}
      {data.unpublished.length > 0 && (
        <p role="alert" className="error">
          Not in the active release: {data.unpublished.join(", ")}. People with these roles cannot
          start Drones until you publish again.
        </p>
      )}
      {missing.length > 0 && (
        <p>Waiting for review: {missing.map(({ label }) => label).join(", ")}</p>
      )}
      <button
        type="button"
        className="button"
        disabled={missing.length > 0}
        onClick={() => setOpen(true)}
      >
        Activate reviewed policies
      </button>
      {open && (
        <ConfirmDialog
          title="Activate reviewed Drones policies?"
          confirmLabel="Activate policies"
          busy={busy}
          confirmDisabled={!decision.trim()}
          onConfirm={() => void publish()}
          onCancel={() => {
            if (!busy) setOpen(false);
          }}
        >
          <p>
            New Drones sessions will receive these policies. Explain how you resolved the legacy
            settings that could not be converted.
          </p>
          <label className="option">
            Migration decision
            <textarea
              rows={3}
              maxLength={1000}
              value={decision}
              disabled={busy}
              onChange={(event) => setDecision(event.target.value)}
            />
          </label>
          {error && <p role="alert">{error}</p>}
        </ConfirmDialog>
      )}
    </div>
  );
}

export function DronesPolicyPreview({ generation }: { generation: number }) {
  const [data, setData] = useState<PreviewResult>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    api<PreviewResult>("/settings/drones-policy-preview", { signal: controller.signal }).then(
      (result) => {
        if (!controller.signal.aborted) {
          setData(result);
          setError("");
        }
      },
      (cause: unknown) => {
        if (!controller.signal.aborted) setError(String(cause));
      },
    );
    return () => controller.abort();
  }, [generation]);

  function updateDraft(scope: string, draft: SavedDraft) {
    setData((current) =>
      current ? { ...current, drafts: { ...current.drafts, [scope]: draft } } : current,
    );
  }
  return (
    <section className="panel">
      <PanelHeading
        title="Drones Policy Preview"
        description="Preview company defaults and each role on its own. Saved drafts do not change active policy."
      />
      <div className="settings-body">
        {error && <p role="alert">{error}</p>}
        {!data && !error && <p role="status">Loading policy preview…</p>}
        {data && (
          <>
            <details open>
              <summary>Company defaults</summary>
              <Policy preview={data.company} />
              <DraftEditor
                label="Company defaults"
                initial={data.company.policy}
                savedDraft={data.drafts.company}
                onDraft={(draft) => updateDraft("company", draft)}
              />
            </details>
            <PolicyRelease
              data={data}
              onPublished={() =>
                setData((current) => (current ? { ...current, active: true } : current))
              }
            />
            {data.roles.map(({ role, tool_set, preview }) => (
              <details key={role}>
                <summary>
                  {role}
                  {tool_set ? ` · ${tool_set}` : ""}
                </summary>
                <Policy preview={preview} />
                <DraftEditor
                  label={role}
                  role={role}
                  initial={preview.policy}
                  savedDraft={data.drafts["role:" + role]}
                  onDraft={(draft) => updateDraft("role:" + role, draft)}
                />
              </details>
            ))}
          </>
        )}
      </div>
    </section>
  );
}
