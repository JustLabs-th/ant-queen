export type Status = "pass" | "warning" | "blocker" | "unknown";
export type Overall = "checks_passed" | "needs_review" | "blocked";

/** The headline of a readiness assessment, in words that say what to do next. */
export function verdict(report: { overall: Overall; counts: Partial<Record<Status, number>> }) {
  const { blocker = 0, warning = 0, unknown = 0 } = report.counts;
  const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? "" : "s"}`;
  if (report.overall === "blocked")
    return {
      tone: "blocked",
      title: "Blocked",
      detail: `${plural(blocker, "blocker")} must be fixed before going live.`,
    };
  if (report.overall === "needs_review")
    return {
      tone: "review",
      title: "Needs review",
      detail: `${plural(warning, "warning")} and ${unknown} unknown to look at before going live.`,
    };
  if (report.overall === "checks_passed")
    return {
      tone: "passed",
      title: "Automated checks passed",
      detail: "Everything Queen can check passed. The manual checks below are still yours to do.",
    };
  return null;
}
