"use client";
import { useEffect, useState } from "react";
import { api, type Catalog } from "@/lib/api";

export type SetupPage = "providers" | "models" | "policies" | "keys" | "playground";
export type NextStep = (page: SetupPage, value?: string) => void;

export function FirstSteps({
  catalog,
  owner,
  generation,
  next,
}: {
  catalog: Catalog;
  owner: boolean;
  generation: number;
  next: NextStep;
}) {
  const [status, setStatus] = useState<{ policy: boolean; key: boolean; chat: boolean } | null>(
    null,
  );
  useEffect(() => {
    const ctrl = new AbortController();
    api<{ policy: boolean; key: boolean; chat: boolean }>("/setup-status", { signal: ctrl.signal })
      .then(setStatus)
      .catch(() => {
        if (!ctrl.signal.aborted) setStatus(null);
      });
    return () => ctrl.abort();
  }, [generation]);
  if (!status || status.chat) return null;
  const connected = Object.values(catalog.providers).some((p) => p.configured);
  const ready = Object.values(catalog.models).some(
    (m) => catalog.providers[m.provider]?.configured,
  );
  const steps: [SetupPage, string, boolean][] = [
    ["providers", "Connect a provider", connected],
    ["models", "Add a model alias", ready],
    ...(!status.policy && status.key
      ? []
      : [["policies", "Create a policy", status.policy] as [SetupPage, string, boolean]]),
    ["keys", "Create an API key", status.key],
    ["playground", "Send a test message", false],
  ];
  const [target, label] = steps.find((s) => !s[2])!;
  return (
    <section className="panel first-steps" aria-label="First request setup">
      <strong>Send your first request</strong>
      <ol>
        {steps.map(([page, text, done], i) => (
          <li key={page} aria-current={target === page ? "step" : undefined}>
            <span>{done ? "✓" : i + 1}</span>
            {text}
          </li>
        ))}
      </ol>
      {target === "providers" && !owner ? (
        <p>Ask an owner to connect a provider.</p>
      ) : (
        <button className="primary" onClick={() => next(target)}>
          {label}
        </button>
      )}
    </section>
  );
}
