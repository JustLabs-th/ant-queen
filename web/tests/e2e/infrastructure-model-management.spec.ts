import { expect, test, type Page } from "@playwright/test";

type Draft = {
  alias: string;
  model: {
    provider: string;
    model: string;
    max_input_tokens: number;
    max_output_tokens: number;
    context_window_tokens?: number;
    quantization?: string;
    images?: boolean;
    input_usd_per_million: number;
    output_usd_per_million: number;
  };
};
async function mockModels(page: Page, available = true) {
  let imports = 0;
  let discoveries = 0;
  const aliases = [
    {
      name: "existing",
      model: {
        provider: "coding-pool",
        model: "qwen/coder",
        max_input_tokens: 4096,
        max_output_tokens: 512,
        input_usd_per_million: 0,
        output_usd_per_million: 0,
      },
      status: available ? "eligible" : "unknown",
      pool: "coding",
    },
  ];
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes") result = { enabled: available, nodes: [] };
    else if (path === "node-registry") result = { enabled: false, nodes: [] };
    else if (path === "engine-providers")
      result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "model-inventory") {
      expect(req.method()).toBe("GET");
      result = {
        inventory: {
          schema_version: 1,
          observed_at: new Date().toISOString(),
          available,
          truncated: false,
          pools: available ? [{ pool: "coding", registered: 2, observed: 2 }] : [],
          models: available
            ? [
                {
                  pool: "coding",
                  model: "qwen/coder",
                  replicas: ["spark", "gpu"],
                  engines: ["vllm", "sglang"],
                  eligible_replicas: 2,
                  eligible_nodes: 2,
                },
                {
                  pool: "coding",
                  model: "busy-model",
                  replicas: ["gpu"],
                  engines: ["vllm"],
                  eligible_replicas: 0,
                  eligible_nodes: 0,
                },
              ]
            : [],
        },
        providers: [
          {
            name: "coding-pool",
            kind: "pool",
            pool: "coding",
            source: "ui",
            configured: true,
            importable: available,
          },
          {
            name: "direct-engine",
            kind: "registered_engine",
            engine: "llama.cpp",
            node: "local",
            source: "ui",
            configured: true,
            importable: true,
          },
        ],
        aliases,
      };
    } else if (path === "engine-providers/direct-engine/discover") {
      expect(req.method()).toBe("POST");
      discoveries++;
      result = { ready: true, models: ["direct-model"], observed_at: new Date().toISOString() };
    } else if (path === "pool-model-aliases" || path === "engine-providers/direct-engine/aliases") {
      expect(req.method()).toBe("POST");
      const draft: Draft = req.postDataJSON();
      expect(draft.model.provider).toBe(
        path === "pool-model-aliases" ? "coding-pool" : "direct-engine",
      );
      expect(draft.model.model).toBe(path === "pool-model-aliases" ? "qwen/coder" : "direct-model");
      expect(draft.model.context_window_tokens).toBe(8192);
      expect(draft.model.quantization).toBe("FP8");
      expect(draft.model.max_input_tokens).toBe(4096);
      expect(draft.model.max_output_tokens).toBe(512);
      expect(draft.model.images).toBe(false);
      imports++;
      aliases.push({
        name: draft.alias,
        model: draft.model,
        status: path === "pool-model-aliases" ? "eligible" : "unverified",
        pool: path === "pool-model-aliases" ? "coding" : "",
      });
      result = draft.model;
    } else if (req.method() !== "GET") throw new Error("Unexpected write: " + path);
    await route.fulfill({ json: result });
  });
  return { imports: () => imports, discoveries: () => discoveries };
}

test("model center imports exact pool and direct models with explicit metadata", async ({
  page,
}) => {
  const calls = await mockModels(page);
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Model management", exact: true }).click();
  const panel = page.getByRole("region", { name: "Model management center" });
  await panel.getByRole("button", { name: "Open model center" }).click();
  await expect(panel.getByRole("table", { name: "Discovered pool models" })).toBeVisible();
  await expect(
    panel.getByRole("button", { name: "Import busy-model via coding-pool" }),
  ).toHaveCount(0);
  await panel.getByLabel("Search models and aliases").fill("busy-model");
  await expect(
    panel.getByRole("button", { name: "Import qwen/coder via coding-pool" }),
  ).toHaveCount(0);
  await panel.getByLabel("Search models and aliases").clear();

  async function fill(alias: string) {
    const form = panel.getByRole("complementary", { name: "Import model alias" });
    await expect(form.getByLabel("Max input tokens", { exact: true })).toHaveValue("");
    await expect(form.getByLabel("Max output tokens", { exact: true })).toHaveValue("");
    await expect(form.getByLabel("Provider model ID")).toHaveAttribute("readonly", "");
    await form.getByLabel("Alias", { exact: true }).fill(alias);
    await form.getByLabel("Max input tokens", { exact: true }).fill("4096");
    await form.getByLabel("Max output tokens", { exact: true }).fill("512");
    await form.getByLabel("Context window (tokens)", { exact: true }).fill("8192");
    await form.getByLabel("Quantization", { exact: true }).fill("FP8");
    await form.getByRole("combobox", { name: "Images", exact: true }).selectOption("no");
    await form.getByRole("button", { name: "Save alias" }).click();
    await expect(panel.getByText("Alias " + alias + " created.", { exact: false })).toBeVisible();
    await expect(
      panel.getByRole("table", { name: "Queen model aliases" }).getByText(alias, { exact: true }),
    ).toBeVisible();
  }
  await panel
    .getByRole("button", { name: "Import qwen/coder via coding-pool", exact: true })
    .click();
  await fill("local-new");
  await expect(
    panel.getByRole("table", { name: "Queen model aliases" }).getByText("Quantization: FP8"),
  ).toBeVisible();
  await panel
    .getByRole("combobox", { name: "Registered engine", exact: true })
    .selectOption("direct-engine");
  await panel.getByRole("button", { name: "Discover registered engine models" }).click();
  await panel
    .getByRole("button", { name: "Import direct-model via direct-engine", exact: true })
    .click();
  await fill("direct-new");
  expect(calls.imports()).toBe(2);
  expect(calls.discoveries()).toBe(1);
});

test("model center stays read-only for admin and marks offline evidence unknown", async ({
  page,
}) => {
  const calls = await mockModels(page, false);
  await page.route("**/admin/api/me", async (route) =>
    route.fulfill({
      json: {
        id: "admin",
        role: "admin",
        email: "admin@example.test",
        auth_mode: "disabled",
        can_read_payload: false,
      },
    }),
  );
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Model management", exact: true }).click();
  const panel = page.getByRole("region", { name: "Model management center" });
  await panel.getByRole("button", { name: "Open model center" }).click();
  await expect(panel.getByText(/Controller model inventory unavailable/)).toBeVisible();
  await expect(
    panel.getByRole("table", { name: "Queen model aliases" }).getByText("Unknown evidence"),
  ).toBeVisible();
  await expect(panel.getByRole("button", { name: /Import .* via/ })).toHaveCount(0);
  await expect(
    panel.getByRole("button", { name: "Discover registered engine models" }),
  ).toHaveCount(0);
  expect(calls.imports()).toBe(0);
  expect(calls.discoveries()).toBe(0);
});
