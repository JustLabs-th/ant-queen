"use client";
import { useEffect, useState } from "react";
import { api, roleLabel, type Role } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { Empty, ErrorNote, PanelHeading } from "./ui";
import { RolePicker, type RolesView } from "./roles";
type User = {
  id: string;
  email: string;
  subject: string;
  role: Role;
  can_read_payload: boolean;
};
type Resolved = { roles: string[]; sources: { role: string; from: string }[] };

/** A person's roles: what they have and where it came from, and assigning some by hand. */
function PersonRolesCell({
  user,
  roles,
  canEdit,
}: {
  user: User;
  roles: RolesView["roles"];
  canEdit: boolean;
}) {
  const [resolved, setResolved] = useState<Resolved | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const c = new AbortController();
    api<Resolved>(`/users/${user.id}/roles`, { signal: c.signal })
      .then(setResolved)
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [user.id]);
  if (error) return <span className="hint">{error}</span>;
  if (!resolved) return <span className="hint">…</span>;
  const byHand = resolved.sources.filter((x) => x.from === "person").map((x) => x.role);
  const from = (role: string) => resolved.sources.find((x) => x.role === role)?.from ?? "";
  return (
    <>
      <span className="chips">
        {resolved.roles.map((r) => (
          <span className="chip" key={r}>
            {r}
            <span className="chip-source">
              {from(r) === "person"
                ? "set by hand"
                : from(r) === "default"
                  ? "default"
                  : from(r).replace("group:", "group ")}
            </span>
          </span>
        ))}
      </span>
      {canEdit ? (
        <RolePicker
          label={`Roles set by hand for ${user.email || user.subject}`}
          roles={roles}
          value={byHand}
          disabled={busy}
          onChange={(next) => {
            setBusy(true);
            api<Resolved>(`/users/${user.id}/roles`, {
              method: "PUT",
              body: JSON.stringify({ roles: next }),
            })
              .then(setResolved)
              .catch((e) => setError(String(e)))
              .finally(() => setBusy(false));
          }}
        />
      ) : null}
    </>
  );
}

export function UsersPanel({ currentID, canEdit }: { currentID: string; canEdit: boolean }) {
  const [users, setUsers] = useState<User[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [roles, setRoles] = useState<RolesView["roles"]>([]);
  useEffect(() => {
    api<RolesView>("/roles")
      .then((v) => setRoles(v.roles))
      .catch(() => {});
  }, []);
  useEffect(() => {
    const c = new AbortController();
    api<User[]>("/users", { signal: c.signal })
      .then(setUsers)
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, []);
  async function update(u: User, patch: Partial<User>) {
    try {
      const next = { ...u, ...patch };
      await api(`/users/${u.id}`, {
        method: "PATCH",
        body: JSON.stringify({ role: next.role, can_read_payload: next.can_read_payload }),
      });
      setUsers((list) => list.map((v) => (v.id === u.id ? next : v)));
      setError("");
    } catch (e) {
      setError(String(e));
    }
  }
  async function signOut(u: User) {
    const who = u.email || u.subject;
    if (!window.confirm(`Sign ${who} out of the console and every app they signed in with?`))
      return;
    try {
      await api(`/users/${u.id}/sign-out`, { method: "POST" });
      setError("");
      setNotice(
        `${who} is signed out everywhere. They can sign in again while their roles allow it.`,
      );
    } catch (e) {
      setError(String(e));
    }
  }
  return (
    <section className="panel">
      <PanelHeading
        title="Accounts"
        description="Roles decide who may enter this console and what they get; the console role here is what a person has now, worked out from their roles at each sign-in. Viewers can see traffic and settings. Admins can change keys, models and policies. Owners can also change providers and roles. Request bodies need payload access, whatever the role."
      />
      {!canEdit ? (
        <p className="notice" role="note">
          Only owners can change roles and payload access.
        </p>
      ) : null}
      <ErrorNote error={error} />
      {notice ? (
        <p className="notice" role="status">
          {notice}
        </p>
      ) : null}
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>User</th>
              <th>Role</th>
              <th>Payload access</th>
              <th>Roles</th>
              <th>Sign-ins</th>
            </tr>
          </thead>
          <tbody>
            {users.map((u) => (
              <tr key={u.id}>
                <td>
                  {u.email || u.subject}
                  <small className="mono">{u.id}</small>
                </td>
                <td>
                  <select
                    aria-label={`Role for ${u.email || u.subject}`}
                    disabled={!canEdit || u.id === currentID}
                    value={u.role}
                    onChange={(e) => update(u, { role: e.target.value as Role })}
                  >
                    {(["none", "viewer", "admin", "owner"] as const).map((r) => (
                      <option key={r} value={r}>
                        {roleLabel[r]}
                      </option>
                    ))}
                  </select>
                </td>
                <td>
                  <input
                    aria-label={`Payload access for ${u.email || u.subject}`}
                    type="checkbox"
                    checked={u.can_read_payload}
                    disabled={!canEdit || u.id === currentID}
                    onChange={(e) => update(u, { can_read_payload: e.target.checked })}
                  />
                </td>
                <td>
                  <PersonRolesCell user={u} roles={roles} canEdit={canEdit} />
                </td>
                <td>
                  <button disabled={!canEdit || u.id === currentID} onClick={() => signOut(u)}>
                    Sign out everywhere
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {users.length === 0 ? (
        <Empty title="No SSO accounts yet.">
          <p>With SSO off, everyone has open admin access. Turn on SSO to manage people here.</p>
        </Empty>
      ) : null}
    </section>
  );
}
export function AuditPanel() {
  const [rows, setRows] = useState<
    { id: number; actor: string; action: string; target: string; created_at: string }[]
  >([]);
  const [error, setError] = useState("");
  useEffect(() => {
    const c = new AbortController();
    api<typeof rows>("/audit", { signal: c.signal })
      .then(setRows)
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, []);
  return (
    <section className="panel">
      <PanelHeading
        title="Latest 100 actions"
        description="Every change is recorded before it runs, so failed attempts appear too."
      />
      <ErrorNote error={error} />
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>Time</th>
              <th>Actor</th>
              <th>Action</th>
              <th>Target</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((v) => (
              <tr key={v.id}>
                <td>{formatDateTime(v.created_at)}</td>
                <td className="mono">{v.actor}</td>
                <td>{v.action}</td>
                <td className="mono">{v.target}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}
