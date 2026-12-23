"use client";
import { Tabs, type Tab } from "./tabs";

/**
 * A managed-pools page: one line saying what pools are, tabs for the parts of the page and only the
 * chosen part on screen, so a page is no longer a stack of every panel at once.
 */
export function PoolsPage({
  tabs,
  tab,
  onTab,
}: {
  tabs: Tab[];
  tab?: string;
  onTab: (id: string) => void;
}) {
  return (
    <div className="pools-page">
      <p className="hint">
        Managed pools are groups of replicas that Queen starts, drains and routes. A single engine
        used directly, as under Machines &amp; engines, does not need any of this.
      </p>
      <Tabs tabs={tabs} tab={tab} onTab={onTab} />
    </div>
  );
}
