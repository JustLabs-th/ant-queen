"use client";
import { useEffect, useState } from "react";
import { api, APIError } from "@/lib/api";
import { CloseIcon, ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

/** What a user role holds. Lists are one entry per line in the form. */
export type RoleSpec = {
  tools: { allow: string[]; deny: string[] };
  rules: { allow: string[]; deny: string[] };
  paths: string[];
  network: { hosts: string[] };
  skills: { allow: string[]; create: boolean };
  mode: { default: string; max: string };
  approval: { always_ask: string[] };
  limits: { max_steps: number; shell_timeout_seconds: number; max_file_kb: number };
  instructions: string;
};
export type UserRole = { name: string; description: string; builtin: boolean; spec: RoleSpec };
export type UserRolesView = {
  roles: UserRole[];
  defaults: { member: string; admin: string };
  /** How many groups and people hold each role. */
  used: Record<string, number>;
};

const modes = [
  ["", "Not set"],
  ["plan", "Plan (read only)"],
  ["default", "Default (asks before changes)"],
  ["accept-edits", "Accept edits"],
  ["auto", "Auto"],
] as const;

const lines = (s: string) =>
  s
    .split("\n")
    .map((x) => x.trim())
    .filter(Boolean);
const text = (l: string[]) => l.join("\n");

/** Loads the roles, and reloads when `generation` changes or `reload` is called. */
export function useUserRoles(generation: number) {
  const [view, setView] = useState<UserRolesView | null>(null);
  const [error, setError] = useState("");
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    api<UserRolesView>("/user-roles", { signal: c.signal })
      .then((v) => {
        setView(v);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [generation, tick]);
  return { view, setView, error, reload: () => setTick((t) => t + 1) };
}

/** Pick any number of roles; saves on every change. */
export function RolePicker({
  roles,
  value,
  onChange,
  disabled,
  label,
}: {
  roles: UserRole[];
  value: string[];
  onChange: (next: string[]) => void;
  disabled?: boolean;
  label: string;
}) {
  return (
    <details>
      <summary aria-label={label}>
        {value.length ? (
          <span className="chips">
            {value.map((r) => (
              <span className="chip" key={r}>
                {r}
              </span>
            ))}
          </span>
        ) : (
          <span className="hint">None</span>
        )}
      </summary>
      <div className="stack">
        {roles.map((r) => (
          <label className="checkbox" key={r.name}>
            <input
              type="checkbox"
              disabled={disabled}
              checked={value.includes(r.name)}
              onChange={(e) =>
                onChange(e.target.checked ? [...value, r.name] : value.filter((v) => v !== r.name))
              }
            />
            {r.name}
          </label>
        ))}
      </div>
    </details>
  );
}

const empty: RoleSpec = {
  tools: { allow: [], deny: [] },
  rules: { allow: [], deny: [] },
  paths: [],
  network: { hosts: [] },
  skills: { allow: [], create: false },
  mode: { default: "", max: "" },
  approval: { always_ask: [] },
  limits: { max_steps: 0, shell_timeout_seconds: 0, max_file_kb: 0 },
  instructions: "",
};

/** Step 1: make the roles people can be given. */
export function UserRolesPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const { view, setView, error: loadError } = useUserRoles(generation);
  const [editing, setEditing] = useState<{ name: string; description: string; spec: RoleSpec; isNew: boolean } | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function run(fn: () => Promise<UserRolesView>) {
    setBusy(true);
    try {
      setView(await fn());
      setError("");
      return true;
    } catch (e) {
      setError(e instanceof APIError ? e.message : String(e));
      return false;
    } finally {
      setBusy(false);
    }
  }

  if (!view)
    return (
      <section className="panel">
        <ErrorNote error={loadError} />
        {!loadError ? (
          <p role="status" className="loading">
            Loading…
          </p>
        ) : null}
      </section>
    );
  return (
    <>
      <section className="panel">
        <PanelHeading
          title="Tool roles"
          description="What a person may make an agent do in ant-drones and on workers. This is separate from what they may do in this console (Single sign-on). Make the roles here; then map groups to them and choose the defaults under Access, or give a role to one person on the People page."
        >
          {canEdit && !editing ? (
            <button
              className="primary"
              onClick={() => setEditing({ name: "", description: "", spec: empty, isNew: true })}
            >
              New role
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={editing ? "" : error} />
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Role</th>
                <th>What it allows</th>
                <th>In use</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {view.roles.map((r) => (
                <tr key={r.name}>
                  <td>
                    <strong>{r.name}</strong> {r.builtin ? <span className="chip-source">ready-made</span> : null}
                  </td>
                  <td>
                    {r.description || <span className="hint">No description</span>}
                    <small>
                      {r.spec.tools.allow.length ? `Allows ${r.spec.tools.allow.join(", ")}. ` : ""}
                      {r.spec.tools.deny.length ? `Denies ${r.spec.tools.deny.join(", ")}. ` : ""}
                      {r.spec.mode.max ? `Most permissive mode: ${r.spec.mode.max}. ` : ""}
                      {r.spec.limits.max_steps ? `Up to ${r.spec.limits.max_steps} steps.` : ""}
                    </small>
                  </td>
                  <td>
                    {view.used[r.name] ?? 0}
                    {view.defaults.member === r.name ? <small>member default</small> : null}
                    {view.defaults.admin === r.name ? <small>admin default</small> : null}
                  </td>
                  <td>
                    {canEdit ? (
                      <span className="actions">
                        <button
                          onClick={() =>
                            setEditing({
                              name: r.builtin ? `${r.name}-copy` : r.name,
                              description: r.description,
                              spec: r.spec,
                              isNew: r.builtin,
                            })
                          }
                        >
                          {r.builtin ? "Copy" : "Edit"}
                        </button>
                        {r.builtin ? null : <button onClick={() => setRemoving(r.name)}>Remove</button>}
                      </span>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      {editing ? (
        <aside className="panel side-panel" aria-labelledby="role-form-title">
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              const d = new FormData(e.currentTarget);
              const spec: RoleSpec = {
                tools: { allow: lines(String(d.get("tools_allow"))), deny: lines(String(d.get("tools_deny"))) },
                rules: { allow: lines(String(d.get("rules_allow"))), deny: lines(String(d.get("rules_deny"))) },
                paths: lines(String(d.get("paths"))),
                network: { hosts: lines(String(d.get("hosts"))) },
                skills: { allow: lines(String(d.get("skills_allow"))), create: d.get("skills_create") === "on" },
                mode: { default: String(d.get("mode_default")), max: String(d.get("mode_max")) },
                approval: { always_ask: lines(String(d.get("always_ask"))) },
                limits: {
                  max_steps: Number(d.get("max_steps") || 0),
                  shell_timeout_seconds: Number(d.get("shell_timeout") || 0),
                  max_file_kb: Number(d.get("max_file_kb") || 0),
                },
                instructions: String(d.get("instructions")),
              };
              const name = String(d.get("name")).trim();
              void run(() =>
                api<UserRolesView>(`/user-roles/${encodeURIComponent(name)}`, {
                  method: "PUT",
                  body: JSON.stringify({ description: String(d.get("description")), spec }),
                }),
              ).then((ok) => {
                if (ok) setEditing(null);
              });
            }}
          >
            <div className="side-head">
              <h2 id="role-form-title">{editing.isNew ? "New role" : `Edit ${editing.name}`}</h2>
              <button type="button" className="icon" aria-label="Close" onClick={() => setEditing(null)}>
                <CloseIcon />
              </button>
            </div>
            <ErrorNote error={error} />
            <label className="field">
              Name
              <input
                name="name"
                required
                readOnly={!editing.isNew}
                defaultValue={editing.name}
                pattern="[A-Za-z0-9._\-]{1,64}"
                title="letters, digits, dot, dash and underscore"
                autoComplete="off"
              />
            </label>
            <label className="field">
              Description
              <input name="description" maxLength={500} defaultValue={editing.description} />
            </label>
            <label className="field">
              Tools allowed
              <textarea name="tools_allow" rows={3} spellCheck={false} defaultValue={text(editing.spec.tools.allow)} />
              <small>One tool per line, such as read_file or grep. “*” allows every tool.</small>
            </label>
            <label className="field">
              Tools denied
              <textarea name="tools_deny" rows={2} spellCheck={false} defaultValue={text(editing.spec.tools.deny)} />
              <small>A denied tool stays denied even if another of the person’s roles allows it.</small>
            </label>
            <label className="field">
              Rules allowed
              <textarea name="rules_allow" rows={2} spellCheck={false} defaultValue={text(editing.spec.rules.allow)} placeholder="shell(cargo test*)" />
            </label>
            <label className="field">
              Rules denied
              <textarea name="rules_deny" rows={2} spellCheck={false} defaultValue={text(editing.spec.rules.deny)} placeholder="write(**/.env)" />
            </label>
            <label className="field">
              Folders
              <textarea name="paths" rows={2} spellCheck={false} defaultValue={text(editing.spec.paths)} />
            </label>
            <label className="field">
              Web hosts
              <textarea name="hosts" rows={2} spellCheck={false} defaultValue={text(editing.spec.network.hosts)} />
              <small>Hosts web_fetch may reach. Empty means none.</small>
            </label>
            <label className="field">
              Skills allowed
              <textarea name="skills_allow" rows={2} spellCheck={false} defaultValue={text(editing.spec.skills.allow)} />
            </label>
            <label className="checkbox">
              <input name="skills_create" type="checkbox" defaultChecked={editing.spec.skills.create} />
              May create new skills
            </label>
            <label className="field">
              Starting mode
              <select name="mode_default" defaultValue={editing.spec.mode.default}>
                {modes.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Most permissive mode
              <select name="mode_max" defaultValue={editing.spec.mode.max}>
                {modes.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Always ask before
              <textarea name="always_ask" rows={2} spellCheck={false} defaultValue={text(editing.spec.approval.always_ask)} placeholder="shell" />
            </label>
            <div className="split-fields">
              <label className="field">
                Max steps
                <input name="max_steps" type="number" min={0} defaultValue={editing.spec.limits.max_steps || ""} placeholder="No limit" />
              </label>
              <label className="field">
                Shell timeout, seconds
                <input name="shell_timeout" type="number" min={0} defaultValue={editing.spec.limits.shell_timeout_seconds || ""} placeholder="No limit" />
              </label>
              <label className="field">
                Largest file, KB
                <input name="max_file_kb" type="number" min={0} defaultValue={editing.spec.limits.max_file_kb || ""} placeholder="No limit" />
              </label>
            </div>
            <label className="field">
              Instructions
              <textarea name="instructions" rows={3} defaultValue={editing.spec.instructions} />
              <small>Added to the system prompt.</small>
            </label>
            <div className="actions">
              <button className="primary" disabled={busy}>
                {busy ? "Saving…" : "Save role"}
              </button>
              <button type="button" onClick={() => setEditing(null)}>
                Cancel
              </button>
            </div>
          </form>
        </aside>
      ) : null}
      {removing ? (
        <ConfirmDialog
          title={`Remove ${removing}?`}
          confirmLabel="Remove"
          busy={busy}
          onCancel={() => setRemoving(null)}
          onConfirm={() =>
            void run(() => api<UserRolesView>(`/user-roles/${encodeURIComponent(removing)}`, { method: "DELETE" })).then((ok) => {
              if (ok) setRemoving(null);
            })
          }
        >
          <p>
            The role is removed from every group and person that has it. People who are left with no role get the
            default for their kind.
          </p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}
