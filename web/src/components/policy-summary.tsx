import type { Policy } from "@/lib/api";
import { money, formatNumber } from "@/lib/format";

export function PolicySummary({ policy: p, sources = [] }: { policy: Policy; sources?: Policy[] }) {
  const unlimited = sources.filter((s) => !s.monthly_budget_microusd);
  return (
    <div className="notice stack" role="status">
      <strong>
        {p.allowed_models.length} models ·{" "}
        {p.monthly_budget_microusd
          ? money(p.monthly_budget_microusd) + " / month"
          : "No monthly limit"}
      </strong>
      <span>{p.allowed_models.join(", ")}</span>
      <span>
        {formatNumber(p.rpm)} requests per minute · {p.concurrency} at once
      </span>
      <span>Connectors: {p.allowed_connectors?.join(", ") || "None"}</span>
      {sources.length > 1 && (
        <>
          {unlimited.length > 0 && (
            <strong className="warn-text">
              Unlimited budget from {unlimited.map((s) => s.name).join(", ")}
            </strong>
          )}
          <details>
            <summary>How these policies combine</summary>
            <p>Access is combined. The highest limits apply, including unlimited budgets.</p>
            {sources.map((s) => (
              <p key={s.name}>
                <strong>{s.name}</strong> · {s.rpm} RPM · {s.concurrency} at once ·{" "}
                {s.monthly_budget_microusd ? money(s.monthly_budget_microusd) : "No limit"}
                <br />
                {s.allowed_models.join(", ")}
                {s.allowed_connectors?.length ? " / " + s.allowed_connectors.join(", ") : ""}
              </p>
            ))}
          </details>
        </>
      )}
    </div>
  );
}
