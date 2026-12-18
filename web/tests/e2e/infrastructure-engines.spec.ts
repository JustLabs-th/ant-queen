import { expect, test } from "@playwright/test";

test.beforeEach(async ({ page }) => {
  await page.route("**/admin/api/me", (route) =>
    route.fulfill({ json: { id: "fixture-owner", role: "owner", auth_mode: "disabled" } }),
  );
});

for (const wizard of [false, true]) {
  test(
    wizard
      ? "setup wizard verifies a node, engine and model alias"
      : "register engine and create alias from freshly discovered model",
    async ({ page }) => {
      const obs = {
        ready: true,
        engine: "vllm",
        models: ["qwen/coder"],
        capabilities: { health: true, discovery: true, metrics: true, idle_metrics: true },
        metrics: { running_requests: 0, waiting_requests: 0, kv_cache_ratio: 0.1 },
        observed_at: new Date().toISOString(),
      };
      let engines: Record<string, unknown>[] = [];
      let models: Record<string, unknown> = {};
      let providers: Record<string, unknown> = {};
      const engineKey = wizard ? "fixture-key" : "none";
      let malformedProbe = !wizard;
      let verified = false;
      let discoveryCalls = 0;
      let nodeSaved = !wizard;
      const fingerprint = "SHA256:fixture-wizard";
      const gpuSample = {
        id: "gpu",
        kind: "nvidia",
        status: "online",
        observed_at: new Date().toISOString(),
        cpu_pct: 5,
        memory_total_mib: 32768,
        memory_used_mib: 2048,
        gpus: [{ name: "GPU" }],
      };
      const gpuRecord = {
        id: "gpu",
        host: "192.0.2.20",
        port: 22,
        user: "queen-infra",
        kind: "nvidia",
        cluster: "",
        fingerprint,
        revision: "a".repeat(64),
        source: "registry",
      };
      await page.route("**/admin/api/infrastructure/**", async (route) => {
        const req = route.request();
        const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
        let result: unknown = [];
        if (path === "nodes") result = { enabled: true, nodes: nodeSaved ? [gpuSample] : [] };
        else if (path === "node-registry")
          result = { enabled: true, nodes: nodeSaved ? [gpuRecord] : [] };
        else if (path === "node-registry/test") {
          const d = req.postDataJSON();
          result =
            d.fingerprint === fingerprint
              ? {
                  fingerprint,
                  verified: true,
                  kind: "nvidia",
                  sample: { id: "gpu", gpus: [{ name: "GPU" }], memory_total_mib: 32768 },
                }
              : { fingerprint, verified: false };
        } else if (path === "node-registry/gpu") {
          expect(req.method()).toBe("PUT");
          expect(req.postDataJSON().fingerprint).toBe(fingerprint);
          nodeSaved = true;
          result = { ...req.postDataJSON(), source: "registry", revision: "a".repeat(64) };
        } else if (path === "topology")
          result = { enabled: false, min_ready_replicas: 1, nodes: [] };
        else if (path === "analytics")
          result = { enabled: false, series: [], alerts: [], benchmarks: [] };
        else if (path === "engine-providers")
          result = {
            engines,
            nodes: nodeSaved ? [{ id: "gpu", host: "192.0.2.20", kind: "nvidia" }] : [],
            kinds: [{ name: "vllm", protocol: "openai", metric_contract: true }],
            inventory_available: true,
          };
        else if (path === "engine-providers/test") {
          expect(req.postDataJSON().api_key).toBe(engineKey);
          verified = !malformedProbe;
          result = malformedProbe ? null : obs;
          malformedProbe = false;
        } else if (path === "engine-providers/local-coding") {
          expect(verified).toBe(true);
          const d = req.postDataJSON();
          expect(d.node).toBe("gpu");
          expect(d.api_key).toBe(engineKey);
          engines = [
            {
              name: d.name,
              node: d.node,
              engine: d.engine,
              base_url: "http://192.0.2.20:8000/v1",
              configured: true,
              node_current: true,
              shadowed: false,
              updated_at: obs.observed_at,
            },
          ];
          providers = {
            "local-coding": {
              type: "openai",
              base_url: "http://192.0.2.20:8000/v1",
              configured: true,
              source: "ui",
            },
          };
          result = obs;
        } else if (path === "engine-providers/local-coding/discover") {
          expect(req.method()).toBe("POST");
          discoveryCalls++;
          result = obs;
        } else if (path === "engine-providers/local-coding/aliases") {
          const d = req.postDataJSON();
          expect(d.model.model).toBe("qwen/coder");
          expect(d.model.max_input_tokens).toBe(4096);
          models = { [d.alias]: d.model };
          result = d.model;
        }
        await route.fulfill({ json: result });
      });
      await page.route("**/admin/api/models", async (route) =>
        route.fulfill({ json: { models, providers } }),
      );
      await page.goto("/admin?view=infrastructure");
      if (wizard) {
        await page.getByRole("button", { name: "Start guided setup" }).click();
        const setup = page.getByRole("region", { name: "Infrastructure setup wizard" });
        await setup.getByRole("button", { name: "Start setup" }).click();
        await setup.getByRole("button", { name: "Add node", exact: true }).click();
        await setup.getByLabel("Node ID").fill("gpu");
        await setup.getByLabel("IP address").fill("192.0.2.20");
        await setup.getByRole("button", { name: "Discover host fingerprint" }).click();
        await expect(setup.getByText(fingerprint, { exact: true })).toBeVisible();
        await expect(setup.getByRole("button", { name: "Save node" })).toBeDisabled();
        await setup
          .getByLabel("Paste the independently verified SHA256 fingerprint")
          .fill(fingerprint);
        await setup.getByRole("button", { name: "Test connection" }).click();
        await setup.getByRole("button", { name: "Save node" }).click();
        await expect(setup.getByText("Selected node:", { exact: false })).toBeVisible();
      } else {
        await page.getByRole("link", { name: "Machines & engines", exact: true }).click();
        await page.getByRole("link", { name: "gpu, open machine" }).click();
      }
      const panel = page.getByRole("region", { name: "Engine and model management" });
      await panel.getByRole("button", { name: "Add engine", exact: true }).click();
      await panel.getByLabel("Provider name").fill("local-coding");
      // Both entry points start from a machine, so the node is fixed.
      await expect(panel.getByLabel("Compute node")).toHaveValue("gpu");
      await expect(panel.getByLabel("Compute node")).toBeDisabled();
      await panel.getByLabel("Engine API key").fill(engineKey);
      await expect(
        panel.getByRole("button", { name: "Register engine", exact: true }),
      ).toBeDisabled();
      await panel.getByRole("button", { name: "Test engine connection" }).click();
      if (!wizard) {
        await expect(
          panel.getByRole("alert").filter({ hasText: "Invalid engine observation response" }),
        ).toBeVisible();
        await expect(
          panel.getByRole("button", { name: "Register engine", exact: true }),
        ).toBeDisabled();
        await panel.getByRole("button", { name: "Test engine connection" }).click();
      }
      await expect(panel.getByText("Connection ready", { exact: true })).toBeVisible();
      if (wizard) {
        await panel.getByLabel("Engine port").fill("8001");
        await expect(
          panel.getByRole("button", { name: "Register engine", exact: true }),
        ).toBeDisabled();
        await panel.getByLabel("Engine port").fill("8000");
        await panel.getByRole("button", { name: "Test engine connection" }).click();
        await expect(panel.getByText("Connection ready", { exact: true })).toBeVisible();
      }
      await panel.getByRole("button", { name: "Register engine", exact: true }).click();
      const card = panel.getByRole("article", { name: "local-coding" });
      await expect(card.getByRole("heading", { name: "local-coding" })).toBeVisible();
      await expect(card.getByText("vllm", { exact: true })).toBeVisible();
      if (!wizard) {
        await panel.getByRole("button", { name: "Remove engine", exact: true }).click();
        await page
          .getByRole("dialog", { name: "Remove provider local-coding?" })
          .getByRole("button", { name: "Cancel" })
          .click();
        await panel.getByRole("button", { name: "Discover models" }).click();
        await expect.poll(() => discoveryCalls).toBe(1);
      }
      await panel.getByRole("button", { name: "Create alias for qwen/coder" }).click();
      await panel.getByLabel("Alias", { exact: true }).fill("coding-local");
      await panel.getByLabel("Max input tokens").fill("4096");
      await panel.getByLabel("Max output tokens").fill("512");
      await panel.getByLabel("Input USD per million tokens").fill("0");
      await panel.getByLabel("Output USD per million tokens").fill("0");
      await panel.getByRole("button", { name: "Create alias", exact: true }).click();
      if (wizard) {
        const setup = page.getByRole("region", { name: "Infrastructure setup wizard" });
        await expect(
          setup.getByRole("heading", { name: "Direct provider and alias ready in catalog" }),
        ).toBeVisible();
        await expect(setup.getByText(/Queen alias: coding-local/)).toBeVisible();
        await page.getByRole("button", { name: "Close wizard" }).click();
        await page.getByRole("link", { name: "Machines & engines", exact: true }).click();
        await page.getByRole("link", { name: "gpu, open machine" }).click();
      }
      await expect(card.getByText("coding-local → qwen/coder")).toBeVisible();
      await expect(panel.getByRole("button", { name: "Remove engine" })).toBeDisabled();
    },
  );
}

