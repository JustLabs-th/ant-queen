"use client";
import { useEffect, useState } from "react";
import { api, APIError } from "@/lib/api";
import { CloseIcon, ConfirmDialog, ErrorNote, PanelHeading } from "./ui";

/** What a tool set holds. Lists are one entry per line in the form. */
export type ToolSpec = {
  tools: { allow: string[]; deny: string[] };
  rules: { allow: string[]; deny: string[] };
  paths: string[];
  network: { hosts: string[] };
  skills: { allow: string[]; create: boolean };
  mode: { default: string; max: string };
  approval: { always_ask: string[] };
  limits: { max_steps: number; shell_timeout_seconds: number; max_file_kb: number };
  /** The boundary shell commands run inside on the person's computer; `outside` is whether a command may
   * leave it ("" says nothing, "ask", "never"). */
  sandbox: { mode: string; readable: string[]; outside: string };
  instructions: string;
};
export type ToolSet = { name: string; description: string; builtin: boolean; spec: ToolSpec };
export type ConsoleAccess = "none" | "viewer" | "admin" | "owner";
export type Role = {
  name: string;
  description: string;
  builtin: boolean;
  tool_set: string;
  policies: string[];
  console: ConsoleAccess;
  read_conversations: boolean;
};
export type RolesView = {
  tool_sets: ToolSet[];
  roles: Role[];
  /** Policies a role may list. */
  policies: string[];
  /** Identity-provider groups that are mapped to roles. */
  groups: { name: string; roles: string[] }[];
  /** The role for a person who has none; empty means they get nothing. */
  default_role: string;
  /** How many groups and people hold each role, and how many roles use each tool set. */
  used: Record<string, number>;
  tool_set_used: Record<string, number>;
};

