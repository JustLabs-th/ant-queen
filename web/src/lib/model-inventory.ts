import type { Model } from "./api";

/** Plain-language names for what the controller can say about an alias's mapping. */
export const statusLabels: Record<string, string> = {
  eligible: "Ready",
  not_eligible: "No ready replica",
  not_advertised: "Engine does not list it",
  unknown: "Not checked",
  pool_missing: "Pool not found",
  invalid_provider: "Provider missing or invalid",
  credential_missing: "Key missing",
  route_unverified: "Route not verified",
  unverified: "Direct, not pool-checked",
};

export const statusTone: Record<string, string> = {
  eligible: "online",
  not_eligible: "offline",
  not_advertised: "offline",
  pool_missing: "offline",
  invalid_provider: "offline",
  credential_missing: "offline",
  route_unverified: "degraded",
  unknown: "pending",
  unverified: "pending",
};

const broken = new Set([
  "not_eligible",
  "not_advertised",
  "pool_missing",
  "invalid_provider",
  "credential_missing",
]);

/** An alias whose mapping the controller found to be broken; "not checked" is not a problem. */
export const needsAttention = (status: string) => broken.has(status);

/** The aliases that already point at this exact model on this provider. */
export function aliasesFor(
  aliases: { name: string; model: { provider: string; model: string } }[],
  provider: string,
  model: string,
): string[] {
  return aliases
    .filter((a) => a.model.provider === provider && a.model.model === model)
    .map((a) => a.name);
}

export type InventoryProvider = {
  name: string;
  kind: "pool" | "registered_engine" | "external" | "invalid_pool";
  pool?: string;
  engine?: string;
  node?: string;
  source: string;
  configured: boolean;
  importable: boolean;
};
export type InventoryAlias = { name: string; model: Model; status: string; pool?: string };
