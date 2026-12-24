"use client";
import { useCallback, useEffect, useState, type MouseEvent } from "react";
import { api, APIError, roleLabel, type Catalog, type Principal } from "@/lib/api";
import type { PlaygroundDraft } from "@/lib/inference";
import { hrefWith, useUrlState, type ParamPatch } from "@/lib/url-state";
import { PageActionsHost } from "./page-actions";
import { ConnectorsPanel, KeysPanel, ModelsPanel, ProvidersPanel } from "./settings";
import { RequestsPanel } from "./requests";
import { UsersPanel, AuditPanel } from "./users";
import { WorkersPanel } from "./workers";
import {
  InfrastructurePanel,
  infrastructureGroups,
  infrastructureSections,
  legacyInfrastructureTab,
  resolveInfrastructureSection,
} from "./infrastructure";
import { OverviewPanel } from "./overview";
import { PlaygroundPanel } from "./playground";
import { PoliciesPanel } from "./policies";
import { SettingsPanel } from "./gateway-settings";
import { FirstSteps, type NextStep, type SetupPage } from "./first-steps";
import { ThemePicker } from "./theme";
import { Icon } from "./icons";

type View =
  | "overview"
  | "requests"
  | "playground"
  | "keys"
  | "policies"
  | "people"
  | "workers"
  | "infrastructure"
  | "audit"
  | "providers"
  | "models"
  | "connectors"
  | "settings";
const pages: Record<View, { name: string; description: string }> = {
  overview: {
    name: "Overview",
    description: "Traffic, errors, latency and estimated spend for inference requests.",
  },
  requests: {
    name: "Requests",
    description: "Every request through the gateway, with each upstream attempt.",
  },
  playground: {
    name: "Playground",
    description: "Send a request with a gateway API key. It is logged like any other request.",
  },
  keys: {
    name: "API keys",
    description:
      "Apps send these keys to call models through the gateway. Keys are stored as hashes.",
  },
  policies: {
    name: "Policies",
    description:
      "Manage model access, connectors and limits for API keys, roles and service clients.",
  },
  people: { name: "People", description: "Accounts appear here after their first SSO sign-in." },
  workers: {
    name: "Workers",
    description: "Edge machines that run an ant-worker, and who may drive them.",
  },
  infrastructure: {
    name: "Infrastructure",
    description: "Monitor GPU nodes and manage inference infrastructure.",
  },
  audit: {
    name: "Audit log",
    description: "Administrative actions and payload access, newest first.",
  },
  providers: { name: "Providers", description: "Upstream LLM endpoints the gateway can route to." },
  models: {
    name: "Models",
    description: "Aliases your apps call, mapped to provider models and token prices.",
  },
  connectors: {
    name: "Connectors",
    description:
      "External tool servers Ant Code reaches through the gateway. Credentials stay here.",
  },
  settings: {
    name: "Settings",
    description: "Gateway-wide settings, such as how conversations are stored.",
  },
};
const groups: { name: string; views: View[]; admin?: boolean }[] = [
  { name: "Traffic", views: ["overview", "requests", "playground"] },
  { name: "Access", views: ["keys", "policies", "people", "workers", "audit"], admin: true },
  { name: "Infrastructure", views: ["infrastructure"], admin: true },
  { name: "Setup", views: ["providers", "models", "connectors"] },
  { name: "Settings", views: ["settings"], admin: true },
];
// Filters that follow you between Overview and Requests; everything else belongs to one view.
const viewScoped = [
  "request",
  "state",
  "owner",
  "from",
  "until",
  "before",
  "tab",
  "section",
  "node",
  "profile",
  "alias",
  "q",
  "pool",
];
const clearScoped = Object.fromEntries(viewScoped.map((k) => [k, null]));

