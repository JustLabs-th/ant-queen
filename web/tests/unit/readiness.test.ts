import { test } from "node:test";
import assert from "node:assert/strict";
import { verdict } from "../../src/lib/readiness.ts";

test("a blocked assessment says how many blockers must be fixed", () => {
  const result = verdict({ overall: "blocked", counts: { blocker: 2, warning: 1 } });
  assert.equal(result?.title, "Blocked");
  assert.equal(result?.detail, "2 blockers must be fixed before going live.");
});

test("one blocker is singular", () => {
  assert.equal(
    verdict({ overall: "blocked", counts: { blocker: 1 } })?.detail,
    "1 blocker must be fixed before going live.",
  );
});

test("needs review counts warnings and unknowns", () => {
  const result = verdict({ overall: "needs_review", counts: { warning: 1, unknown: 3 } });
  assert.equal(result?.title, "Needs review");
  assert.equal(result?.detail, "1 warning and 3 unknown to look at before going live.");
});

test("passed checks still leave the manual checks to the operator", () => {
  const result = verdict({ overall: "checks_passed", counts: { pass: 12 } });
  assert.equal(result?.title, "Automated checks passed");
  assert.match(result?.detail ?? "", /manual checks below are still yours/);
});

test("an unknown overall value is not shown as a verdict", () => {
  assert.equal(verdict({ overall: "surprise" as never, counts: {} }), null);
});
