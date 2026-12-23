"use client";
import { useEffect, useState, type ComponentProps } from "react";
import { api } from "@/lib/api";
import { ConfirmDialog } from "./ui";

type Kind = "provider" | "model" | "policy" | "pool";
const labels = {
  providers: "Providers",
  aliases: "Model aliases",
  backups: "Aliases using this fallback",
  policies: "Policies",
  keys: "Active API keys",
  roles: "Roles",
  defaultRole: "Default SSO role",
  users: "Directly assigned users",
  groups: "SSO groups",
  workers: "Worker access grants",
};
type Impact = {
  groups: Partial<Record<keyof typeof labels, { count: number; names: string[] }>>;
  delete_blocker: string;
};

export function useImpact(kind: Kind, name: string, removing = false) {
  const [snapshot, setSnapshot] = useState<{ path: string; data?: Impact } | null>(null);
  const [version, retry] = useState(0);
  const path = name ? "/impact?" + new URLSearchParams({ kind, name }) : "";
  useEffect(() => {
    setSnapshot(null);
    if (!path) return;
    const c = new AbortController();
    api<Impact>(path, { signal: c.signal })
      .then((data) => {
        if (!c.signal.aborted) setSnapshot({ path, data });
      })
      .catch(() => {
        if (!c.signal.aborted) setSnapshot({ path });
      });
    return () => c.abort();
  }, [path, version]);
  const current = snapshot?.path === path ? snapshot : null;
  const data = current?.data;
  const groups = data?.groups ?? {};
  const blocker = removing ? data?.delete_blocker : "";
  const title = kind === "pool" ? "Linked to this pool" : "Change impact";
  const panel = !name ? null : (
    <section aria-label={title} className="change-impact" aria-live="polite">
      <strong>{title}</strong>
      {!current ? (
        <p>Checking dependencies…</p>
      ) : !data ? (
        <p role="alert">
          Could not check dependencies.{" "}
          <button type="button" onClick={() => retry((v) => v + 1)}>
            Try again
          </button>
        </p>
      ) : (
        <>
          {!Object.keys(groups).length ? (
            <p>No linked items found in the gateway.</p>
          ) : (
            <dl>
              {(Object.keys(labels) as (keyof typeof labels)[]).map((key) => {
                const g = groups[key];
                return g ? (
                  <div key={key}>
                    <dt>
                      {labels[key]} ({g.count})
                    </dt>
                    <dd>
                      {g.names.join(", ")}
                      {g.count > g.names.length
                        ? " and " + (g.count - g.names.length) + " more"
                        : ""}
                    </dd>
                  </div>
                ) : null;
              })}
            </dl>
          )}
          {(groups.groups || groups.roles) && (
            <small>
              Role assignments can overlap. Group memberships and individual effective permissions
              are not counted.
            </small>
          )}
          {kind === "policy" && name.startsWith("client:") && (
            <p>Service client: {name.slice(7)}</p>
          )}
          {kind === "policy" && groups.keys && !removing && (
            <p>
              Saving changes updates all linked keys immediately. Each key keeps its own spending
              history.
            </p>
          )}
          {kind === "model" && groups.backups && !removing && (
            <p>Changing provider disables this fallback until the listed routes are updated.</p>
          )}
          {kind === "model" && groups.keys && removing && !blocker && (
            <p className="warn-text">
              These keys will lose access to this alias. Update the calling apps first.
            </p>
          )}
          {blocker && (
            <p className="warn-text">
              <strong>Deletion blocked.</strong> {blocker}
            </p>
          )}
        </>
      )}
    </section>
  );
  return { panel, disabled: !!name && (!data || !!blocker), groups: data?.groups };
}

export function ImpactDialog({
  kind,
  name,
  children,
  ...props
}: ComponentProps<typeof ConfirmDialog> & { kind: Kind; name: string }) {
  const impact = useImpact(kind, name, true);
  return (
    <ConfirmDialog {...props} confirmDisabled={impact.disabled}>
      {impact.panel}
      {!impact.disabled && children}
    </ConfirmDialog>
  );
}
