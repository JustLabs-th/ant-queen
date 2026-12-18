import { expect, test } from "@playwright/test";

async function mockInfrastructure(page: import("@playwright/test").Page, alerts: unknown[] = []) {
  const now = Date.now();
  const points = Array.from({ length: 12 }, (_, i) => ({
    at: new Date(now - (11 - i) * 60000).toISOString(),
    status: "online",
    cpu_pct: 10,
    memory_pct: 40,
    gpu_pct: i * 5,
    temperature_c: 50 + i,
    running_requests: null,
    waiting_requests: null,
    kv_cache_ratio: null,
    generated_tokens_total: null,
    in_flight: null,
  }));
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
    else if (path === "analytics")
      result = {
        enabled: true,
        benchmark_enabled: false,
        persistent: true,
        series: [{ kind: "node", id: "spark-a5a3" }],
        alerts,
        benchmarks: [],
      };
    else if (path?.startsWith("history/")) result = points;
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "autoscaling") result = { pools: [] };
    await route.fulfill({ json: result });
  });
}

test("the menu has nine pages in three groups and old page links still land on their content", async ({
  page,
}) => {
  await mockInfrastructure(page);
  await page.goto("/admin?view=infrastructure");
  const menu = page.getByRole("list", { name: "Infrastructure sections" });
  for (const group of ["Essentials", "Review and plan", "Managed pools"])
    await expect(menu.getByRole("list", { name: group })).toBeVisible();
  await expect(menu.getByRole("link")).toHaveCount(9);

  // "Engines & models" used to be its own page; its link now opens the merged page.
  await page.goto("/admin?view=infrastructure&section=engines");
  await expect(page.getByRole("heading", { level: 1, name: "Machines & engines" })).toBeVisible();
  await expect(menu.getByRole("link", { name: "Machines & engines" })).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(page.getByRole("heading", { name: "Inference engines & models" })).toBeVisible();
});

test("history shows the latest reading per metric, charts the chosen one and reports alerts plainly", async ({
  page,
}) => {
  await mockInfrastructure(page);
  await page.goto("/admin?view=infrastructure&section=analytics");
  const picker = page.getByRole("group", { name: "What to chart" });
  await expect(picker.getByRole("button", { name: /GPU load\s+55%/ })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(page.getByText("is 55% now, and reached 55% at most")).toBeVisible();
  await picker.getByRole("button", { name: /GPU temperature/ }).click();
  await expect(page.getByText("is 61 °C now, and reached 61 °C at most")).toBeVisible();
  await expect(page.getByText("Nothing is over its limits right now.")).toBeVisible();
  await expect(page.getByText("All clear")).toBeVisible();
});

test("a firing alert is called out instead of hidden in a table", async ({ page }) => {
  const at = new Date().toISOString();
  await mockInfrastructure(page, [
    {
      series: { kind: "node", id: "spark-a5a3" },
      rule: "temperature",
      message: "GPU temperature at or above 85 C",
      state: "firing",
      observation: "breaching",
      updated: at,
      since: at,
    },
  ]);
  await page.goto("/admin?view=infrastructure&section=analytics");
  await expect(page.getByText("1 need attention.")).toBeVisible();
  await expect(page.getByText("Needs attention")).toBeVisible();
  await expect(page.getByRole("cell", { name: "GPU temperature at or above 85 C" })).toBeVisible();
});