export function Dashboard() {
  const [me, setMe] = useState<Principal | null>(null),
    [catalog, setCatalog] = useState<Catalog | null>(null);
  const [error, setError] = useState(""),
    [login, setLogin] = useState(false),
    [generation, setGeneration] = useState(0);
  const [testKey, setTestKey] = useState("");
  useEffect(() => {
    if (testKey) setTestKey("");
  }, [testKey]);
  const [draft, setDraft] = useState<PlaygroundDraft | null>(null);
  const [params, setParams] = useUrlState();
  const [actionsHost, setActionsHost] = useState<HTMLElement | null>(null);
  const refresh = useCallback(() => setGeneration((n) => n + 1), []);
  useEffect(() => {
    const c = new AbortController();
    setError("");
    api<Principal>("/me", { signal: c.signal })
      .then(async (p) => {
        // A person whose roles give no console access may only be told so.
        const m = p.role === "none" ? null : await api<Catalog>("/models", { signal: c.signal });
        if (c.signal.aborted) return;
        setMe(p);
        setCatalog(m);
        setLogin(false);
      })
      .catch((e) => {
        if (c.signal.aborted) return;
        if (e instanceof APIError && e.status === 401) setLogin(true);
        else setError(String(e));
      });
    return () => c.abort();
  }, [generation]);

  const owner = me?.role === "owner";
  const admin = owner || me?.role === "admin";
  const allowed = groups.flatMap((g) => (g.admin && !admin ? [] : g.views));
  const view: View = allowed.includes(params.view as View) ? (params.view as View) : "overview";

  const [start, setStart] = useState<{ page: SetupPage; value?: string } | null>(null);
  useEffect(() => {
    if (start) setStart(null);
  }, [start]);
  const next: NextStep = (page, value) => {
    setStart({ page, value });
    if (page === "playground") setDraft(null);
    go({ ...clearScoped, view: page });
  };
  const sections = infrastructureSections.filter((section) => !("ownerOnly" in section) || owner);
  const infrastructureSection =
    view === "infrastructure"
      ? sections.find((section) => section.id === resolveInfrastructureSection(params.section))
      : undefined;

  // A machine's own page is the Machines page with a node chosen.
  const nodeId = infrastructureSection?.id === "nodes" ? params.node : undefined;
  const tab = params.tab ?? legacyInfrastructureTab(params.section);

  function go(patch: ParamPatch) {
    setParams(patch, "push");
  }
  function navLink(v: View, section?: (typeof infrastructureSections)[number]["id"]) {
    const patch = { ...clearScoped, view: v === "overview" ? null : v, section };
    const current = view === v;
    const currentSection = v !== "infrastructure" || infrastructureSection?.id === section;
    return {
      href: hrefWith(patch, new URLSearchParams(params).toString()),
      "aria-current": current && currentSection ? ("page" as const) : undefined,
      onClick: (e: MouseEvent<HTMLAnchorElement>) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
        e.preventDefault();
        if (v === "playground") setDraft(null);
        // Fold the hover-expanded rail back so it doesn't cover the page just opened.
        const nav = e.currentTarget.closest("nav");
        if (v === "infrastructure" && !section) nav?.removeAttribute("data-rest");
        else nav?.setAttribute("data-rest", "");
        go(patch);
      },
    };
  }

  if (me?.role === "none")
    return (
      <main className="login">
        <BrandMark />
        <h1>No access to Ant Queen</h1>
        <p>
          {me.email ? `${me.email} is signed in, but` : "You are signed in, but"} your roles give no
          access to this console. If you came to sign in an app such as ant-drones, go back to that
          app. Otherwise ask an administrator for a role.
        </p>
        <button
          onClick={async () => {
            try {
              const r = await fetch("/auth/logout", {
                method: "POST",
                headers: { "X-Gateway-Admin": "1" },
              });
              if (!r.ok) throw new Error("Sign out failed. Try again.");
              window.location.assign("/auth/login");
            } catch (e) {
              setError(String(e));
            }
          }}
        >
          Sign out
        </button>
      </main>
    );

  if (login)
    return (
      <main className="login">
        <BrandMark />
        <h1>Sign in to Ant Queen</h1>
        <p>Use your organization’s single sign-on to manage the gateway.</p>
        <a className="button primary" href="/auth/login">
          SRT
        </a>
      </main>
    );

  return (
    <div className={view === "infrastructure" ? "shell shell-infrastructure" : "shell"}>
      <a className="skip" href="#main">
        Skip to content
      </a>
      <header className="topbar">
        <a className="brand-link" {...navLink("overview")} aria-current={undefined}>
          <BrandMark />
          <span className="visually-hidden">Ant Queen</span>
        </a>
        <ol className="crumbs" aria-label="Location">
          <li>
            <strong translate="no">Ant Queen</strong>
            <span className="tag">LLM gateway</span>
          </li>
          <li aria-current={infrastructureSection ? undefined : "page"}>{pages[view].name}</li>
          {infrastructureSection && (
            <li aria-current={nodeId ? undefined : "page"}>{infrastructureSection.label}</li>
          )}
          {nodeId && <li aria-current="page">{nodeId}</li>}
        </ol>
        <div className="topbar-actions">
          <span className="connection" role="status">
            <span className={`signal ${me ? "on" : ""}`} aria-hidden="true" />
            <span className="compact-hide">
              {me ? "Gateway connected" : error ? "Gateway unreachable" : "Connecting…"}
            </span>
          </span>
          <button onClick={refresh} aria-label="Refresh">
            <Icon name="refresh" size={14} />
            <span className="compact-hide">Refresh</span>
          </button>
          <ThemePicker />
          <div className="account">
            <span className="avatar" aria-hidden="true">
              {me?.auth_mode === "disabled" ? "OA" : (me?.email || "?").slice(0, 2)}
            </span>
            <span className="account-text">
              {me?.auth_mode === "disabled" ? (
                <>
                  <strong>Open access</strong>
                  <small title="SSO is off. Everyone is an owner, with full access.">
                    SSO off, everyone is owner
                  </small>
                </>
              ) : (
                <>
                  <strong className="truncate">{me?.email || "Signed in"}</strong>
                  <small>{me ? roleLabel[me.role] : "Viewer"}, signed in with SSO</small>
                </>
              )}
            </span>
            {me?.auth_mode === "oidc" ? (
              <button
                className="quiet"
                onClick={async () => {
                  try {
                    const r = await fetch("/auth/logout", {
                      method: "POST",
                      headers: { "X-Gateway-Admin": "1" },
                    });
                    if (!r.ok) throw new Error("Sign out failed. Try again.");
                    window.location.assign("/auth/login");
                  } catch (e) {
                    setError(String(e));
                  }
                }}
              >
                Sign out
              </button>
            ) : null}
          </div>
        </div>
      </header>
      <aside className="rail">
        <nav aria-label="Main" onMouseLeave={(e) => e.currentTarget.removeAttribute("data-rest")}>
          {groups
            .filter((g) => !g.admin || admin)
            .map((g) => (
              <div className="nav-group" key={g.name}>
                <span className="visually-hidden" id={`nav-${g.name}`}>
                  {g.name}
                </span>
                <ul aria-labelledby={`nav-${g.name}`}>
                  {g.views.map((v) => (
                    <li
                      key={v}
                      className={v === "infrastructure" && view === v ? "nav-branch" : undefined}
                    >
                      <a {...navLink(v)}>
                        <Icon name={v} />
                        <span className="nav-text">{pages[v].name}</span>
                      </a>
                      {v === "infrastructure" && view === v && (
                        <ul className="nav-children" aria-label="Infrastructure sections">
                          {infrastructureGroups.map((group) => {
                            const items = sections.filter((s) => s.group === group.id);
                            if (!items.length) return null;
                            return (
                              <li key={group.id} className="nav-section">
                                <span className="nav-section-title">{group.title}</span>
                                <ul aria-label={group.title}>
                                  {items.map(({ id, label }) => (
                                    <li key={id}>
                                      <a {...navLink(v, id)}>{label}</a>
                                    </li>
                                  ))}
                                </ul>
                              </li>
                            );
                          })}
                        </ul>
                      )}
                    </li>
                  ))}
                </ul>
              </div>
            ))}
        </nav>
      </aside>
      <main id="main" tabIndex={-1}>
        <header className="page-header">
          <div>
            <h1>{nodeId ?? infrastructureSection?.label ?? pages[view].name}</h1>
            {!infrastructureSection && <p>{pages[view].description}</p>}
          </div>
          <div className="actions" ref={setActionsHost} />
        </header>
        {error ? (
          <div role="alert" className="error page-error">
            {error}
          </div>
        ) : null}
        <PageActionsHost.Provider value={actionsHost}>
          <div className="page">
            {!me || !catalog ? (
              <p role="status" className="loading">
                Connecting to the gateway…
              </p>
            ) : view === "overview" ? (
              <>
                {admin && (
                  <FirstSteps catalog={catalog} owner={owner} generation={generation} next={next} />
                )}
                <OverviewPanel
                  catalog={catalog}
                  refresh={refresh}
                  inspect={(request) =>
                    go({ ...clearScoped, view: "requests", model: null, key: null, request })
                  }
                  generation={generation}
                  params={params}
                  setParams={setParams}
                  onInspectRequests={(model, key) =>
                    go({ ...clearScoped, view: "requests", model, key })
                  }
                />
              </>
            ) : view === "requests" ? (
              <RequestsPanel
                principal={me}
                catalog={catalog}
                generation={generation}
                params={params}
                setParams={setParams}
                onReplay={(d) => {
                  setDraft(d);
                  go({ ...clearScoped, view: "playground" });
                }}
              />
            ) : view === "playground" ? (
              <PlaygroundPanel
                onUpdated={admin ? refresh : undefined}
                initialToken={testKey}
                key={draft?.requestID ?? "new"}
                catalog={catalog}
                draft={params.alias ? null : draft}
                initialModel={params.alias}
                onInspect={(id) => {
                  refresh();
                  go({ ...clearScoped, view: "requests", model: null, key: null, request: id });
                }}
              />
            ) : view === "keys" ? (
              <KeysPanel
                begin={start?.page === "keys"}
                initialPolicy={start?.value}
                onUpdated={refresh}
                catalog={catalog}
                generation={generation}
                onTest={(token) => {
                  setDraft(null);
                  setTestKey(token);
                  go({ ...clearScoped, view: "playground" });
                }}
              />
            ) : view === "policies" ? (
              <PoliciesPanel
                next={next}
                onUpdated={refresh}
                begin={start?.page === "policies"}
                initialAlias={start?.value}
                catalog={catalog}
                ssoOn={me.auth_mode === "oidc"}
                generation={generation}
              />
            ) : view === "providers" ? (
              <ProvidersPanel
                begin={start?.page === "providers"}
                next={next}
                catalog={catalog}
                canEdit={owner}
                onChange={refresh}
              />
            ) : view === "models" ? (
              <ModelsPanel
                begin={start?.page === "models"}
                next={next}
                catalog={catalog}
                canEdit={admin}
                onChange={refresh}
              />
            ) : view === "connectors" ? (
              <ConnectorsPanel canEdit={owner} generation={generation} />
            ) : view === "settings" ? (
              <SettingsPanel canEdit={owner} generation={generation} catalog={catalog} />
            ) : view === "people" ? (
              <UsersPanel key={generation} currentID={me.id} canEdit={owner} />
            ) : view === "workers" ? (
              <WorkersPanel canEdit={owner} canInstruct={admin} generation={generation} />
            ) : view === "infrastructure" ? (
              <InfrastructurePanel
                section={infrastructureSection?.id}
                node={nodeId}
                tab={tab}
                generation={generation}
                owner={owner}
                onCatalogChange={refresh}
                onNavigate={(section) => go({ section, node: null, tab: null })}
                onOpenNode={(id) =>
                  go(id ? { section: "nodes", node: id, tab: null } : { node: null, tab: null })
                }
                onTab={(id) => go({ tab: id })}
              />
            ) : (
              <AuditPanel key={generation} />
            )}
          </div>
        </PageActionsHost.Provider>
      </main>
    </div>
  );
}

function BrandMark() {
  // The app icon route (app/icon.png), which Next serves under the /admin base path.
  // eslint-disable-next-line @next/next/no-img-element
  return (
    <img
      className="brand-mark"
      src="/admin/icon.png"
      width="28"
      height="28"
      alt=""
      aria-hidden="true"
    />
  );
}
