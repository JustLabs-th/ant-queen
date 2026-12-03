"use client";
import { useEffect, useState } from "react";
import { api, type Catalog, type Key } from "@/lib/api";

export function ModelFilter({
  catalog,
  value,
  onChange,
}: {
  catalog: Catalog;
  value: string;
  onChange: (v: string) => void;
}) {
  return (
    <label className="field">
      Model
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">All models</option>
        {Object.keys(catalog.models).map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
      </select>
    </label>
  );
}

/** Picks an API key by name. Falls back to typing an ID when the key list is not readable. */
export function KeyFilter({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const [keys, setKeys] = useState<Key[] | null>(null);
  useEffect(() => {
    const c = new AbortController();
    api<Key[]>("/keys?include_removed=1", { signal: c.signal })
      .then((k) => !c.signal.aborted && setKeys(k))
      .catch(() => !c.signal.aborted && setKeys(null));
    return () => c.abort();
  }, []);
  if (!keys)
    return (
      <label className="field">
        API key ID
        <input
          name="key-id"
          className="mono"
          value={value}
          autoComplete="off"
          spellCheck={false}
          placeholder="All keys…"
          onChange={(e) => onChange(e.target.value)}
        />
      </label>
    );
  const known = !value || keys.some((k) => k.id === value);
  return (
    <label className="field">
      API key
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">All keys</option>
        {!known ? <option value={value}>{value.slice(0, 12)}…</option> : null}
        {keys.map((k) => (
          <option key={k.id} value={k.id}>
            {k.name}
            {k.revoked_at ? " (revoked)" : ""}
          </option>
        ))}
      </select>
    </label>
  );
}

export function RangePicker({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <div className="field">
      <span id="range-label">Time range</span>
      <div className="segmented" role="group" aria-labelledby="range-label">
        {[
          ["24h", "Last 24 hours"],
          ["7d", "Last 7 days"],
          ["30d", "Last 30 days"],
        ].map(([v, label]) => (
          <button key={v} aria-pressed={value === v} onClick={() => onChange(v)}>
            {label}
          </button>
        ))}
      </div>
    </div>
  );
}
