import { expect, test } from "@playwright/test";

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
const rtx = {
  id: "rtx-lab",
  kind: "nvidia",
  status: "online",
  observed_at: now(),
  cpu_pct: 21,
  memory_total_mib: 65536,
  memory_used_mib: 18000,
  gpus: [
    {
      name: "NVIDIA RTX PRO 6000",
      utilization_pct: 12,
      temperature_c: 46,
      power_w: 88,
      memory_total_mib: 98304,
      memory_used_mib: 21000,
    },
  ],
};
const record = (id: string, host: string, kind: string) => ({
  id,
  host,
  port: 22,
  user: "queen-monitor",
  kind,
  cluster: "",
  fingerprint: "",
  revision: "a".repeat(32),
  source: "registry",
});

test.beforeEach(async ({ page }) => {
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes") result = { enabled: true, nodes: [spark, rtx] };
    else if (path === "node-registry")
      result = {
        enabled: true,
        nodes: [
          record("spark-a5a3", "192.168.100.27", "gb10"),
          record("rtx-lab", "192.168.100.31", "auto"),
        ],
      };
    else if (path === "engine-providers")
      result = {
        engines: [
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
        ],
        nodes: [
          { id: "spark-a5a3", host: "192.168.100.27", kind: "gb10" },
          { id: "rtx-lab", host: "192.168.100.31", kind: "nvidia" },
        ],
        kinds: [{ name: "tensorfold", protocol: "openai", metric_contract: true }],
        inventory_available: true,
      };
    await route.fulfill({ json: result });
  });
  await page.route("**/admin/api/models", (route) =>
    route.fulfill({
      json: {
        models: { "qwen4-35b": { provider: "spark-qwen4", model: "Qwen4-35B-FP8" } },
        providers: {},
      },
    }),
  );
});

test("each machine is a row with its picture, memory and engines", async ({ page }) => {
  await page.goto("/admin?view=infrastructure&section=nodes");
  const sparkRow = page.getByRole("row", { name: /spark-a5a3/ });
  await expect(sparkRow.getByText("DGX Spark")).toBeVisible();
  // Unified memory is one shared amount, never system memory plus GPU memory.
  await expect(sparkRow.getByText("Shared 46 / 122 GiB")).toBeVisible();
  await expect(sparkRow.getByText("spark-qwen4 · tensorfold")).toBeVisible();
  // The collector's reading wins over what was entered: "auto" became a discrete NVIDIA GPU.
  const rtxRow = page.getByRole("row", { name: /rtx-lab/ });
  await expect(rtxRow.getByText("NVIDIA RTX PRO 6000")).toBeVisible();
  await expect(rtxRow.getByText("GPU 0 · 21 / 96 GiB")).toBeVisible();
  // Each row shows a picture of its hardware.
  await expect(sparkRow.locator("img.hardware-art")).toBeVisible();
  await expect(rtxRow.locator("img.hardware-art")).toBeVisible();
});

test("a row opens the machine's own page, which can be bookmarked and left again", async ({
  page,
}) => {
  await page.goto("/admin?view=infrastructure&section=nodes");
  await page.getByRole("link", { name: "spark-a5a3, open machine" }).click();
  await expect(page).toHaveURL(/section=nodes&node=spark-a5a3|node=spark-a5a3/);
  await expect(page.getByRole("heading", { level: 1, name: "spark-a5a3" })).toBeVisible();
  // Engines are added from here, to this machine.
  await expect(
    page
      .getByRole("region", { name: "Engine and model management" })
      .getByRole("article", { name: "spark-qwen4" }),
  ).toBeVisible();

  await page.getByRole("tab", { name: "GPUs & memory" }).click();
  const readings = page.getByRole("region", { name: "Live readings" });
  await expect(readings.getByText("79%", { exact: true }).first()).toBeVisible();
  await expect(readings.getByText("53 °C").first()).toBeVisible();

  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "spark-a5a3" })).toBeVisible();
  await expect(readings).toBeVisible();

  await page.getByRole("link", { name: "All machines" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Machines & engines" })).toBeVisible();
  await expect(page.getByRole("link", { name: "rtx-lab, open machine" })).toBeVisible();
});

test("a machine that is not registered says so instead of showing an empty page", async ({
  page,
}) => {
  await page.goto("/admin?view=infrastructure&section=nodes&node=gone");
  await expect(page.getByText("That machine is not registered")).toBeVisible();
});
