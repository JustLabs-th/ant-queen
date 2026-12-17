import { expect, test, type Page } from "@playwright/test";

async function mockPlanner(page: Page, available: boolean) {
  let calls = 0;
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
    else if (path === "placement-options") {
      expect(req.method()).toBe("GET");
      result = {
        models: {
          coder: {
            alias: "coder",
            model: "local-coder",
            context_window_tokens: 16384,
            max_input_tokens: 8192,
            max_output_tokens: 1024,
            quantization: "FP8",
          },
        },
        engines: [
          { name: "vllm" },
          { name: "tensorfold" },
          { name: "sglang" },
          { name: "llama.cpp" },
        ],
      };
    } else if (path === "placement-plan") {
      expect(req.method()).toBe("POST");
      const draft = req.postDataJSON();
      expect(draft).toMatchObject({
        alias: "coder",
        model: "",
        engine: "vllm",
        prompt_tokens: 8192,
        output_tokens: 1024,
        concurrency: 2,
        weights_mib: 4096,
        runtime_mib: 1024,
        reserve_percent: 15,
        kv_mode: "manual",
        kv_bytes_per_token: 131072,
        layers: 0,
      });
      calls++;
      const now = new Date().toISOString();
      const candidate = {
        node: "spark",
        device: "Unified memory",
        memory_kind: "unified_host",
        node_state: "available",
        telemetry_status: "online",
        observed_at: now,
        engine_evidence: "observed",
        memory_status: "fit",
        placement_status: "estimated_fit",
        budget_mib: 20000,
        remaining_mib: 12576,
        max_concurrency: 12,
        max_context_tokens: 59520,
      };
      result = {
        schema_version: 1,
        evaluated_at: now,
        inventory_observed_at: now,
        inventory_available: available,
        inventory_truncated: false,
        model: { alias: "coder", model: "local-coder" },
        draft,
        estimate: {
          context_tokens: 9216,
          kv_bytes_per_token: 131072,
          weights_mib: 4096,
          runtime_mib: 1024,
          kv_mib: 2304,
          required_mib: 7424,
        },
        workload_status: "within_declared_limits",
        candidates: available ? [candidate] : [],
        top: available ? candidate : undefined,
        warnings: ["Dry run only."],
      };
    } else if (req.method() !== "GET") throw new Error("Unexpected mutation: " + path);
    await route.fulfill({ json: result });
  });
  return () => calls;
}

for (const available of [true, false]) {
  test(
    "placement planner " +
      (available ? "estimates and exports" : "supports offline admin calculations"),
    async ({ page }) => {
      const calls = await mockPlanner(page, available);
      if (!available) {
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
      }
      await page.goto("/admin");
      await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
      await page.getByRole("link", { name: "Placement planner", exact: true }).click();
      const panel = page.getByRole("region", { name: "Model placement planner" });
      await panel.getByRole("button", { name: "Open placement planner" }).click();
      await panel
        .getByRole("combobox", { name: "Catalog alias", exact: true })
        .selectOption("coder");
      await expect(panel.getByText(/Quantization: FP8/)).toBeVisible();
      await panel
        .getByRole("combobox", { name: "Target engine", exact: true })
        .selectOption("vllm");
      await panel.getByLabel("Concurrent sequences", { exact: true }).fill("2");
      await panel.getByLabel("Resident weights (MiB)", { exact: true }).fill("4096");
      await panel.getByLabel("Runtime overhead (MiB)", { exact: true }).fill("1024");
      await panel
        .getByRole("combobox", { name: "KV calculation", exact: true })
        .selectOption("manual");
      await panel.getByLabel("KV bytes per token", { exact: true }).fill("131072");
      await panel.getByRole("button", { name: "Calculate placement plan" }).click();
      const report = panel.getByRole("region", { name: "Placement report" });
      await expect(report.getByText("7,424 MiB (7.25 GiB)", { exact: true })).toBeVisible();
      if (available) {
        await expect(report.getByRole("cell", { name: /Memory estimate fits/ })).toBeVisible();
        await expect(report.getByText(/Top memory-fit estimate/)).toBeVisible();
        const downloadPromise = page.waitForEvent("download");
        await report.getByRole("button", { name: "Export plan JSON" }).click();
        expect((await downloadPromise).suggestedFilename()).toBe("queen-placement-plan.json");
      } else {
        await expect(report.getByText(/Controller inventory unavailable/)).toBeVisible();
        await expect(report.getByText(/No top memory-fit candidate/)).toBeVisible();
      }
      await panel.getByLabel("Prompt tokens", { exact: true }).fill("4096");
      await expect(report).toHaveCount(0);
      expect(calls()).toBe(1);
    },
  );
}

