import { expect, test, type Page } from "@playwright/test";

const now = () => new Date().toISOString();
const spark = {
  id: "spark-a5a3",
  kind: "gb10",
  status: "online",
  observed_at: now(),
  cpu_pct: 9,
  memory_total_mib: 124928,
  memory_used_mib: 47000,
  gpus: [
    {
      name: "NVIDIA GB10",
      utilization_pct: 79,
      temperature_c: 53,
      power_w: 41,
      memory_total_mib: null,
      memory_used_mib: null,
    },
  ],
};
const record = {
  id: "spark-a5a3",
  host: "192.168.100.27",
  port: 22,
  user: "queen-monitor",
  kind: "gb10",
  cluster: "",
  fingerprint: "",
  revision: "a".repeat(32),
  source: "registry",
};

async function mock(
  page: Page,
  { engines, aliases, policies }: { engines: boolean; aliases: boolean; policies: string[] },
) {
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes") result = { enabled: true, nodes: [spark] };
    else if (path === "node-registry") result = { enabled: true, nodes: [record] };
    else if (path === "engine-providers")
      result = {
        engines: engines
          ? [
              {
                name: "spark-qwen4",
                node: "spark-a5a3",
                engine: "tensorfold",
                base_url: "http://192.168.100.27:8888/v1",
                configured: true,
                node_current: true,
                shadowed: false,
                updated_at: now(),
              },
            ]
          : [],
        nodes: [{ id: "spark-a5a3", host: "192.168.100.27", kind: "gb10" }],
        kinds: [{ name: "tensorfold", protocol: "openai", metric_contract: true }],
        inventory_available: true,
      };
    else if (path === "analytics")
      result = {
        enabled: true,
        benchmark_enabled: false,
        persistent: true,
        series: [],
        alerts: [],
        benchmarks: [],
      };
    await route.fulfill({ json: result });
  });
  await page.route("**/admin/api/policies", (route) =>
    route.fulfill({
      json: [
        {
          name: "ai-user",
          allowed_models: policies,
          rpm: 0,
          concurrency: 0,
          monthly_budget_microusd: 0,
          allowed_connectors: [],
        },
      ],
    }),
  );
  await page.route("**/admin/api/models", (route) =>
    route.fulfill({
      json: {
        models: aliases ? { "qwen4-35b": { provider: "spark-qwen4", model: "Qwen4-35B-FP8" } } : {},
        providers: {},
      },
    }),
  );
}

test("the start page shows the fleet, ticks what is set up and says what comes next", async ({
  page,
}) => {
  await mock(page, { engines: true, aliases: true, policies: ["qwen4-35b"] });
  await page.goto("/admin?view=infrastructure");
  const summary = page.getByRole("region", { name: "Fleet summary" });
  await expect(summary.getByText("1 of 1")).toBeVisible();
  await expect(summary.getByText("Nothing firing")).toBeVisible();
  const steps = page.getByRole("region", { name: "Getting set up" });
  await expect(
    steps.getByRole("heading", { name: "Everything Queen can see is set up" }),
  ).toBeVisible();
  await expect(steps.locator("li[data-done='true']")).toHaveCount(4);
  await expect(steps.getByText("A policy allows qwen4-35b.")).toBeVisible();
  // Machines are cards here too, and a card opens the machine's page.
  await page.getByRole("link", { name: "spark-a5a3, open machine" }).click();
  await expect(page).toHaveURL(/section=nodes&node=spark-a5a3|node=spark-a5a3/);
});

test("with a machine but no engine, the next step is the engine", async ({ page }) => {
  await mock(page, { engines: false, aliases: false, policies: [] });
  await page.goto("/admin?view=infrastructure");
  const steps = page.getByRole("region", { name: "Getting set up" });
  await expect(
    steps.getByRole("heading", { name: "Next: register an engine on it" }),
  ).toBeVisible();
  await expect(steps.locator("li[data-done='true']")).toHaveCount(1);
  await expect(steps.getByRole("link", { name: "Add an engine" })).toBeVisible();
});

test("an alias that no policy lists leaves access as the next step", async ({ page }) => {
  await mock(page, { engines: true, aliases: true, policies: [] });
  await page.goto("/admin?view=infrastructure");
  const steps = page.getByRole("region", { name: "Getting set up" });
  await expect(steps.getByRole("heading", { name: "Next: let people use it" })).toBeVisible();
  await expect(steps.locator("li[data-done='true']")).toHaveCount(3);
  await expect(steps.getByRole("link", { name: "Choose access" })).toBeVisible();
});

test("guided setup shows its steps and a machine card to choose", async ({ page }) => {
  await mock(page, { engines: false, aliases: false, policies: [] });
  await page.goto("/admin?view=infrastructure");
  await page.getByRole("button", { name: "Start guided setup" }).click();
  const setup = page.getByRole("region", { name: "Infrastructure setup wizard" });
  const progress = setup.getByRole("list", { name: "Setup progress" });
  await expect(progress.getByRole("listitem")).toHaveCount(4);
  await expect(progress.locator("li[aria-current='step']")).toHaveText(/Choose connection/);
  await setup.getByRole("button", { name: "Start setup" }).click();
  await expect(progress.locator("li[aria-current='step']")).toHaveText(/Choose a machine/);
  await setup.getByRole("link", { name: "spark-a5a3, use this machine" }).click();
  await expect(setup.getByText("Selected node:", { exact: false })).toBeVisible();
  await expect(progress.locator("li[aria-current='step']")).toHaveText(/Engine & model alias/);
  await expect(progress.locator("li[data-state='done']")).toHaveCount(2);
});
