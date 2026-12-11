"use client";

import { type ReactNode, useEffect, useState } from "react";
import { api } from "@/lib/api";
import {
  approvalPolicies,
  commandDecisions,
  formPolicy,
  policyForm,
  sandboxes,
  webSearchModes,
  type CodexPolicy,
  type PolicyForm,
} from "@/lib/drones-policy-form";
import { ConfirmDialog, PanelHeading } from "./ui";

type SavedDraft = { policy: CodexPolicy; reviewed: boolean };

type PreviewResult = {
  active: boolean;
  unpublished: string[];
  /** The published policy of each scope, or the starter policy before any release. */
  company: CodexPolicy;
  drafts: Record<string, SavedDraft>;
  roles: { role: string; tool_set: string; policy: CodexPolicy }[];
};

function Policy({ policy }: { policy: CodexPolicy }) {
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
    </>
  );
}

function PolicyFields({
  form,
  disabled,
  onChange,
}: {
  form: PolicyForm;
  disabled: boolean;
  onChange: (form: PolicyForm) => void;
}) {
  const set = (change: Partial<PolicyForm>) => onChange({ ...form, ...change });
  const setRule = (index: number, change: Partial<PolicyForm["rules"][number]>) =>
    set({ rules: form.rules.map((rule, i) => (i === index ? { ...rule, ...change } : rule)) });
  const readOnly = form.sandbox === "read-only";
  return (
    <fieldset className="stack" disabled={disabled}>
      <label className="field">
        Sandbox
        <select value={form.sandbox} onChange={(event) => set({ sandbox: event.target.value })}>
          {sandboxes.map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
      </label>
      <label className="field">
        Approvals
        <select value={form.approvals} onChange={(event) => set({ approvals: event.target.value })}>
          {approvalPolicies.map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
        <small>Every role must use the company&apos;s value.</small>
      </label>
      <label className="field">
        Additional writable folders
        <textarea
          rows={3}
          value={form.writableRoots}
          disabled={readOnly}
          onChange={(event) => set({ writableRoots: event.target.value })}
        />
        <small>One folder per line. A read-only sandbox writes nowhere.</small>
      </label>
      <label className="checkbox">
        <input
          type="checkbox"
          checked={form.network && !readOnly}
          disabled={readOnly}
          onChange={(event) => set({ network: event.target.checked })}
        />
        Network for commands
      </label>
      <label className="checkbox">
        <input
          type="checkbox"
          checked={form.commands}
          onChange={(event) => set({ commands: event.target.checked })}
        />
        Commands
      </label>
      <fieldset className="field">
        <legend>Command rules</legend>
        {form.rules.map((rule, index) => (
          <div className="form-pair" key={index}>
            <label className="field">
              Command starts with
              <input
                value={rule.prefix}
                placeholder="git push"
                onChange={(event) => setRule(index, { prefix: event.target.value })}
              />
            </label>
            <label className="field">
              Decision
              <select
                value={rule.decision}
                onChange={(event) => setRule(index, { decision: event.target.value })}
              >
                {commandDecisions.map((value) => (
                  <option key={value}>{value}</option>
                ))}
              </select>
            </label>
            <label className="field">
              Reason shown
              <input
                value={rule.justification}
                onChange={(event) => setRule(index, { justification: event.target.value })}
              />
            </label>
            <button
              type="button"
              className="button"
              onClick={() => set({ rules: form.rules.filter((_, i) => i !== index) })}
            >
              Remove rule
            </button>
          </div>
        ))}
        <button
          type="button"
          className="button"
          onClick={() =>
            set({
              rules: [...form.rules, { prefix: "", decision: "forbidden", justification: "" }],
            })
          }
        >
          Add rule
        </button>
      </fieldset>
      <label className="field">
        Web search
        <select value={form.webSearch} onChange={(event) => set({ webSearch: event.target.value })}>
          {webSearchModes.map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
      </label>
      <label className="field">
        Instructions
        <textarea
          rows={4}
          value={form.instructions}
          onChange={(event) => set({ instructions: event.target.value })}
        />
      </label>
    </fieldset>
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
  initial: CodexPolicy;
  savedDraft?: SavedDraft;
  onDraft: (draft: SavedDraft) => void;
}) {
  const [form, setForm] = useState(() => policyForm(savedDraft?.policy ?? initial));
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
      const saved = await api<CodexPolicy>("/settings/drones-policy-draft", {
        method: "PUT",
        body: JSON.stringify({ role, policy: formPolicy(form) }),
      });
      setForm(policyForm(saved));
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

  const savedVersionIsOpen =
    !!saved &&
    JSON.stringify(formPolicy(form)) === JSON.stringify(formPolicy(policyForm(saved.policy)));
  return (
    <details>
      <summary>Edit draft</summary>
      <p className="option">{label} draft</p>
      <PolicyFields form={form} disabled={saving} onChange={setForm} />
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
          <p>Confirm that you reviewed this saved draft. Active policy stays in place.</p>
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
            New Drones sessions receive these policies, and sessions on workers under the old ones
            end. Say what changed and why; it is kept in the audit log.
          </p>
          <label className="option">
            What changed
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

type FileExport = { toml: string };

// One file IT deploys to machines (docs/codex-deployment.md), built when asked for: requirements.toml from the
// published release, queen.toml from queen's public address.
function FileForIT({ name, path, children }: { name: string; path: string; children: ReactNode }) {
  const [result, setResult] = useState<FileExport>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function load() {
    setBusy(true);
    setError("");
    try {
      setResult(await api<FileExport>(path));
    } catch (cause) {
      setError(String(cause));
    } finally {
      setBusy(false);
    }
  }

  function download(toml: string) {
    const url = URL.createObjectURL(new Blob([toml], { type: "application/toml" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = name;
    link.click();
    URL.revokeObjectURL(url);
  }

  return (
    <>
      <p>{children}</p>
      <button type="button" className="button" disabled={busy} onClick={() => void load()}>
        {busy ? "Building…" : `Build ${name}`}
      </button>
      {error && <p role="alert">{error}</p>}
      {result && (
        <>
          <pre aria-label={name}>{result.toml}</pre>
          <button type="button" className="button" onClick={() => download(result.toml)}>
            Download {name}
          </button>
        </>
      )}
    </>
  );
}

function ExportForIT({ active }: { active: boolean }) {
  return (
    <details>
      <summary>Export for IT</summary>
      <FileForIT name="queen.toml" path="/settings/queen-file">
        A queen.toml tells ant-drones and ant-worker on a machine where this Ant Queen is. When its
        address changes, IT deploys the new file; nothing is rebuilt and no worker enrolls again.
      </FileForIT>
      {active && (
        <FileForIT name="requirements.toml" path="/settings/codex-requirements">
          A requirements.toml makes Codex itself refuse anything looser than the published policy on
          a machine, whoever starts it. IT deploys it with their device management.
        </FileForIT>
      )}
    </details>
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
        title="Drones Policy"
        description="What Codex may do, for the company and each role. Edit a draft, review it, then activate the reviewed drafts together. Saved drafts do not change the active policy."
      />
      <div className="settings-body">
        {error && <p role="alert">{error}</p>}
        {!data && !error && <p role="status">Loading the Drones policy…</p>}
        {data && (
          <>
            <details open>
              <summary>Company defaults</summary>
              <Policy policy={data.company} />
              <DraftEditor
                label="Company defaults"
                initial={data.company}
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
            <ExportForIT active={data.active} />
            {data.roles.map(({ role, tool_set, policy }) => (
              <details key={role}>
                <summary>
                  {role}
                  {tool_set ? ` · ${tool_set}` : ""}
                </summary>
                <Policy policy={policy} />
                <DraftEditor
                  label={role}
                  role={role}
                  initial={policy}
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
