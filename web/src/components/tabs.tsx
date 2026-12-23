"use client";
import type { KeyboardEvent, ReactNode } from "react";

export type Tab = { id: string; label: string; hint?: string; content: ReactNode };

/** Tabs for the parts of one page, with only the chosen part on screen. */
export function Tabs({
  tabs,
  tab,
  onTab,
  label = "Sections of this page",
}: {
  tabs: Tab[];
  tab?: string;
  onTab: (id: string) => void;
  label?: string;
}) {
  const current = tabs.find((t) => t.id === tab) ?? tabs[0];
  function move(e: KeyboardEvent<HTMLButtonElement>, index: number) {
    const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const next = tabs[(index + step + tabs.length) % tabs.length];
    onTab(next.id);
    document.getElementById(`tab-${next.id}`)?.focus();
  }
  return (
    <>
      <div className="tabs" role="tablist" aria-label={label}>
        {tabs.map((t, i) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            id={`tab-${t.id}`}
            aria-selected={t.id === current.id}
            aria-controls="tab-panel"
            tabIndex={t.id === current.id ? 0 : -1}
            onClick={() => onTab(t.id)}
            onKeyDown={(e) => move(e, i)}
          >
            {t.label}
          </button>
        ))}
      </div>
      {current.hint && <p className="tab-hint">{current.hint}</p>}
      <div
        role="tabpanel"
        id="tab-panel"
        aria-labelledby={`tab-${current.id}`}
        className="stack-panels"
      >
        {current.content}
      </div>
    </>
  );
}