for (const owner of [true, false]) {
  test(
    "deployment wizard " +
      (owner
        ? "reviews and registers only drained membership"
        : "admin previews without registration"),
    async ({ page }) => {
      await mockPlanner(page, true);
      const profile = {
        id: "spark-coder",
        node: "spark",
        pool: "coding",
        engine: "vllm",
        registered: false,
        can_start: true,
        can_stop: true,
        max_in_flight: 8,
      };
      await page.route("**/admin/api/infrastructure/deployment-profiles", async (route) =>
        route.fulfill({
          json: {
            enabled: true,
            profiles: [
              profile,
              { ...profile, id: "wrong-engine", engine: "sglang" },
              { ...profile, id: "other-node", node: "gpu" },
              { ...profile, id: "registered", registered: true },
            ],
          },
        }),
      );
      if (!owner)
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
      let previews = 0,
        registrations = 0;
      const now = Math.floor(Date.now() / 1000);
      const candidate = {
        node: "spark",
        device: "Unified memory",
        node_state: "available",
        memory_status: "fit",
        placement_status: "estimated_fit",
        engine_evidence: "observed",
        budget_mib: 20000,
        remaining_mib: 12576,
      };
      const result = {
        schema_version: 1,
        profile,
        model: { alias: "coder", model: "local-coder" },
        estimate: { required_mib: 7424, context_tokens: 9216 },
        candidate,
        workload_status: "within_declared_limits",
        eligible: true,
        reasons: [],
        warnings: ["Registration saves drained membership only."],
        reviewed_at: now,
        expires_at: now + 300,
        revision: "a".repeat(64),
        registered: false,
        state: "unregistered",
      };
      await page.route("**/admin/api/infrastructure/deployment-wizard/preview", async (route) => {
        expect(route.request().method()).toBe("POST");
        const draft = route.request().postDataJSON();
        expect(draft).toMatchObject({
          profile_id: "spark-coder",
          node: "spark",
          device: "Unified memory",
          placement: { alias: "coder", engine: "vllm", weights_mib: 4096 },
        });
        expect(draft.acknowledge).toBeUndefined();
        previews++;
        if (owner && previews === 1)
          await route.fulfill({
            json: {
              ...result,
              eligible: false,
              reasons: ["Fresh telemetry must show enough additional memory."],
              revision: undefined,
            },
          });
        else await route.fulfill({ json: result });
      });
      await page.route("**/admin/api/infrastructure/deployment-wizard/register", async (route) => {
        expect(owner).toBeTruthy();
        expect(route.request().method()).toBe("POST");
        expect(route.request().postDataJSON()).toMatchObject({
          profile_id: "spark-coder",
          node: "spark",
          device: "Unified memory",
          revision: "a".repeat(64),
          reviewed_at: now,
          acknowledge: true,
        });
        registrations++;
        await route.fulfill({ json: { ...result, registered: true, state: "drained" } });
      });
      await page.goto("/admin");
      await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
      await page.getByRole("link", { name: "Placement planner", exact: true }).click();
      const panel = page.getByRole("region", { name: "Model placement planner" });
      await panel.getByRole("button", { name: "Open placement planner" }).click();
      await panel
        .getByRole("combobox", { name: "Catalog alias", exact: true })
        .selectOption("coder");
      await panel
        .getByRole("combobox", { name: "Target engine", exact: true })
        .selectOption("vllm");
      await panel.getByLabel("Concurrent sequences", { exact: true }).fill("2");
      await panel.getByLabel("Resident weights (MiB)", { exact: true }).fill("4096");
      await panel.getByLabel("Runtime overhead (MiB)", { exact: true }).fill("1024");
      await panel
        .getByRole("combobox", { name: "KV calculation", exact: true })
        .selectOption("manual");
      await panel.getByLabel("KV bytes per token", { exact: true }).fill("131072");
      await panel.getByRole("button", { name: "Calculate placement plan" }).click();
      const wizard = panel.getByRole("region", { name: "Model deployment wizard" });
      await wizard.getByRole("button", { name: "Open deployment wizard" }).click();
      await wizard
        .getByRole("combobox", { name: "Placement candidate", exact: true })
        .selectOption("0");
      const profileSelect = wizard.getByRole("combobox", {
        name: "Deployment profile",
        exact: true,
      });
      await expect(profileSelect.getByRole("option")).toHaveCount(2);
      await profileSelect.selectOption("spark-coder");
      await wizard.getByRole("button", { name: "Preview deployment registration" }).click();
      if (owner) {
        await expect(wizard.getByText("Registration blocked", { exact: true })).toBeVisible();
        await expect(wizard.getByRole("button", { name: "Register as drained" })).toHaveCount(0);
        await wizard.getByRole("button", { name: "Preview deployment registration" }).click();
      }
      await expect(
        wizard.getByText("Review eligible for drained registration", { exact: true }),
      ).toBeVisible();
      if (owner) {
        const register = wizard.getByRole("button", { name: "Register as drained" });
        await expect(register).toBeDisabled();
        await wizard
          .getByRole("checkbox", { name: /I verified the operator-owned profile/ })
          .check();
        await register.click();
        await expect(wizard.getByText(/Profile spark-coder registered as drained/)).toBeVisible();
        expect(registrations).toBe(1);
      } else {
        await expect(
          wizard.getByText("Admin preview only. An Owner must confirm registration."),
        ).toBeVisible();
        await expect(wizard.getByRole("button", { name: "Register as drained" })).toHaveCount(0);
        expect(registrations).toBe(0);
      }
    },
  );
}