export const consoleLabel: Record<ConsoleAccess, string> = {
  none: "No console",
  viewer: "Viewer",
  admin: "Admin",
  owner: "Owner",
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

// The tools ant-drones ships, by the name the agent sees. Keep in step with crates/ant-core/src/tools.
const toolGroups: [string, [string, string][]][] = [
  [
    "Read and search",
    [
      ["read_file", "Read files"],
      ["glob", "Find files by name"],
      ["grep", "Search inside files"],
    ],
  ],
  [
    "Change files",
    [
      ["write_file", "Create or overwrite files"],
      ["edit_file", "Edit a file"],
      ["multi_edit", "Several edits in one file"],
    ],
  ],
  [
    "Run commands",
    [
      ["shell", "Run shell commands"],
      ["shell_output", "Read output of a background command"],
      ["shell_kill", "Stop a background command"],
    ],
  ],
  [
    "Web",
    [
      ["web_fetch", "Fetch a web page"],
      ["web_search", "Search the web"],
    ],
  ],
  [
    "Documents",
    [
      ["docx_edit", "Word documents"],
      ["xlsx_edit", "Excel workbooks"],
      ["notebook_edit", "Jupyter notebooks"],
    ],
  ],
  [
    "Working with the person",
    [
      ["ask_user", "Ask the person a question"],
      ["todo_write", "Keep a task list"],
      ["task", "Start a subagent"],
      ["skill", "Load a skill"],
      ["create_skill", "Create a skill"],
      ["remember_lesson", "Remember a lesson"],
    ],
  ],
];
const knownTools = new Set(toolGroups.flatMap(([, tools]) => tools.map(([n]) => n)));

// The tools as a table with a checkbox per row. Submits through a hidden field named `name`, one tool per line, so
// the form reads it like the text areas around it. With `allowAll`, a switch above the table means "*" (every
// tool) and dims the rows. Names that are not in the list (a pattern such as github__*) stay in "Other".
function ToolPicker({
  name,
  value,
  allowAll,
  emptyMeans,
}: {
  name: string;
  value: string[];
  allowAll?: boolean;
  emptyMeans: string;
}) {
  const [every, setEvery] = useState(() => !!allowAll && value.includes("*"));
  const [picked, setPicked] = useState(() => new Set(value.filter((v) => knownTools.has(v))));
  const [other, setOther] = useState(() =>
    text(value.filter((v) => !knownTools.has(v) && !(allowAll && v === "*"))),
  );
  const all = every ? ["*"] : [...picked, ...lines(other)];
  const names = [...knownTools];
  const ticked = names.filter((n) => picked.has(n)).length;
  const toggle = (tool: string, on: boolean) =>
    setPicked((p) => {
      const n = new Set(p);
      if (on) n.add(tool);
      else n.delete(tool);
      return n;
    });
  return (
    <fieldset className="field tool-picker">
      <input type="hidden" name={name} value={all.join("\n")} />
      {allowAll ? (
        <label className="checkbox">
          <input type="checkbox" checked={every} onChange={(e) => setEvery(e.target.checked)} />
          <strong>Allow all tools</strong>
        </label>
      ) : null}
      <div className="table-scroll tool-table" aria-disabled={every}>
        <table>
          <thead>
            <tr>
              <th style={{ width: 36 }}>
                <input
                  type="checkbox"
                  aria-label="Select every tool in the list"
                  disabled={every}
                  checked={ticked === names.length}
                  ref={(el) => {
                    if (el) el.indeterminate = ticked > 0 && ticked < names.length;
                  }}
                  onChange={(e) => setPicked(new Set(e.target.checked ? names : []))}
                />
              </th>
              <th>Tool</th>
              <th>Name</th>
            </tr>
          </thead>
          <tbody>
            {toolGroups.map(([group, tools]) => [
              <tr key={group} className="group-row">
                <td colSpan={3}>{group}</td>
              </tr>,
              ...tools.map(([tool, label]) => (
                <tr key={tool}>
                  <td>
                    <input
                      type="checkbox"
                      aria-label={label}
                      disabled={every}
                      checked={every || picked.has(tool)}
                      onChange={(e) => toggle(tool, e.target.checked)}
                    />
                  </td>
                  <td>{label}</td>
                  <td>
                    <code>{tool}</code>
                  </td>
                </tr>
              )),
            ])}
          </tbody>
        </table>
      </div>
      {every ? null : (
        <label className="field">
          Other (one per line, “*” matches any ending, such as github__*)
          <textarea
            rows={2}
            spellCheck={false}
            value={other}
            onChange={(e) => setOther(e.target.value)}
          />
        </label>
      )}
      <small>
        {every ? "Every tool is allowed." : all.length ? `${all.length} selected.` : emptyMeans}
      </small>
    </fieldset>
  );
}

/** Loads the roles, and reloads when `generation` changes or `reload` is called. */
export function useRoles(generation: number) {
  const [view, setView] = useState<RolesView | null>(null);
  const [error, setError] = useState("");
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    api<RolesView>("/roles", { signal: c.signal })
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

/** Run a change that answers with the whole view again. */
function useChange(setView: (v: RolesView) => void) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function run(fn: () => Promise<RolesView>) {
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
  return { busy, error, setError, run };
}

function Loading({ error }: { error: string }) {
  return (
    <section className="panel">
      <ErrorNote error={error} />
      {!error ? (
        <p role="status" className="loading">
          Loading…
        </p>
      ) : null}
    </section>
  );
}

/** Pick any number of roles; saves on every change. */
export function RolePicker({
  roles,
  value,
  onChange,
  disabled,
  label,
}: {
  roles: { name: string }[];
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

type Editing = { role: Role; isNew: boolean };

/**
 * Roles: what a group or a person gets. A role is a tool set (what an agent may do), policies (which models,
 * and how much) and access to this console. Below the roles: which groups have which, and the default.
 */
export function RolesPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const { view, setView, error: loadError } = useRoles(generation);
  const { busy, error, setError, run } = useChange((v) => setView(v));
  const [editing, setEditing] = useState<Editing | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const [adding, setAdding] = useState("");
  const [addRole, setAddRole] = useState("");

  if (!view) return <Loading error={loadError} />;
  const blank: Role = {
    name: "",
    description: "",
    builtin: false,
    tool_set: "",
    policies: [],
    console: "none",
    read_conversations: false,
  };
  const firstRole =
    addRole || view.roles.find((r) => r.name === "reader")?.name || view.roles[0]?.name || "";
  const putGroup = (name: string, next: string[]) =>
    run(() =>
      api<RolesView>("/role-groups", {
        method: "PUT",
        body: JSON.stringify({ name, roles: next }),
      }),
    );
  return (
    <>
      <section className="panel">
        <PanelHeading
          title="Roles"
          description="A role says what a person gets: a tool set (what an agent may do for them), policies (which models, and how much) and access to this console. Map identity-provider groups to roles below, or give a role to one person on the People page."
        >
          {canEdit && !editing ? (
            <button className="primary" onClick={() => setEditing({ role: blank, isNew: true })}>
              New role
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={editing ? "" : error} />
        <div className="table-scroll">
          <table className="roomy">
            <thead>
              <tr>
                <th>Role</th>
                <th>Tool set</th>
                <th>Policies</th>
                <th>This console</th>
                <th>In use</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {view.roles.map((r) => (
                <tr key={r.name}>
                  <td>
                    <strong>{r.name}</strong>{" "}
                    {r.builtin ? <span className="chip-source">ready-made</span> : null}
                    {r.description ? <small>{r.description}</small> : null}
                  </td>
                  <td>
                    {r.tool_set ? (
                      <span className="chip">{r.tool_set}</span>
                    ) : (
                      <span className="hint">None: no tools</span>
                    )}
                  </td>
                  <td>
                    {r.policies.length ? (
                      <span className="chips">
                        {r.policies.map((p) => (
                          <span className="chip" key={p}>
                            {p}
                          </span>
                        ))}
                      </span>
                    ) : (
                      <span className="hint">None: no models</span>
                    )}
                  </td>
                  <td>
                    {consoleLabel[r.console]}
                    {r.read_conversations ? <small>reads conversations</small> : null}
                  </td>
                  <td>
                    {view.used[r.name] ?? 0}
                    {view.default_role === r.name ? <small>default</small> : null}
                  </td>
                  <td>
                    {canEdit ? (
                      <span className="actions">
                        <button
                          onClick={() =>
                            setEditing({
                              role: r.builtin
                                ? { ...r, name: `${r.name}-copy`, builtin: false }
                                : r,
                              isNew: r.builtin,
                            })
                          }
                        >
                          {r.builtin ? "Copy" : "Edit"}
                        </button>
                        <button onClick={() => setRemoving(r.name)}>Remove</button>
                      </span>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="panel">
        <PanelHeading
          title="Who gets which role"
          description="Group names are the ones under “Groups queen read” on the Single sign-on page. A person in several groups gets all of their roles, added together."
        />
        <ErrorNote error={editing ? "" : error} />
        <div className="table-scroll">
          <table className="roomy">
            <thead>
              <tr>
                <th>Group</th>
                <th>Roles</th>
              </tr>
            </thead>
            <tbody>
              {view.groups.map((g) => (
                <tr key={g.name}>
                  <td>
                    <code>{g.name}</code>
                  </td>
                  <td>
                    <RolePicker
                      label={`Roles for ${g.name}`}
                      roles={view.roles}
                      value={g.roles}
                      disabled={!canEdit || busy}
                      onChange={(next) => void putGroup(g.name, next)}
                    />
                  </td>
                </tr>
              ))}
              {!view.groups.length ? (
                <tr>
                  <td colSpan={2}>
                    <span className="hint">No group is mapped yet.</span>
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
        {canEdit ? (
          <form
            className="inline-setting"
            onSubmit={(e) => {
              e.preventDefault();
              const name = adding.trim();
              if (name && firstRole)
                void putGroup(name, [
                  ...(view.groups.find((g) => g.name === name.replace(/^\//, ""))?.roles ?? []),
                  firstRole,
                ]).then((ok) => {
                  if (ok) setAdding("");
                });
            }}
          >
            <div className="split-fields">
              <label className="field">
                Map a group to a role
                <input
                  value={adding}
                  onChange={(e) => setAdding(e.target.value)}
                  maxLength={200}
                  spellCheck={false}
                  autoComplete="off"
                  placeholder="ai-user"
                />
                <small>A leading “/” is ignored.</small>
              </label>
              <label className="field">
                Role
                <select value={firstRole} onChange={(e) => setAddRole(e.target.value)}>
                  {view.roles.map((x) => (
                    <option key={x.name} value={x.name}>
                      {x.name}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            <div className="actions">
              <button className="primary" disabled={busy || !adding.trim() || !firstRole}>
                Add
              </button>
            </div>
          </form>
        ) : null}
        <div className="inline-setting">
          <strong>Default role</strong>
          <p className="hint">
            For a person who signs in and has no role from a group or by hand. With none chosen,
            such a person gets nothing: no console and no tools. Choose one only to let everyone who
            can sign in have it.
          </p>
          <label className="field">
            Default role
            <select
              value={view.default_role}
              disabled={!canEdit || busy}
              onChange={(e) =>
                void run(() =>
                  api<RolesView>("/role-default", {
                    method: "PUT",
                    body: JSON.stringify({ role: e.target.value }),
                  }),
                )
              }
            >
              <option value="">None</option>
              {view.roles.map((x) => (
                <option key={x.name} value={x.name}>
                  {x.name}
                </option>
              ))}
            </select>
          </label>
        </div>
      </section>

      {editing ? (
        <aside className="panel side-panel" aria-labelledby="role-form-title">
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              const d = new FormData(e.currentTarget);
              const name = String(d.get("name")).trim();
              void run(() =>
                api<RolesView>(`/roles/${encodeURIComponent(name)}`, {
                  method: "PUT",
                  body: JSON.stringify({
                    description: String(d.get("description")),
                    tool_set: String(d.get("tool_set")),
                    policies: d.getAll("policy").map(String),
                    console: String(d.get("console")),
                    read_conversations: d.get("read_conversations") === "on",
                  }),
                }),
              ).then((ok) => {
                if (ok) setEditing(null);
              });
            }}
          >
            <div className="side-head">
              <h2 id="role-form-title">
                {editing.isNew ? "New role" : `Edit ${editing.role.name}`}
              </h2>
              <button
                type="button"
                className="icon"
                aria-label="Close"
                onClick={() => setEditing(null)}
              >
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
                defaultValue={editing.role.name}
                pattern="[A-Za-z0-9._\-]{1,64}"
                title="letters, digits, dot, dash and underscore"
                autoComplete="off"
              />
            </label>
            <label className="field">
              Description
              <input name="description" maxLength={500} defaultValue={editing.role.description} />
            </label>
            <label className="field">
              Tool set
              <select name="tool_set" defaultValue={editing.role.tool_set}>
                <option value="">None (no tools)</option>
                {view.tool_sets.map((t) => (
                  <option key={t.name} value={t.name}>
                    {t.name}
                  </option>
                ))}
              </select>
              <small>
                What an agent may do for the person. A person needs a role with a tool set to sign
                in to ant-drones.
              </small>
            </label>
            <fieldset className="field">
              <legend>Policies</legend>
              {view.policies.length ? (
                view.policies.map((p) => (
                  <label className="checkbox" key={p}>
                    <input
                      name="policy"
                      type="checkbox"
                      value={p}
                      defaultChecked={editing.role.policies.includes(p)}
                    />
                    {p}
                  </label>
                ))
              ) : (
                <small>No policies yet. Make one on the Policies page.</small>
              )}
              <small>
                Which models the person may call, and how much. Without one they can sign in but not
                call a model.
              </small>
            </fieldset>
            <label className="field">
              This console
              <select name="console" defaultValue={editing.role.console}>
                {(Object.keys(consoleLabel) as ConsoleAccess[]).map((c) => (
                  <option key={c} value={c}>
                    {consoleLabel[c]}
                  </option>
                ))}
              </select>
              <small>
                None keeps the person out of this console. Viewer sees traffic and settings, Admin
                changes keys, models and policies, Owner also changes providers, roles and sign-in.
              </small>
            </label>
            <label className="checkbox">
              <input
                name="read_conversations"
                type="checkbox"
                defaultChecked={editing.role.read_conversations}
              />
              May read other people’s conversations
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
            void run(() =>
              api<RolesView>(`/roles/${encodeURIComponent(removing)}`, { method: "DELETE" }),
            ).then((ok) => {
              if (ok) setRemoving(null);
            })
          }
        >
          <p>
            The role is removed from every group and person that has it. A person left with no role
            gets the default role, or nothing if there is none.
          </p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}

const sandboxModes: [string, string][] = [
  ["", "Not set"],
  ["off", "Off"],
  ["low", "Low integrity"],
  ["appcontainer", "AppContainer"],
];

const empty: ToolSpec = {
  tools: { allow: [], deny: [] },
  rules: { allow: [], deny: [] },
  paths: [],
  network: { hosts: [] },
  skills: { allow: [], create: false },
  mode: { default: "", max: "" },
  approval: { always_ask: [] },
  limits: { max_steps: 0, shell_timeout_seconds: 0, max_file_kb: 0 },
  sandbox: { mode: "", readable: [], outside: "" },
  instructions: "",
};

/** Tool sets: what an agent may do on a person's behalf. A role names one. */
export function ToolSetsPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const { view, setView, error: loadError } = useRoles(generation);
  const { busy, error, run } = useChange((v) => setView(v));
  const [editing, setEditing] = useState<{
    name: string;
    description: string;
    spec: ToolSpec;
    isNew: boolean;
  } | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);

  if (!view) return <Loading error={loadError} />;
  return (
    <>
      <section className="panel">
        <PanelHeading
          title="Tool sets"
          description="What an agent may do for a person in ant-drones and on workers. Make a tool set once and give it to as many roles as you like; change it and every role that uses it changes."
        >
          {canEdit && !editing ? (
            <button
              className="primary"
              onClick={() => setEditing({ name: "", description: "", spec: empty, isNew: true })}
            >
              New tool set
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={editing ? "" : error} />
        <div className="table-scroll">
          <table className="roomy">
            <thead>
              <tr>
                <th>Tool set</th>
                <th>What it allows</th>
                <th>Roles</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {view.tool_sets.map((r) => (
                <tr key={r.name}>
                  <td>
                    <strong>{r.name}</strong>{" "}
                    {r.builtin ? <span className="chip-source">ready-made</span> : null}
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
                  <td>{view.tool_set_used[r.name] ?? 0}</td>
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
                        <button onClick={() => setRemoving(r.name)}>Remove</button>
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
        <aside className="panel side-panel" aria-labelledby="toolset-form-title">
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              const d = new FormData(e.currentTarget);
              const spec: ToolSpec = {
                tools: {
                  allow: lines(String(d.get("tools_allow"))),
                  deny: lines(String(d.get("tools_deny"))),
                },
                rules: {
                  allow: lines(String(d.get("rules_allow"))),
                  deny: lines(String(d.get("rules_deny"))),
                },
                paths: lines(String(d.get("paths"))),
                network: { hosts: lines(String(d.get("hosts"))) },
                skills: {
                  allow: lines(String(d.get("skills_allow"))),
                  create: d.get("skills_create") === "on",
                },
                mode: { default: String(d.get("mode_default")), max: String(d.get("mode_max")) },
                approval: { always_ask: lines(String(d.get("always_ask"))) },
                limits: {
                  max_steps: Number(d.get("max_steps") || 0),
                  shell_timeout_seconds: Number(d.get("shell_timeout") || 0),
                  max_file_kb: Number(d.get("max_file_kb") || 0),
                },
                sandbox: {
                  mode: String(d.get("sandbox_mode")),
                  readable: lines(String(d.get("sandbox_readable"))),
                  outside: String(d.get("sandbox_outside")),
                },
                instructions: String(d.get("instructions")),
              };
              const name = String(d.get("name")).trim();
              void run(() =>
                api<RolesView>(`/tool-sets/${encodeURIComponent(name)}`, {
                  method: "PUT",
                  body: JSON.stringify({ description: String(d.get("description")), spec }),
                }),
              ).then((ok) => {
                if (ok) setEditing(null);
              });
            }}
          >
            <div className="side-head">
              <h2 id="toolset-form-title">
                {editing.isNew ? "New tool set" : `Edit ${editing.name}`}
              </h2>
              <button
                type="button"
                className="icon"
                aria-label="Close"
                onClick={() => setEditing(null)}
              >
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
            {/* The "ant-drones:" notes below say what ant-drones (Codex) does with each value. They are kept by hand
                in step with ant-drones' codex_rules.rs and codex_policy.rs; change them together. */}
            <div className="field">
              Tools allowed
              <ToolPicker
                key={`allow-${editing.name}-${editing.isNew}`}
                name="tools_allow"
                value={editing.spec.tools.allow}
                allowAll
                emptyMeans="Nothing ticked: every tool is allowed."
              />
              <small>
                ant-drones: a list without shell takes commands away; Codex cannot limit its other
                tools to a list.
              </small>
            </div>
            <div className="field">
              Tools denied
              <ToolPicker
                key={`deny-${editing.name}-${editing.isNew}`}
                name="tools_deny"
                value={editing.spec.tools.deny}
                emptyMeans="Nothing ticked: no tool is denied. A denied tool stays denied even if another of the person’s roles allows it."
              />
              <small>
                ant-drones: shell takes commands away; every tool (*) leaves reading and talking
                only; other tools are not applied.
              </small>
            </div>
            <label className="field">
              Rules allowed
              <textarea
                name="rules_allow"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.rules.allow)}
                placeholder="shell(cargo test*)"
              />
              <small>ant-drones: not applied.</small>
            </label>
            <label className="field">
              Rules denied
              <textarea
                name="rules_deny"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.rules.deny)}
                placeholder="write(**/.env)"
              />
              <small>
                ant-drones: shell(command) and shell(command:*) refuse every command that starts
                with those words; read, write and fetch rules, and a wildcard inside a word, are not
                applied.
              </small>
            </label>
            <label className="field">
              Folders
              <textarea
                name="paths"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.paths)}
              />
            </label>
            <label className="field">
              Web hosts
              <textarea
                name="hosts"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.network.hosts)}
              />
              <small>The only hosts web_fetch may reach. Empty means no limit.</small>
              <small>ant-drones: commands get no network at all, and web search is off.</small>
            </label>
            <label className="field">
              Shell sandbox
              <select name="sandbox_mode" defaultValue={editing.spec.sandbox.mode}>
                {sandboxModes.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
              <small>
                Windows only. Low integrity stops shell commands writing outside the project; it
                does not hide files or cut the network. AppContainer reaches only the project, with
                no network. Where a sandbox cannot run, the shell is turned off, not left open.
              </small>
              <small>
                ant-drones: not applied; Codex uses its own sandbox (see Company defaults).
              </small>
            </label>
            <label className="field">
              Folders an AppContainer may read
              <textarea
                name="sandbox_readable"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.sandbox.readable)}
                placeholder="C:\Users\you\.cargo"
              />
              <small>Outside the project, such as a toolchain. Needed only for AppContainer.</small>
              <small>ant-drones: not applied; Codex does not limit reads.</small>
            </label>
            <label className="field">
              Commands outside the sandbox
              <select name="sandbox_outside" defaultValue={editing.spec.sandbox.outside ?? ""}>
                <option value="">Not set (the company&apos;s choice)</option>
                <option value="ask">Ask the person each time</option>
                <option value="never">Never</option>
              </select>
              <small>
                A tool set can refuse what Company defaults allow, never allow what they refuse.
              </small>
            </label>
            <label className="field">
              Skills allowed
              <textarea
                name="skills_allow"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.skills.allow)}
              />
            </label>
            <label className="checkbox">
              <input
                name="skills_create"
                type="checkbox"
                defaultChecked={editing.spec.skills.create}
              />
              May create new skills
            </label>
            <small>ant-drones: skills settings are not applied.</small>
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
              <textarea
                name="always_ask"
                rows={2}
                spellCheck={false}
                defaultValue={text(editing.spec.approval.always_ask)}
                placeholder="shell"
              />
              <small>ant-drones: not applied.</small>
            </label>
            <div className="split-fields">
              <label className="field">
                Max steps
                <input
                  name="max_steps"
                  type="number"
                  min={0}
                  defaultValue={editing.spec.limits.max_steps || ""}
                  placeholder="No limit"
                />
              </label>
              <label className="field">
                Shell timeout, seconds
                <input
                  name="shell_timeout"
                  type="number"
                  min={0}
                  defaultValue={editing.spec.limits.shell_timeout_seconds || ""}
                  placeholder="No limit"
                />
              </label>
              <label className="field">
                Largest file, KB
                <input
                  name="max_file_kb"
                  type="number"
                  min={0}
                  defaultValue={editing.spec.limits.max_file_kb || ""}
                  placeholder="No limit"
                />
              </label>
            </div>
            <small>ant-drones: limits are not applied.</small>
            <label className="field">
              Instructions
              <textarea name="instructions" rows={3} defaultValue={editing.spec.instructions} />
              <small>Added to the system prompt.</small>
            </label>
            <div className="actions">
              <button className="primary" disabled={busy}>
                {busy ? "Saving…" : "Save tool set"}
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
            void run(() =>
              api<RolesView>(`/tool-sets/${encodeURIComponent(removing)}`, { method: "DELETE" }),
            ).then((ok) => {
              if (ok) setRemoving(null);
            })
          }
        >
          <p>A tool set that a role still uses cannot be removed. Change those roles first.</p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}
