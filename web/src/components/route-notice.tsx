import type { Catalog } from "@/lib/api";

export function RouteNotice({ catalog, alias }: { catalog: Catalog; alias: string }) {
  const health = catalog.route_health?.[alias];
  if (!health) return null;
  return (
    <small className="warn-text" role="status">
      {health.state === "probing"
        ? "Recovery check in progress"
        : health.state === "awaiting_probe"
          ? "Next request checks recovery"
          : `Paused until ${new Date(health.retry_at).toLocaleTimeString()} · Next request after that checks recovery`}
    </small>
  );
}
