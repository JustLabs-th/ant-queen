"use client";
import { createContext, useContext, type ReactNode } from "react";
import { createPortal } from "react-dom";

/** The slot in the page header, beside the title, that a page can put its main actions in. */
export const PageActionsHost = createContext<HTMLElement | null>(null);

/** Renders its children in the page header's action slot, so "Add node" sits on the title's row. */
export function PageActions({ children }: { children: ReactNode }) {
  const host = useContext(PageActionsHost);
  return host ? createPortal(children, host) : null;
}
