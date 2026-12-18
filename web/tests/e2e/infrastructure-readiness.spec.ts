import { expect, test, type Page } from "@playwright/test";

async function mockReadiness(page: Page, enabled = true) {
  let reads = 0;
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    expect(req.method()).toBe("GET");
    const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes") result = { enabled, nodes: [] };
    else if (path === "node-registry") result = { enabled: false, nodes: [] };
    else if (path === "engine-providers")
      result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "readiness") {
      reads++;
      result = {
        schema_version: 1,
        observed_at: new Date().toISOString(),
        overall: enabled ? "blocked" : "needs_review",
        counts: { pass: 0, warning: 0, blocker: enabled ? 1 : 0, unknown: 1 },
        checks: [
          {
            group: "health",
            subject: "Controller",
            status: "unknown",
            evidence: "No current observation",
          },
          ...(enabled
            ? [
                {
                  group: "failover",
                  subject: "coding / model",
                  status: "blocker",
                  evidence: "No eligible exact-model replica",
                },
              ]
            : []),
        ],
        models: enabled
          ? [
              {
                pool: "coding",
                model: "model",
                eligible_replicas: 0,
                eligible_nodes: 0,
                surviving_replicas_after_node_loss: 0,
                minimum_ready: 1,
              },
            ]
          : [],
        inventory_truncated: false,
      };
    }
    await route.fulfill({ json: result });
  });
  return () => reads;
}

test("readiness reads on its own, filters by result, exports, and manual checks never override blockers", async ({
  page,
}) => {
  const reads = await mockReadiness(page);
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Production readiness", exact: true }).click();
  const panel = page.getByRole("region", { name: "Production readiness", exact: true });
  await expect(panel.getByRole("heading", { name: "Blocked", exact: true })).toBeVisible();
  // It reads on its own (a development server runs the effect twice, a build once).
  expect(reads()).toBeGreaterThan(0);
  const first = reads();
  await expect(panel.getByText("No eligible exact-model replica", { exact: true })).toBeVisible();
  await panel.getByRole("button", { name: /^Unknown/ }).click();
  await expect(panel.getByText("No eligible exact-model replica", { exact: true })).toHaveCount(0);
  const checkbox = panel.getByRole("checkbox").first();
  await checkbox.check();
  await expect(panel.getByText("1 of 5 done")).toBeVisible();
  await expect(panel.getByRole("heading", { name: "Blocked", exact: true })).toBeVisible();
  const downloading = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export report" }).click();
  expect((await downloading).suggestedFilename()).toBe("queen-production-readiness.json");
  await page.getByRole("button", { name: "Check again" }).click();
  await expect.poll(() => reads()).toBe(first + 1);
  await expect(panel.getByText("0 of 5 done")).toBeVisible();
  await expect(checkbox).not.toBeChecked();
});

test("readiness is available with a disabled collector and shows what is unknown", async ({
  page,
}) => {
  await mockReadiness(page, false);
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Production readiness", exact: true }).click();
  const panel = page.getByRole("region", { name: "Production readiness", exact: true });
  await expect(panel.getByRole("heading", { name: "Needs review", exact: true })).toBeVisible();
  await expect(panel.getByText("No current model evidence.", { exact: true })).toBeVisible();
});
