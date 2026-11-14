"use client";
import { useCallback, useSyncExternalStore } from "react";

// The console keeps its view, filters and the open request in the query string, so every
// screen can be bookmarked, shared and restored with the browser's back button.
const listeners = new Set<() => void>();
function subscribe(listener: () => void) {
  listeners.add(listener);
  window.addEventListener("popstate", listener);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("popstate", listener);
  };
}
const snapshot = () => window.location.search;
const serverSnapshot = () => "";

export type Params = Record<string, string>;
export type ParamPatch = Record<string, string | null | undefined>;

/** Builds a query string from the current URL plus a patch. Empty values are removed. */
export function hrefWith(
  patch: ParamPatch,
  base = typeof window === "undefined" ? "" : snapshot(),
) {
  const next = new URLSearchParams(base);
  for (const [k, v] of Object.entries(patch)) {
    if (v == null || v === "") next.delete(k);
    else next.set(k, v);
  }
  const q = next.toString();
  return q ? `?${q}` : "?";
}

export function useUrlState(): [Params, (patch: ParamPatch, mode?: "push" | "replace") => void] {
  const search = useSyncExternalStore(subscribe, snapshot, serverSnapshot);
  const params = Object.fromEntries(new URLSearchParams(search));
  const set = useCallback((patch: ParamPatch, mode: "push" | "replace" = "replace") => {
    const href = hrefWith(patch);
    const url = `${window.location.pathname}${href === "?" ? "" : href}`;
    if (mode === "push") window.history.pushState(null, "", url);
    else window.history.replaceState(null, "", url);
    listeners.forEach((l) => l());
  }, []);
  return [params, set];
}
