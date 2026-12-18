"use client";
import type { KeyboardEvent, ReactNode } from "react";

export type PoolTab = { id: string; label: string; hint: string; content: ReactNode };

/**
 * A managed-pools page: one line saying what pools are, tabs for the parts of the page and only the
 * chosen part on screen, so a page is no longer a stack of every panel at once.
 */
export function PoolsPage({
  tabs,
  tab,
  onTab,
}: {
  tabs: PoolTab[];
  tab?: string;
  onTab: (id: string) => void;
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
    <div className="pools-page">
      <p className="hint">
        Managed pools are groups of replicas that Queen starts, drains and routes. A single engine
        used directly, as under Machines &amp; engines, does not need any of this.
      </p>
      <div className="tabs" role="tablist" aria-label="Sections of this page">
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
      <p className="tab-hint">{current.hint}</p>
      <div
        role="tabpanel"
        id="tab-panel"
        aria-labelledby={`tab-${current.id}`}
        className="stack-panels"
      >
        {current.content}
      </div>
    </div>
  );
}