test("registered engines remain visible while collector is unavailable", async ({ page }) => {
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    if (path === "nodes") {
      await route.fulfill({ json: { enabled: false, nodes: [] } });
    } else if (path === "engine-providers") {
      await route.fulfill({
        json: {
          engines: [
            {
              name: "local-coding",
              node: "gpu",
              engine: "vllm",
              base_url: "http://192.0.2.20:8000/v1",
              configured: true,
              node_current: false,
              shadowed: false,
              updated_at: new Date().toISOString(),
            },
          ],
          nodes: [],
          kinds: [],
          inventory_available: false,
        },
      });
    } else await route.fulfill({ json: {} });
  });
  await page.route("**/admin/api/models", async (route) =>
    route.fulfill({
      json: {
        models: { "coding-local": { provider: "local-coding", model: "qwen/coder" } },
        providers: {},
      },
    }),
  );
  await page.goto("/admin?view=infrastructure");
  await page.getByRole("link", { name: "Machines & engines", exact: true }).click();
  // The engine is on a machine Queen no longer monitors; its card still opens.
  await page.getByRole("link", { name: "gpu, open machine" }).click();
  const panel = page.getByRole("region", { name: "Engine and model management" });
  const card = panel.getByRole("article", { name: "local-coding" });
  await expect(card.getByRole("heading", { name: "local-coding" })).toBeVisible();
  await expect(card.getByText("vllm", { exact: true })).toBeVisible();
  await expect(card.getByText("coding-local → qwen/coder")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Discover models" })).toBeDisabled();
  await expect(panel.getByRole("button", { name: "Remove engine" })).toBeDisabled();
  await expect(panel.getByRole("button", { name: "Add engine" })).toHaveCount(0);
});
