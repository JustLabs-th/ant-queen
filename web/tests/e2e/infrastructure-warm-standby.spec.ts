import { expect, test } from "@playwright/test";

test("warm standby inventory is read-only and shows readiness and forecast", async ({ page }) => {
  const writes: string[] = [];
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
    if (req.method() !== "GET") writes.push(req.method() + " " + path);
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "autoscaling") result = { pools: [] };
    else if (path === "warm-standby")
      result = {
        schema_version: 1,
        pools: [
          {
            pool: "coding",
            active: 1,
            standby_ready: 1,
            strict_qualification: true,
            forecast: {
              state: "rising",
              samples: 12,
              slope_percent_per_minute: 4.5,
              current_percent: 62,
              projected_percent: 84.5,
              horizon_minutes: 5,
            },
            standby: [
              { replica: "gpu-b", node: "spark-b", ready: true },
              { replica: "gpu-c", node: "spark-c", ready: false, reason: "not_idle" },
            ],
          },
          {
            pool: "chat",
            active: 2,
            standby_ready: 0,
            strict_qualification: false,
            forecast: {
              state: "insufficient",
              samples: 2,
              slope_percent_per_minute: 0,
              current_percent: 0,
              projected_percent: 0,
              horizon_minutes: 5,
            },
            standby: [],
          },
        ],
      };
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Scaling & capacity", exact: true }).click();
  await page.getByRole("tab", { name: "Warm standby" }).click();
  const panel = page.getByRole("region", { name: "Warm standby inventory" });
  await expect(panel.getByText("1 active · 1 standby ready")).toBeVisible();
  await expect(panel.getByText(/standby still needs compatibility qualification/)).toBeVisible();
  await expect(panel.getByText("62% now, 85% expected in 5 min (+4.5 points/min)")).toBeVisible();
  await expect(panel.getByRole("row", { name: /gpu-b.*Ready/ })).toBeVisible();
  await expect(panel.getByRole("row", { name: /gpu-c.*Not idle/ })).toBeVisible();
  await expect(panel.getByText("Not enough recent load samples yet (2)")).toBeVisible();
  await expect(panel.getByText("No drained replicas in this pool.")).toBeVisible();
  await expect(panel.getByRole("button")).toHaveCount(0);
  expect(writes).toEqual([]);
});
