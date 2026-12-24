"use client";
import { RouteNotice } from "./route-notice";
import { useCallback, useEffect, useState } from "react";
import type { NextStep } from "./first-steps";
import { PricingFields, pricing, missingPrices, PricingWarning } from "./pricing";
import { ImpactDialog, useImpact } from "./change-impact";
import { PolicySummary } from "./policy-summary";
import { api, type Policy, type Catalog, type Connector, type Key, type Model } from "@/lib/api";
import { formatNumber, money } from "@/lib/format";
import { providerPresets } from "@/lib/providers";
import { CloseIcon, ConfirmDialog, Empty, ErrorNote, PanelHeading } from "./ui";

type Pending = { kind: "rotate" | "revoke" | "remove"; key: Key } | null;

export function KeysPanel({
  catalog,
  generation,
  onTest,
  begin,
  initialPolicy,
  onUpdated,
}: {
  begin: boolean;
  initialPolicy?: string;
  onUpdated: () => void;
  catalog: Catalog;
  generation: number;
  onTest: (token: string) => void;
}) {
  const [policies, setPolicies] = useState<Policy[]>([]);
  const [policyName, setPolicyName] = useState(initialPolicy ?? "");
  const [custom, setCustom] = useState<{ names: string[]; budget: number }>({
    names: [],
    budget: 0,
  });
  const inherited = policies.find((p) => p.name === policyName);
  const missing = policyName
    ? missingPrices(
        catalog,
        inherited?.allowed_models ?? [],
        inherited?.monthly_budget_microusd ?? 0,
      )
    : missingPrices(catalog, custom.names, custom.budget);
  const [keys, setKeys] = useState<Key[]>([]);
  const [error, setError] = useState("");
  const [secret, setSecret] = useState<{ name: string; token: string } | null>(null);
  const [creating, setCreating] = useState(begin);
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<Pending>(null);
  const [copied, setCopied] = useState("");
  const load = useCallback(async () => setKeys(await api<Key[]>("/keys")), []);
  useEffect(() => {
    const c = new AbortController();
    api<Policy[]>("/policies", { signal: c.signal })
      .then(setPolicies)
      .catch((e) => !c.signal.aborted && setError(String(e)));
    api<Key[]>("/keys", { signal: c.signal })
      .then(setKeys)
      .catch((e) => !c.signal.aborted && setError(String(e)));
    return () => c.abort();
  }, [generation]);
  async function create(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (missing.length || (policyName && !inherited)) return;
    if (!policyName && !new FormData(e.currentTarget).has("models")) {
      setError("Select at least one model or choose an existing policy.");
      return;
    }
    setBusy(true);
    setError("");
    const form = e.currentTarget;
    const d = new FormData(form);
    const name = String(d.get("name"));
    try {
      const result = await api<{ token: string }>("/keys", {
        method: "POST",
        body: JSON.stringify(
          policyName
            ? { name, policy_name: policyName }
            : {
                name,
                allowed_models: d.getAll("models"),
                rpm: Number(d.get("rpm")),
                concurrency: Number(d.get("concurrency")),
                monthly_budget_microusd: Math.round(Number(d.get("budget") || 0) * 1e6),
              },
        ),
      });
      setSecret({ name, token: result.token });
      setCopied("");
      form.reset();
      setCreating(false);
      await load();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }
  async function confirm() {
    if (!pending) return;
    setBusy(true);
    try {
      if (pending.kind === "rotate") {
        const v = await api<{ token: string }>(`/keys/${pending.key.id}/rotate`, {
          method: "POST",
        });
        setSecret({ name: pending.key.name, token: v.token });
        setCopied("");
      } else if (pending.kind === "remove") {
        await api(`/keys/${pending.key.id}/remove`, { method: "POST" });
      } else {
        await api(`/keys/${pending.key.id}`, { method: "DELETE" });
      }
      setError("");
      await load();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
      setPending(null);
    }
  }
  return (
    <div className="split">
      <section className="panel split-main" aria-label="API keys">
        <PanelHeading
          title="Keys"
          description="A budget of zero means the key can spend without a limit. Budgets reset monthly, in UTC."
        >
          {!creating ? (
            <button
              className="primary"
              onClick={() => {
                setCustom({ names: [], budget: 0 });
                setPolicyName("");
                setCreating(true);
              }}
            >
              Create API key
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={error} />
        {secret ? (
          <div role="status" className="secret">
            <strong>Copy the key for {secret.name} now</strong>
            <p>
              This is the only time it is shown. If you lose it, rotate the key to get a new one.
            </p>
            <div className="actions">
              <code>{secret.token}</code>
              <button
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(secret.token);
                    setCopied("Copied");
                  } catch {
                    setCopied("Select the key above to copy it");
                  }
                }}
              >
                Copy key
              </button>
              <button onClick={() => onTest(secret.token)}>I saved it · Test in Playground</button>
              <button className="quiet" onClick={() => setSecret(null)}>
                I saved it
              </button>
              <span className="hint">{copied}</span>
            </div>
          </div>
        ) : null}
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Key</th>
                <th>Models</th>
                <th>Rate limits</th>
                <th>Monthly budget</th>
                <th>
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id} className={k.revoked_at ? "revoked" : ""}>
                  <td>
                    <strong>{k.name}</strong>
                    {k.policy_name && <small>Policy · {k.policy_name}</small>}
                    <small className="mono">{k.prefix}…</small>
                    <small className="mono">{k.id}</small>
                  </td>
                  <td>
                    <span className="chips">
                      {k.allowed_models.map((m) => (
                        <span className="chip" key={m}>
                          {m}
                        </span>
                      ))}
                    </span>
                  </td>
                  <td>
                    {formatNumber(k.rpm)} per minute
                    <small>{formatNumber(k.concurrency)} at once</small>
                  </td>
                  <td>
                    {k.monthly_budget_microusd ? money(k.monthly_budget_microusd) : "No limit"}
                  </td>
                  <td>
                    {k.revoked_at ? (
                      <div className="actions end">
                        <span className="hint">Revoked</span>
                        <button onClick={() => setPending({ kind: "remove", key: k })}>
                          Remove
                        </button>
                      </div>
                    ) : (
                      <div className="actions end">
                        <button onClick={() => setPending({ kind: "rotate", key: k })}>
                          Rotate
                        </button>
                        <button onClick={() => setPending({ kind: "revoke", key: k })}>
                          Revoke
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {keys.length === 0 && !error ? (
          <Empty title="No API keys yet.">
            <p>
              Create a key for each app or team so you can see and limit their usage separately.
            </p>
          </Empty>
        ) : null}
      </section>
      {creating ? (
        <aside className="panel side-panel" aria-labelledby="create-key-title">
          <form
            onSubmit={create}
            className="stack"
            onChange={(e) => {
              const d = new FormData(e.currentTarget);
              setCustom({ names: d.getAll("models").map(String), budget: Number(d.get("budget")) });
            }}
          >
            <div className="side-head">
              <h2 id="create-key-title">Create API key</h2>
              <button
                type="button"
                className="icon"
                aria-label="Close"
                onClick={() => setCreating(false)}
              >
                <CloseIcon />
              </button>
            </div>
            <label className="field">
              Key name
              <input
                name="name"
                required
                maxLength={120}
                autoComplete="off"
                spellCheck={false}
                placeholder="production-chat…"
              />
              <small>Shown in request logs and spend reports. Use the app or team name.</small>
            </label>
            {policies.length > 0 && (
              <label className="field">
                Permissions
                <select value={policyName} onChange={(e) => setPolicyName(e.target.value)}>
                  <option value="">Custom permissions</option>
                  {policies.map((p) => (
                    <option value={p.name} key={p.name}>
                      Policy · {p.name}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {inherited ? (
              <>
                <PolicySummary policy={inherited} />
                <small>
                  Changes to this policy apply automatically. This key has its own monthly budget.
                </small>
              </>
            ) : (
              <>
                <fieldset>
                  <legend>Models this key can use</legend>
                  {Object.keys(catalog.models).map((n) => (
                    <label className="checkbox" key={n}>
                      <input name="models" type="checkbox" value={n} />
                      {n}
                    </label>
                  ))}
                </fieldset>
                <div className="form-pair">
                  <label className="field">
                    Requests per minute
                    <input
                      name="rpm"
                      type="number"
                      inputMode="numeric"
                      min="1"
                      max="100000"
                      defaultValue="60"
                      required
                    />
                  </label>
                  <label className="field">
                    Requests at once
                    <input
                      name="concurrency"
                      type="number"
                      inputMode="numeric"
                      min="1"
                      max="10000"
                      defaultValue="5"
                      required
                    />
                  </label>
                </div>
                <label className="field">
                  Monthly budget in USD
                  <input
                    name="budget"
                    type="number"
                    inputMode="decimal"
                    min="0"
                    step="0.01"
                    placeholder="No limit"
                  />
                  <small>
                    Requests are rejected once the budget is used. Leave empty for no limit.
                  </small>
                </label>
              </>
            )}
            <PricingWarning names={missing} catalog={catalog} onUpdated={onUpdated} />
            <div className="actions">
              <button
                className="primary"
                disabled={busy || missing.length > 0 || (!!policyName && !inherited)}
              >
                {busy ? "Creating…" : "Create key"}
              </button>
              <button type="button" onClick={() => setCreating(false)}>
                Cancel
              </button>
            </div>
          </form>
        </aside>
      ) : null}
      {pending ? (
        <ConfirmDialog
          title={`${{ rotate: "Rotate", revoke: "Revoke", remove: "Remove" }[pending.kind]} ${pending.key.name}?`}
          confirmLabel={
            { rotate: "Rotate key", revoke: "Revoke key", remove: "Remove key" }[pending.kind]
          }
          cancelLabel="Keep key"
          busy={busy}
          onConfirm={confirm}
          onCancel={() => setPending(null)}
        >
          {pending.kind === "rotate" ? (
            <p>
              The current key stops working right away. You’ll see the new key once, and every app
              using this key needs it.
            </p>
          ) : pending.kind === "remove" ? (
            <p>
              The key leaves this list. Its request history and costs stay in the logs, and you can
              still filter requests by it.
            </p>
          ) : (
            <p>
              Apps using this key get a 401 error on their next request. Its request history stays
              in the logs. You can’t undo this.
            </p>
          )}
        </ConfirmDialog>
      ) : null}
    </div>
  );
}

export function ProvidersPanel({
  catalog,
  canEdit,
  begin,
  next,
  onChange,
}: {
  catalog: Catalog;
  canEdit: boolean;
  begin: boolean;
  next: NextStep;
  onChange: () => void;
}) {
  const [editing, setEditing] = useState<string | null>(begin && canEdit ? "" : null);
  const [manual, setManual] = useState("");
  const [saved, setSaved] = useState("");
  const [deleting, setDeleting] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [draft, setDraft] = useState<{ provider: string; id: string } | null>(null);
  const current = editing ? catalog.providers[editing] : undefined;
  return (
    <div className="split">
      <section className="panel split-main">
        <PanelHeading
          title="Endpoints"
          description="API keys are encrypted on the server and never shown again. Providers from the operator config file can’t be edited here."
        >
          {canEdit && editing === null && !draft ? (
            <button className="primary" onClick={() => setEditing("")}>
              Add provider
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={error} />
        {manual && !draft && editing === null && catalog.providers[manual] && (
          <div className="notice actions">
            Provider {manual} saved.{" "}
            <button onClick={() => setDraft({ provider: manual, id: "" })}>
              Add alias for {manual}
            </button>
          </div>
        )}
        {saved && !draft && editing === null && (
          <div className="notice actions">
            Alias {saved} saved.{" "}
            <button onClick={() => next("policies", saved)}>Create policy for {saved}</button>
          </div>
        )}
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Type</th>
                <th>Base URL</th>
                <th>API key</th>
                <th>
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {Object.entries(catalog.providers).map(([name, p]) => (
                <tr key={name}>
                  <td>
                    <strong>{name}</strong>
                    <small>
                      {p.engine_kind
                        ? `Engine: ${p.engine_kind} · ${p.engine_node}`
                        : p.source === "config"
                          ? "From the config file"
                          : "Added here"}
                    </small>
                  </td>
                  <td>
                    <span className="badge">{p.type}</span>
                  </td>
                  <td className="mono break">{p.base_url}</td>
                  <td>{p.configured ? "Saved" : <span className="warn-text">Missing</span>}</td>
                  <td>
                    {canEdit && !draft && !busy && p.source === "ui" ? (
                      <div className="actions end">
                        <button onClick={() => setEditing(name)}>Edit</button>
                        <button onClick={() => setDeleting(name)}>Delete</button>
                      </div>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      {draft && (
        <aside className="panel side-panel" aria-labelledby="model-form-title">
          <p className="notice">
            Provider saved. Confirm chat support, token limits and prices. Cancel keeps the
            provider.
          </p>
          <ModelEditor
            name=""
            providers={[draft.provider]}
            initialID={draft.id}
            onCancel={() => setDraft(null)}
            onSave={async (alias, model) => {
              if (Object.hasOwn(catalog.models, alias)) {
                setError("Alias already exists. Choose another name.");
                return;
              }
              try {
                await api("/models/" + encodeURIComponent(alias), {
                  method: "PUT",
                  body: JSON.stringify(model),
                });
                setManual("");
                setSaved(alias);
                setDraft(null);
                setError("");
                onChange();
              } catch (err) {
                setError(String(err));
              }
            }}
          />
        </aside>
      )}
      {editing !== null && !draft ? (
        <aside className="panel side-panel" aria-labelledby="provider-form-title">
          <ProviderForm
            key={editing}
            name={editing}
            current={current}
            busy={busy}
            onCancel={() => setEditing(null)}
            onSave={async (name, body, id) => {
              if (!editing && Object.hasOwn(catalog.providers, name)) {
                setError("Provider already exists. Choose another name or edit it.");
                return;
              }
              setBusy(true);
              try {
                await api(`/providers/${encodeURIComponent(name)}`, {
                  method: "PUT",
                  body: JSON.stringify(body),
                });
                if (!editing) {
                  setSaved("");
                  setManual(name);
                }
                if (id) setDraft({ provider: name, id });
                setEditing(null);
                setError("");
                onChange();
              } catch (err) {
                setError(String(err));
              } finally {
                setBusy(false);
              }
            }}
          />
        </aside>
      ) : null}
      {deleting ? (
        <ImpactDialog
          kind="provider"
          name={deleting}
          title={`Delete provider ${deleting}?`}
          confirmLabel="Delete provider"
          busy={busy}
          onCancel={() => setDeleting(null)}
          onConfirm={async () => {
            setBusy(true);
            try {
              await api(`/providers/${encodeURIComponent(deleting)}`, { method: "DELETE" });
              setError("");
              onChange();
            } catch (e) {
              setError(String(e));
            } finally {
              setBusy(false);
              setDeleting(null);
            }
          }}
        >
          <p>Deleting this connection also deletes its saved API key.</p>
        </ImpactDialog>
      ) : null}
    </div>
  );
}

function ProviderForm({
  name,
  current,
  busy,
  onCancel,
  onSave,
}: {
  name: string;
  current?: Catalog["providers"][string];
  busy: boolean;
  onCancel: () => void;
  onSave: (
    name: string,
    body: { type: string; base_url: string; api_key?: string },
    id?: string,
  ) => Promise<void>;
}) {
  const impact = useImpact("provider", name);
  const adding = !name;
  const [preset, setPreset] = useState("");
  const [fName, setFName] = useState(name);
  const [type, setType] = useState<string>(current?.type ?? "openai");
  const [url, setUrl] = useState(current?.base_url ?? "");
  const [key, setKey] = useState("");
  const [testing, setTesting] = useState(false);
  const [issue, setIssue] = useState("");
  const [list, setList] = useState<{ models: string[]; more: boolean } | null>(null);
  const [selected, setSelected] = useState("");
  function resetTest() {
    setList(null);
    setIssue("");
    setSelected("");
  }
  async function test() {
    resetTest();
    setTesting(true);
    try {
      setList(
        await api<{ models: string[]; more: boolean }>("/providers/discover", {
          method: "POST",
          body: JSON.stringify({ type, base_url: url, api_key: key }),
        }),
      );
    } catch (err) {
      setIssue(err instanceof Error ? err.message : "Connection failed. Try again.");
    } finally {
      setTesting(false);
    }
  }
  const presetGroups = ["Hosted", "Local / self-hosted", "Custom"] as const;
  return (
    <form
      className="stack"
      onSubmit={async (e) => {
        e.preventDefault();
        if (testing || busy || impact.disabled) return;
        await onSave(fName, { type, base_url: url, ...(key ? { api_key: key } : {}) }, selected);
      }}
    >
      <div className="side-head">
        <h2 id="provider-form-title">{adding ? "Add provider" : `Edit ${name}`}</h2>
        <button type="button" className="icon" aria-label="Close" onClick={onCancel}>
          <CloseIcon />
        </button>
      </div>
      {adding ? (
        <label className="field">
          Start from
          <select
            disabled={testing || busy}
            value={preset}
            onChange={(e) => {
              const p = providerPresets.find((x) => x.id === e.target.value);
              resetTest();
              setKey("");
              setPreset(e.target.value);
              if (p) {
                setFName(p.name);
                setType(p.type);
                setUrl(p.base_url);
              }
            }}
          >
            <option value="">Choose a provider…</option>
            {presetGroups.map((g) => (
              <optgroup key={g} label={g}>
                {providerPresets
                  .filter((p) => p.group === g)
                  .map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.label}
                      {p.note ? `, ${p.note}` : ""}
                    </option>
                  ))}
              </optgroup>
            ))}
          </select>
        </label>
      ) : null}
      <label className="field">
        Name
        <input
          name="provider-name"
          required
          autoComplete="off"
          spellCheck={false}
          pattern="[A-Za-z0-9][A-Za-z0-9._\-]{0,63}"
          title="Letters, digits, dots, dashes and underscores, up to 64 characters"
          value={fName}
          onChange={(e) => setFName(e.target.value)}
          readOnly={!adding}
        />
      </label>
      <label className="field">
        API format
        <select
          value={type}
          disabled={testing || busy || !!current?.engine_kind}
          onChange={(e) => {
            resetTest();
            setType(e.target.value);
          }}
        >
          <option value="openai">OpenAI-compatible</option>
          <option value="anthropic">Anthropic</option>
        </select>
      </label>
      <label className="field">
        Base URL
        <input
          name="base-url"
          readOnly={testing || busy || !!current?.engine_kind}
          type="url"
          required
          autoComplete="off"
          spellCheck={false}
          placeholder="https://api.example.com/v1…"
          value={url}
          onChange={(e) => {
            resetTest();
            setKey("");
            setUrl(e.target.value);
          }}
        />
      </label>
      <label className="field">
        API key
        <input
          name="api_key"
          value={key}
          readOnly={testing || busy}
          onChange={(e) => {
            resetTest();
            setKey(e.target.value);
          }}
          type="password"
          autoComplete="off"
          placeholder={current?.configured ? "Leave empty to keep the saved key…" : "sk-…"}
        />
        <small>
          For a local endpoint without auth, enter any value, such as “none”.
          {current?.engine_kind &&
            " Registered engine origin is immutable; only the API key can be changed here."}
        </small>
      </label>
      {adding && (
        <div className="stack">
          <button type="button" disabled={testing || busy || !url || !key.trim()} onClick={test}>
            {testing ? "Checking connection..." : "Test connection"}
          </button>
          <small>
            Lists models without saving or sending a prompt. You can save manually if listing is
            unavailable.
          </small>
          {issue && (
            <p role="alert" className="warn-text">
              {issue}
            </p>
          )}
          <div role="status">
            {list && (
              <p className="notice">
                Connected. Found {list.models.length} models{list.more ? " on the first page" : ""}.
                Chat support has not been tested.
              </p>
            )}
          </div>
          {list && list.models.length > 0 && (
            <label className="field">
              Configure a chat model after saving
              <select value={selected} onChange={(e) => setSelected(e.target.value)}>
                <option value="">Save provider only</option>
                {list.models.map((id) => (
                  <option key={id} value={id}>
                    {id}
                  </option>
                ))}
              </select>
            </label>
          )}
        </div>
      )}
      {impact.panel}
      {current && (type !== current.type || url !== current.base_url) && !key && (
        <p className="warn-text">
          Changing the URL or protocol clears the saved credential. Enter a new key to keep this
          connection working.
        </p>
      )}
      <div className="actions">
        <button className="primary" disabled={testing || busy || impact.disabled}>
          {busy ? "Saving…" : selected ? "Save & configure alias" : "Save provider"}
        </button>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

export function ModelsPanel({
  catalog,
  canEdit,
  begin,
  next,
  onChange,
}: {
  catalog: Catalog;
  canEdit: boolean;
  begin: boolean;
  next: NextStep;
  onChange: () => void;
}) {
  const [editing, setEditing] = useState<string | null>(begin && canEdit ? "" : null);
  const [saved, setSaved] = useState("");
  const [deleting, setDeleting] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <div className="split">
      <section className="panel split-main">
        <PanelHeading
          title="Model aliases"
          description="Apps call an alias. The gateway maps it to a provider model, so you can switch providers without changing app code."
        >
          {canEdit && editing === null ? (
            <button className="primary" onClick={() => setEditing("")}>
              Add alias
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={error} />
        {saved && editing === null && (
          <div className="notice actions">
            Alias {saved} saved.{" "}
            <button onClick={() => next("policies", saved)}>Create policy for {saved}</button>
          </div>
        )}
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Alias</th>
                <th>Provider model</th>
                <th className="num">Input / output per 1M tokens</th>
                <th>Provider</th>
                <th>
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {Object.entries(catalog.models).map(([name, m]) => (
                <tr key={name}>
                  <td>
                    <strong>{name}</strong>
                    <RouteNotice catalog={catalog} alias={name} />
                    {!!m.cache_ttl_seconds && <small>Cache · {m.cache_ttl_seconds}s</small>}
                    {m.free ? (
                      <small>Free</small>
                    ) : !m.input_usd_per_million && !m.output_usd_per_million ? (
                      <small className="warn-text">Pricing missing</small>
                    ) : null}
                    {m.fallbacks?.length ? (
                      <small>
                        {m.adaptive ? "Adaptive pool" : "Fallback"}:{" "}
                        {m.fallbacks.map((f) => f.alias).join(m.adaptive ? ", " : " → ")}
                      </small>
                    ) : null}
                  </td>
                  <td className="mono">
                    {m.model}
                    <small>
                      Up to {formatNumber(m.max_input_tokens)} in,{" "}
                      {formatNumber(m.max_output_tokens)} out
                    </small>
                    {(m.context_window_tokens || m.quantization) && (
                      <small>
                        Declared:{" "}
                        {m.context_window_tokens
                          ? formatNumber(m.context_window_tokens) + " context"
                          : "Context unset"}
                        {" · "}
                        {m.quantization || "Quantization unset"}
                      </small>
                    )}
                  </td>
                  <td className="num">
                    ${m.input_usd_per_million} / ${m.output_usd_per_million}
                  </td>
                  <td>
                    <span className="badge">{m.provider}</span>
                    <small>
                      {catalog.providers[m.provider]?.configured ? (
                        "Key saved"
                      ) : (
                        <span className="warn-text">Provider key missing</span>
                      )}
                    </small>
                  </td>
                  <td>
                    {canEdit ? (
                      <div className="actions end">
                        <button onClick={() => setEditing(name)} aria-label={`Edit ${name}`}>
                          Edit
                        </button>
                        <button onClick={() => setDeleting(name)} aria-label={`Delete ${name}`}>
                          Delete
                        </button>
                      </div>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      {editing !== null ? (
        <aside className="panel side-panel" aria-labelledby="model-form-title">
          <ModelEditor
            key={editing}
            name={editing}
            model={catalog.models[editing]}
            models={catalog.models}
            providers={Object.keys(catalog.providers)}
            onCancel={() => setEditing(null)}
            onSave={async (name, model) => {
              if (!editing && Object.hasOwn(catalog.models, name)) {
                setError("Alias already exists. Choose another name or edit the existing alias.");
                return;
              }
              try {
                await api(`/models/${encodeURIComponent(name)}`, {
                  method: "PUT",
                  body: JSON.stringify(model),
                });
                if (!editing) setSaved(name);
                setEditing(null);
                setError("");
                onChange();
              } catch (e) {
                setError(String(e));
              }
            }}
          />
        </aside>
      ) : null}
      {deleting ? (
        <ImpactDialog
          kind="model"
          name={deleting}
          title={`Delete model alias ${deleting}?`}
          confirmLabel="Delete alias"
          busy={busy}
          onCancel={() => setDeleting(null)}
          onConfirm={async () => {
            setBusy(true);
            try {
              await api(`/models/${encodeURIComponent(deleting)}`, { method: "DELETE" });
              setError("");
              onChange();
            } catch (e) {
              setError(String(e));
            } finally {
              setBusy(false);
              setDeleting(null);
            }
          }}
        >
          <p>Apps using this alias will need another model name.</p>
        </ImpactDialog>
      ) : null}
    </div>
  );
}

export function ModelEditor({
  name,
  model,
  providers,
  models,
  initialID,
  fixedMapping = false,
  bare = false,
  onCancel,
  onSave,
}: {
  name: string;
  model?: Model;
  providers: string[];
  models?: Catalog["models"];
  initialID?: string;
  fixedMapping?: boolean;
  /** Leave out the heading and close button, for when a dialog already has them. */
  bare?: boolean;
  onCancel: () => void;
  onSave: (name: string, m: Model) => Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const impact = useImpact("model", name);
  const [adaptive, setAdaptive] = useState(model?.adaptive ?? false);
  const [backups, setBackups] = useState(model?.fallbacks ?? []);
  return (
    <form
      className="stack"
      onSubmit={async (e) => {
        e.preventDefault();
        if (impact.disabled) return;
        const d = new FormData(e.currentTarget);
        setBusy(true);
        try {
          await onSave(String(d.get("name")), {
            provider: String(d.get("provider")),
            ...(backups.length
              ? { fallbacks: backups, ...(adaptive ? { adaptive: true } : {}) }
              : {}),
            model: String(d.get("model")),
            max_input_tokens: Number(d.get("input")),
            max_output_tokens: Number(d.get("output")),
            ...pricing(d),
            ...stated("images", d.get("images")),
            ...stated("pdf", d.get("pdf")),
            ...stated("thinking", d.get("thinking")),
            ...positive("cache_ttl_seconds", d.get("cache_ttl_seconds")),
            ...positive("thinking_budget", d.get("thinking_budget")),
            ...positive("default_max_tokens", d.get("default_max_tokens")),
            ...(d.get("disable_thinking") ? { disable_thinking: true } : {}),
            ...positive("context_window_tokens", d.get("context_window_tokens")),
            ...(String(d.get("quantization") || "").trim()
              ? { quantization: String(d.get("quantization")).trim() }
              : {}),
          });
        } finally {
          setBusy(false);
        }
      }}
    >
      {!bare && (
        <div className="side-head">
          <h2 id="model-form-title">{name ? `Edit ${name}` : "Add alias"}</h2>
          <button type="button" className="icon" aria-label="Close" onClick={onCancel}>
            <CloseIcon />
          </button>
        </div>
      )}
      <label className="field">
        Alias
        <input
          name="name"
          required
          maxLength={120}
          autoComplete="off"
          spellCheck={false}
          placeholder="fast…"
          defaultValue={name}
          readOnly={!!name}
        />
      </label>
      <label className="field">
        Provider
        <select name="provider" defaultValue={model?.provider}>
          {providers.map((p) => (
            <option key={p}>{p}</option>
          ))}
        </select>
      </label>
      <label className="field">
        Provider model ID
        <input
          name="model"
          required
          autoComplete="off"
          spellCheck={false}
          placeholder="gpt-4o-mini…"
          defaultValue={model?.model ?? initialID}
          readOnly={fixedMapping}
        />
      </label>
      <PricingFields model={model} />
      <details className="setup-details" open={fixedMapping || undefined}>
        <summary>Token limits and deployment details</summary>
        <div className="stack">
          {" "}
          <div className="form-pair">
            <label className="field">
              Max input tokens
              <input
                name="input"
                type="number"
                inputMode="numeric"
                min="1"
                required
                defaultValue={
                  fixedMapping ? model?.max_input_tokens || "" : (model?.max_input_tokens ?? 32768)
                }
              />
            </label>
            <label className="field">
              Max output tokens
              <input
                name="output"
                type="number"
                inputMode="numeric"
                min="1"
                required
                defaultValue={
                  fixedMapping ? model?.max_output_tokens || "" : (model?.max_output_tokens ?? 4096)
                }
              />
            </label>
          </div>
          <small className="hint">The input bound reserves quota before a request runs.</small>
          <fieldset className="stack">
            <legend>Declared deployment metadata (optional)</legend>
            <small className="hint">
              Operator-supplied, not verified by the engine. The input and output limits together
              must fit a declared context window.
            </small>
            <label className="field">
              Context window (tokens)
              <input
                name="context_window_tokens"
                type="number"
                min="1"
                max="11000000"
                step="1"
                placeholder="Unknown"
                defaultValue={model?.context_window_tokens || ""}
              />
            </label>
            <label className="field">
              Quantization
              <input
                name="quantization"
                maxLength={64}
                placeholder="Unknown (e.g. FP8 or Q4_K_M)"
                defaultValue={model?.quantization || ""}
              />
            </label>
          </fieldset>
        </div>
      </details>
      <details className="setup-details">
        <summary>Capabilities and reasoning</summary>
        <div className="stack">
          {" "}
          <fieldset className="stack">
            <legend>For Ant Code</legend>
            <small className="hint">
              What the model accepts, so the app does not send what it cannot read. Leave a value
              unset to let the app decide.
            </small>
            <div className="form-pair">
              <Capability name="images" label="Images" value={model?.images} />
              <Capability name="pdf" label="PDF files" value={model?.pdf} />
            </div>
            <div className="form-pair">
              <Capability name="thinking" label="Thinking / reasoning" value={model?.thinking} />
              <label className="field">
                Thinking budget (tokens)
                <input
                  name="thinking_budget"
                  type="number"
                  inputMode="numeric"
                  min="1"
                  placeholder="Unset"
                  defaultValue={model?.thinking_budget || ""}
                />
              </label>
            </div>
            <label className="field">
              Default max output tokens
              <input
                name="default_max_tokens"
                type="number"
                inputMode="numeric"
                min="1"
                placeholder="Unset"
                defaultValue={model?.default_max_tokens || ""}
              />
              <small>At most the max output tokens above.</small>
            </label>
          </fieldset>
          <label className="checkbox">
            <input
              name="disable_thinking"
              type="checkbox"
              defaultChecked={model?.disable_thinking ?? false}
            />
            <span className="stack">
              Turn thinking off for every request
              <small>
                For vLLM and TensorFold engines whose model reasons before answering. Callers with a
                short time limit then get the answer instead of being cut off mid-thought.
              </small>
            </span>
          </label>
        </div>
      </details>
      <details className="setup-details" open={!!model?.cache_ttl_seconds || undefined}>
        <summary>
          Response cache{model?.cache_ttl_seconds ? ` · ${model.cache_ttl_seconds}s` : ""}
        </summary>
        <label className="field">
          Keep exact answers for (seconds)
          <input
            name="cache_ttl_seconds"
            type="number"
            min="0"
            max="3600"
            disabled={adaptive}
            defaultValue={model?.cache_ttl_seconds ?? 0}
          />
          <small>
            {adaptive
              ? "Adaptive routing disables caching. Saving removes any existing cache setting."
              : "0 disables caching. Up to 3600 seconds in this gateway’s memory, separate for each API key. Only opted-in text chats at temperature 0 without streaming or tools qualify."}
          </small>
        </label>
      </details>
      {models && (
        <details className="setup-details" open={!!model?.fallbacks?.length || undefined}>
          <summary>Fallback routing</summary>{" "}
          {models && (
            <fieldset className="stack">
              <legend>Fallback models (optional)</legend>
              {!!backups.length && (
                <label className="checkbox">
                  <input
                    type="checkbox"
                    checked={adaptive}
                    onChange={(e) => setAdaptive(e.target.checked)}
                  />{" "}
                  Adaptive load balancing
                </label>
              )}
              {adaptive && backups.length ? (
                <small>
                  Any eligible model can receive the full prompt first, including during performance
                  checks. Choose interchangeable models only. Routing considers speed, active
                  requests and failures. Prices vary by model and the budget covers all routes.
                </small>
              ) : (
                <small>
                  On HTTP 429, 502, 503 or 504, try these aliases in order instead of retrying the
                  primary. Only aliases the caller can use are eligible. Each may receive the full
                  prompt and increases the budget reservation.
                </small>
              )}
              {[0, 1].map((i) => {
                if (i === 1 && !backups.length) return null;
                const current = backups[i];
                return (
                  <label className="field" key={i}>
                    {adaptive
                      ? `Pool member ${i + 1}`
                      : i === 0
                        ? "First fallback"
                        : "Second fallback"}
                    <select
                      value={current?.alias ?? ""}
                      onChange={(e) => {
                        const alias = e.target.value;
                        const next = backups.slice();
                        if (alias) next[i] = { alias, provider: models[alias].provider };
                        else next.splice(i, 1);
                        if (!next.length) setAdaptive(false);
                        setBackups(next);
                      }}
                    >
                      <option value="">None</option>
                      {Object.entries(models)
                        .filter(
                          ([id]) =>
                            id !== name && !backups.some((f, j) => j !== i && f.alias === id),
                        )
                        .map(([id, m]) => (
                          <option key={id} value={id}>
                            {id} / {m.provider} / {m.model}
                          </option>
                        ))}
                    </select>
                    {current && models[current.alias]?.provider !== current.provider && (
                      <small role="alert">
                        Provider changed or alias removed. Clear this selection and choose again.
                      </small>
                    )}
                  </label>
                );
              })}
              {backups.length > 0 && (
                <small>
                  Review the providers above before saving. Backups use their own prices and do not
                  chain to other backups.
                </small>
              )}
            </fieldset>
          )}
        </details>
      )}
      {impact.panel}
      <div className="actions">
        <button className="primary" disabled={busy || impact.disabled}>
          {busy ? "Saving…" : "Save alias"}
        </button>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** A yes / no / unset choice; unset leaves the decision to the client. */
function Capability({ name, label, value }: { name: string; label: string; value?: boolean }) {
  return (
    <label className="field">
      {label}
      <select
        name={name}
        aria-label={label}
        defaultValue={value === undefined ? "" : value ? "yes" : "no"}
      >
        <option value="">Unset</option>
        <option value="yes">Yes</option>
        <option value="no">No</option>
      </select>
    </label>
  );
}
const stated = (key: string, v: FormDataEntryValue | null) =>
  v === "yes" ? { [key]: true } : v === "no" ? { [key]: false } : {};
const positive = (key: string, v: FormDataEntryValue | null) =>
  Number(v) > 0 ? { [key]: Number(v) } : {};

/** Connectors: external MCP servers reached through /v1/mcp. Owners edit; everyone else reads. */
export function ConnectorsPanel({ canEdit, generation }: { canEdit: boolean; generation: number }) {
  const [connectors, setConnectors] = useState<Connector[]>([]);
  const [editing, setEditing] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [reload, setReload] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    api<Connector[]>("/connectors", { signal: c.signal })
      .then((v) => {
        setConnectors(v);
        setError("");
      })
      .catch((e) => !c.signal.aborted && setError(String(e)));
    return () => c.abort();
  }, [generation, reload]);
  const current = editing ? connectors.find((c) => c.name === editing) : undefined;
  async function put(name: string, body: Record<string, unknown>) {
    setBusy(true);
    try {
      await api(`/connectors/${encodeURIComponent(name)}`, {
        method: "PUT",
        body: JSON.stringify(body),
      });
      setEditing(null);
      setError("");
      setReload((n) => n + 1);
    } catch (err) {
      setError(String(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="split">
      <section className="panel split-main">
        <PanelHeading
          title="Connectors"
          description="Ant Code calls these through POST /v1/mcp. Credentials are encrypted here and never sent to anyone's computer. Grant a connector to a group on Policies."
        >
          {canEdit && editing === null ? (
            <button className="primary" onClick={() => setEditing("")}>
              Add connector
            </button>
          ) : null}
        </PanelHeading>
        <ErrorNote error={error} />
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>URL</th>
                <th>Access</th>
                <th>Status</th>
                <th>
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {connectors.map((c) => (
                <tr key={c.name}>
                  <td>
                    <strong>{c.name}</strong>
                    <small>Remote MCP · tools appear as {c.name}__&lt;tool&gt;</small>
                  </td>
                  <td className="mono break">{c.url}</td>
                  <td>
                    {c.auth === "per_user" ? (
                      <>
                        Own accounts
                        <small>
                          {c.connected_users} {c.connected_users === 1 ? "person" : "people"}{" "}
                          connected
                        </small>
                      </>
                    ) : c.credential_configured ? (
                      "Shared token"
                    ) : (
                      <span className="hint">No token</span>
                    )}
                  </td>
                  <td>
                    {canEdit ? (
                      <label className="checkbox">
                        <input
                          type="checkbox"
                          checked={c.enabled}
                          disabled={busy}
                          aria-label={`${c.name} enabled`}
                          onChange={(e) =>
                            put(c.name, { ...setupOf(c), enabled: e.target.checked })
                          }
                        />
                        {c.enabled ? "On" : "Off"}
                      </label>
                    ) : c.enabled ? (
                      "On"
                    ) : (
                      "Off"
                    )}
                  </td>
                  <td>
                    {canEdit ? (
                      <div className="actions end">
                        <button onClick={() => setEditing(c.name)}>Edit</button>
                        <button onClick={() => setDeleting(c.name)}>Delete</button>
                      </div>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {connectors.length === 0 && !error ? (
          <Empty title="No connectors yet.">
            <p>Add a remote MCP server, then grant it to a group on Policies.</p>
          </Empty>
        ) : null}
      </section>
      {editing !== null ? (
        <aside className="panel side-panel" aria-labelledby="connector-form-title">
          <ConnectorForm
            key={editing}
            name={editing}
            current={current}
            busy={busy}
            onCancel={() => setEditing(null)}
            onSave={(name, body) => put(name, body)}
          />
        </aside>
      ) : null}
      {deleting ? (
        <ConfirmDialog
          title={`Delete connector ${deleting}?`}
          confirmLabel="Delete connector"
          busy={busy}
          onCancel={() => setDeleting(null)}
          onConfirm={async () => {
            setBusy(true);
            try {
              await api(`/connectors/${encodeURIComponent(deleting)}`, { method: "DELETE" });
              setError("");
              setReload((n) => n + 1);
            } catch (e) {
              setError(String(e));
            } finally {
              setBusy(false);
              setDeleting(null);
            }
          }}
        >
          <p>
            Its tools disappear from Ant Code, and its saved credential and everyone&apos;s
            connected accounts are deleted. A connector that a policy still grants cannot be
            deleted; remove it from the policy first.
          </p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}

/** The fields that say how a connector is set up, sent again with every save. */
const setupOf = (c: Connector) => ({
  kind: c.kind,
  url: c.url,
  auth: c.auth,
  oauth_issuer: c.oauth_issuer,
  oauth_client_id: c.oauth_client_id,
  oauth_scopes: c.oauth_scopes,
  auth_header: c.auth_header,
});

function ConnectorForm({
  name,
  current,
  busy,
  onCancel,
  onSave,
}: {
  name: string;
  current?: Connector;
  busy: boolean;
  onCancel: () => void;
  onSave: (name: string, body: Record<string, unknown>) => Promise<void>;
}) {
  const impact = useImpact("provider", name);
  const adding = !name;
  const [removeCredential, setRemoveCredential] = useState(false);
  const [auth, setAuth] = useState<Connector["auth"]>(current?.auth ?? "shared");
  const perUser = auth === "per_user";
  const callback = `${typeof window === "undefined" ? "" : window.location.origin}/connectors/oauth/callback`;
  return (
    <form
      className="stack"
      onSubmit={async (e) => {
        e.preventDefault();
        const d = new FormData(e.currentTarget);
        const credential = String(d.get("credential") ?? "");
        await onSave(adding ? String(d.get("name")) : name, {
          kind: "remote_mcp",
          url: String(d.get("url")),
          enabled: d.get("enabled") === "on",
          auth,
          ...(perUser
            ? {
                oauth_issuer: String(d.get("oauth_issuer")),
                oauth_client_id: String(d.get("oauth_client_id")),
                oauth_scopes: String(d.get("oauth_scopes") ?? ""),
              }
            : { auth_header: String(d.get("auth_header") ?? "") }),
          ...(removeCredential ? { credential: "" } : credential ? { credential } : {}),
        });
      }}
    >
      <div className="side-head">
        <h2 id="connector-form-title">{adding ? "Add connector" : `Edit ${name}`}</h2>
        <button type="button" className="icon" aria-label="Close" onClick={onCancel}>
          <CloseIcon />
        </button>
      </div>
      <label className="field">
        Name
        <input
          name="name"
          required
          pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,63}"
          title="letters, digits, - and _ (max 64), no double underscore"
          autoComplete="off"
          spellCheck={false}
          placeholder="rag…"
          defaultValue={name}
          readOnly={!adding}
        />
        <small>Tools show up in Ant Code as name__tool, so keep it short.</small>
      </label>
      <label className="field">
        MCP server URL
        <input
          name="url"
          type="url"
          required
          spellCheck={false}
          placeholder="https://tools.example/mcp"
          defaultValue={current?.url}
        />
        <small>
          https only. Servers on the internal network need their range in connectors.allowed_cidrs.
        </small>
      </label>
      <label className="field">
        Sign-in
        <select value={auth} onChange={(e) => setAuth(e.target.value as Connector["auth"])}>
          <option value="shared">One shared token for everyone</option>
          <option value="per_user">Each person connects their own account (OAuth)</option>
        </select>
        <small>
          {perUser
            ? "Calls run with each person's own permissions at the service. People are asked to connect the first time they use it."
            : "Everyone granted this connector acts as the token's account."}
          {!adding && current && current.auth !== auth
            ? " Changing this disconnects everyone who connected an account."
            : ""}
        </small>
      </label>
      {perUser ? (
        <>
          <label className="field">
            OAuth issuer
            <input
              name="oauth_issuer"
              type="url"
              required
              spellCheck={false}
              placeholder="https://git.example"
              defaultValue={current?.oauth_issuer}
            />
            <small>Its /.well-known/openid-configuration is read for the sign-in endpoints.</small>
          </label>
          <label className="field">
            OAuth client ID
            <input
              name="oauth_client_id"
              required
              autoComplete="off"
              spellCheck={false}
              defaultValue={current?.oauth_client_id}
            />
            <small>
              Register an application at the provider with the redirect URI{" "}
              <span className="mono break">{callback}</span>
            </small>
          </label>
          <label className="field">
            Scopes
            <input
              name="oauth_scopes"
              autoComplete="off"
              spellCheck={false}
              placeholder="read:repository read:issue…"
              defaultValue={current?.oauth_scopes}
            />
            <small>
              Space-separated. openid and email are always added: the account must have the same
              e-mail address as the person&apos;s sign-in here.
            </small>
          </label>
        </>
      ) : (
        <label className="field">
          Auth header
          <input
            name="auth_header"
            autoComplete="off"
            spellCheck={false}
            pattern="[A-Za-z0-9][A-Za-z0-9\-]{0,63}"
            title="a header name: letters, digits and -"
            placeholder="Authorization (Bearer)"
            defaultValue={current?.auth_header}
          />
          <small>
            Leave empty to send Authorization: Bearer &lt;credential&gt;. Otherwise the credential
            is sent as is in this header, for example ApiKey for Homarr or X-API-Key.
          </small>
        </label>
      )}
      <label className="field">
        {perUser ? "OAuth client secret" : "Credential"}
        <input
          name="credential"
          type="password"
          autoComplete="off"
          disabled={removeCredential}
          placeholder={
            current?.credential_configured
              ? "Leave empty to keep the saved one…"
              : perUser
                ? "Client secret (empty for a public client)…"
                : "Token…"
          }
        />
        <small>
          {perUser
            ? "Used only between the gateway and the provider. Never shown again."
            : "Sent to the server in the auth header above. Never shown again."}
        </small>
      </label>
      {current?.credential_configured ? (
        <label className="checkbox">
          <input
            type="checkbox"
            checked={removeCredential}
            onChange={(e) => setRemoveCredential(e.target.checked)}
          />
          Remove the saved credential
        </label>
      ) : null}
      <label className="checkbox">
        <input name="enabled" type="checkbox" defaultChecked={current ? current.enabled : true} />
        Enabled
      </label>
      <div className="actions">
        <button className="primary" disabled={busy}>
          {busy ? "Saving…" : "Save connector"}
        </button>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
