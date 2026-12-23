"use client";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import {
  publicationOf,
  type InventoryAlias,
  type InventoryProvider,
  type Publication,
} from "@/lib/model-inventory";
import type { ParamPatch } from "@/lib/url-state";
import { AliasDialog } from "./alias-dialog";
import { useImpact } from "./change-impact";
import { PageLink } from "./page-link";
import { PoolProviderDialog } from "./pool-provider-dialog";
import { ErrorNote, StatusPill } from "./ui";

type View = { providers: InventoryProvider[]; aliases: InventoryAlias[] };
const elsewhere: ParamPatch = { section: null, tab: null, node: null, profile: null };

/**
 * What is left between a replica that takes requests and a person who can use it: a provider for the
 * pool, a name for the model, someone allowed to call it, and one real request.
 */
export function PoolPublish({
  pool,
  model,
  owner,
  onCatalogChange,
}: {
  pool: string;
  model: string;
  owner: boolean;
  onCatalogChange: () => void;
}) {
  const [view, setView] = useState<View | null>(null);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const [dialog, setDialog] = useState<"provider" | "alias" | "">("");
  useEffect(() => {
    const c = new AbortController();
    api<View>("/infrastructure/model-inventory", { signal: c.signal })
      .then((next) => {
        if (c.signal.aborted) return;
        if (!Array.isArray(next?.providers) || !Array.isArray(next.aliases))
          throw new Error("Model inventory is unavailable or unsupported.");
        setView(next);
        setError("");
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [pool, model, reload]);

  function changed() {
    setDialog("");
    setReload((n) => n + 1);
    onCatalogChange();
  }
  const publication = view && publicationOf(view, pool, model);
  return (
    <section className="settings-body fill" aria-label="Open to users">
      <h3>Open to users</h3>
      <p className="hint">
        The replica takes requests from pool {pool}. These steps let people reach it through Queen,
        with their own access and budget.
      </p>
      <ErrorNote error={error} />
      {error && (
        <div className="actions">
          <button type="button" onClick={() => setReload((n) => n + 1)}>
            Try again
          </button>
        </div>
      )}
      {!publication && !error && <p role="status">Checking providers and aliases…</p>}
      {publication && <Steps {...{ publication, model, owner }} onOpen={setDialog} />}
      {dialog === "provider" && (
        <PoolProviderDialog
          pools={[{ name: pool, models: [model] }]}
          suggestedName={`${pool}-pool`}
          onClose={() => setDialog("")}
          onCreated={changed}
        />
      )}
      {view && dialog === "alias" && publication?.usable && (
        <AliasDialog
          target={{ provider: publication.usable, model, kind: "pool" }}
          taken={view.aliases.map((a) => a.name)}
          onClose={() => setDialog("")}
          onCreated={changed}
        />
      )}
    </section>
  );
}

const Step = ({ done }: { done: boolean }) => (
  <StatusPill state={done ? "completed" : "pending"} label={done ? "Done" : "To do"} />
);

function Steps({
  publication,
  model,
  owner,
  onOpen,
}: {
  publication: Publication;
  model: string;
  owner: boolean;
  onOpen: (dialog: "provider" | "alias") => void;
}) {
  const { providers, usable, aliases } = publication;
  const alias = aliases[0] ?? "";
  const access = useImpact("model", alias);
  const allowed = [
    { label: "Policies", group: access.groups?.policies },
    { label: "Keys", group: access.groups?.keys },
  ].flatMap(({ label, group }) =>
    group ? [`${label} (${group.count}): ${group.names.join(", ")}`] : [],
  );
  return (
    <ul className="check-list divided">
      <li>
        <Step done={!!usable} />
        <strong>Provider for the pool</strong>
        <span>
          {usable ??
            (providers.length
              ? `${providers.join(", ")}: the route or its credential could not be verified.`
              : "None sends requests to this pool yet. ")}
          {owner && !providers.length && (
            <button type="button" className="text-link" onClick={() => onOpen("provider")}>
              Create provider
            </button>
          )}
        </span>
      </li>
      <li>
        <Step done={aliases.length > 0} />
        <strong>Alias for the model</strong>
        <span>
          {aliases.join(", ") || `Nobody can ask for ${model} by name yet. `}
          {owner && !aliases.length && usable && (
            <button type="button" className="text-link" onClick={() => onOpen("alias")}>
              Add alias
            </button>
          )}
        </span>
      </li>
      <li>
        <Step done={allowed.length > 0} />
        <strong>Who may use it</strong>
        <span>
          {!alias
            ? "Needs an alias first."
            : !access.groups
              ? access.panel
              : allowed.join(" · ") || `No policy or active key allows ${alias} yet.`}{" "}
          {alias && (
            <PageLink className="text-link" to={{ ...elsewhere, view: "policies" }}>
              Open policies
            </PageLink>
          )}
        </span>
      </li>
      <li>
        <StatusPill state="pending" label="Check" />
        <strong>One real request</strong>
        <span>
          {aliases.length ? (
            <>
              Uses the key you enter, with its limits and budget. The request&apos;s Attempts tab
              then names the replica, the start command and the GPUs.{" "}
              <PageLink
                className="text-link"
                to={{ ...elsewhere, view: "playground", alias: aliases[0] }}
              >
                Try in Playground
              </PageLink>
            </>
          ) : (
            "Needs an alias first."
          )}
        </span>
      </li>
    </ul>
  );
}
