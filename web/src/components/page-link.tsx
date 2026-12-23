"use client";
import type { ReactNode } from "react";
import { hrefWith, useUrlState, type ParamPatch } from "@/lib/url-state";

/** A link to another state of the console. A plain click stays on the page, so Back returns here. */
export function PageLink({
  to,
  className,
  label,
  children,
}: {
  to: ParamPatch;
  className?: string;
  label?: string;
  children: ReactNode;
}) {
  const [, setParams] = useUrlState();
  return (
    <a
      className={className}
      href={hrefWith(to)}
      aria-label={label}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
        e.preventDefault();
        setParams(to, "push");
      }}
    >
      {children}
    </a>
  );
}
