"use client";
import { useState, useRef, useEffect } from "react";
import { createPortal } from "react-dom";
import { api, type Model, type Catalog } from "@/lib/api";
import { useImpact } from "./change-impact";

export function missingPrices(c: Catalog, names: string[], budget: number) {
  return budget > 0
    ? names.filter((n) => {
        const m = c.models[n];
        return m && !m.free && !m.input_usd_per_million && !m.output_usd_per_million;
      })
    : [];
}

export function PricingFields({ model }: { model?: Model }) {
  const [free, setFree] = useState(!!model?.free);
  const [input, setInput] = useState(String(model?.input_usd_per_million ?? 0));
  const [output, setOutput] = useState(String(model?.output_usd_per_million ?? 0));
  return (
    <fieldset className="stack">
      <legend>Pricing</legend>
      <label className="checkbox">
        <input
          type="checkbox"
          name="free"
          checked={free}
          onChange={(e) => setFree(e.target.checked)}
        />
        Free model · no usage charges
      </label>
      {!free && (
        <div className="form-pair">
          <label className="field">
            Input USD per 1M tokens
            <input
              name="input_price"
              type="number"
              inputMode="decimal"
              min="0"
              max="1000000"
              step="any"
              required
              value={input}
              onChange={(e) => setInput(e.target.value)}
            />
          </label>
          <label className="field">
            Output USD per 1M tokens
            <input
              name="output_price"
              type="number"
              inputMode="decimal"
              min="0"
              max="1000000"
              step="any"
              required
              value={output}
              onChange={(e) => setOutput(e.target.value)}
            />
          </label>
        </div>
      )}
      {free ? (
        <small>
          All callers can use this model without spending their gateway budget. Confirm the provider
          does not charge for it.
        </small>
      ) : !Number(input) && !Number(output) ? (
        <small className="warn-text">
          Pricing missing. Keys with a monthly budget cannot use this alias until you set rates or
          confirm it is free.
        </small>
      ) : null}
    </fieldset>
  );
}
export function pricing(d: FormData) {
  return {
    free: d.has("free"),
    input_usd_per_million: Number(d.get("input_price")),
    output_usd_per_million: Number(d.get("output_price")),
  };
}

function PricingDialog({
  name,
  model,
  close,
  saved,
}: {
  name: string;
  model: Model;
  close: () => void;
  saved: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const impact = useImpact("model", name);
  useEffect(() => {
    const el = ref.current!;
    el.showModal();
    return () => el.close();
  }, []);
  return createPortal(
    <dialog
      className="confirm"
      ref={ref}
      aria-labelledby="pricing-title"
      onCancel={(e) => {
        e.preventDefault();
        if (!busy) close();
      }}
    >
      <form
        className="stack"
        onChange={(e) => e.stopPropagation()}
        onSubmit={async (e) => {
          e.stopPropagation();
          e.preventDefault();
          if (impact.disabled || busy) return;
          const rates = pricing(new FormData(e.currentTarget));
          if (!rates.free && !rates.input_usd_per_million && !rates.output_usd_per_million) {
            setError("Enter the provider rates or confirm free usage.");
            return;
          }
          setBusy(true);
          try {
            await api("/models/" + encodeURIComponent(name) + "/pricing", {
              method: "PATCH",
              body: JSON.stringify({ ...rates, provider: model.provider, model: model.model }),
            });
            saved();
            close();
          } catch (err) {
            setError(String(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <h2 id="pricing-title">Set pricing for {name}</h2>
        <small>
          {model.provider} / {model.model} · Applies to everyone using this alias.
        </small>
        <PricingFields />
        {impact.panel}
        {error && <p role="alert">{error}</p>}
        <div className="actions">
          <button className="primary" disabled={busy || impact.disabled}>
            Save pricing
          </button>
          <button type="button" disabled={busy} onClick={close}>
            Cancel
          </button>
        </div>
      </form>
    </dialog>,
    document.body,
  );
}

export function PricingWarning({
  names,
  catalog,
  onUpdated,
}: {
  names: string[];
  catalog: Catalog;
  onUpdated?: () => void;
}) {
  const [editing, setEditing] = useState("");
  if (!names.length) return null;
  return (
    <div className="notice stack" role="alert">
      <strong>Pricing required for budgeted access</strong>
      {names.map((n) => (
        <div key={n}>
          {n}{" "}
          {onUpdated && catalog.models[n] && (
            <button type="button" onClick={() => setEditing(n)}>
              Fix pricing
            </button>
          )}
        </div>
      ))}
      {!onUpdated && <small>Ask an admin to set rates in Models.</small>}
      {editing && onUpdated && catalog.models[editing] && (
        <PricingDialog
          name={editing}
          model={catalog.models[editing]}
          close={() => setEditing("")}
          saved={onUpdated}
        />
      )}
    </div>
  );
}
