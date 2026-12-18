import { expect, test } from "@playwright/test";

test("owner runs bounded capacity benchmark and sees advisory result", async ({ page }) => {
  let starts = 0;
  const plan = {
    max_concurrency: 2,
    prompt_bytes: 1024,
    output_tokens: 64,
    first_output_target_ms: 5000,
    latency_target_ms: 30000,
  };
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "routing") result = { editable: false, pools: [] };
    else if (path === "capacity-benchmarks") {
      result = {
        enabled: true,
        running: false,
        cooldown_seconds: starts ? 60 : 0,
        targets: [
          {
            replica: "gpu",
            node: "spark",
            pool: "coding",
            engine: "vllm",
            model: "qwen",
            max_concurrency: 4,
            max_prompt_bytes: 4096,
            max_output_tokens: 128,
            available_slots: 4,
            ready: true,
          },
        ],
        profiles: [
          { id: "interactive", label: "Interactive", plan: { ...plan, max_concurrency: 1 } },
          {
            id: "generation",
            label: "Generation",
            plan: {
              ...plan,
              max_concurrency: 1,
              prompt_bytes: 4096,
              output_tokens: 256,
              first_output_target_ms: 10000,
              latency_target_ms: 60000,
            },
          },
        ],
        performance: starts
          ? [
              {
                profile: "interactive",
                run_id: "run",
                replica: "gpu",
                node: "spark",
                engine: "vllm",
                pool: "coding",
                model: "qwen",
                finished_at: new Date().toISOString(),
                highest_passing: 2,
                suggested_concurrency: 1,
                samples: 2,
                p50_first_output_ms: 100,
                p95_first_output_ms: 200,
                p95_latency_ms: 1200,
                output_tokens_per_second: 64,
                prompt_tokens_min: 200,
                prompt_tokens_max: 201,
                output_tokens_min: 64,
                output_tokens_max: 64,
                scheduler_envelope: "fits_declared_envelope",
                scheduler_class: "interactive",
              },
            ]
          : [],
        comparisons: [],
        runs: starts
          ? [
              {
                id: "run",
                replica: "gpu",
                model: "qwen",
                state: "completed",
                plan,
                started_at: new Date().toISOString(),
                stages: [
                  {
                    concurrency: 2,
                    waves: 2,
                    succeeded: 4,
                    samples: [{}, {}, {}, {}],
                    prompt_tokens_min: 200,
                    prompt_tokens_max: 201,
                    worst_first_output_ms: 200,
                    worst_latency_ms: 1200,
                    aggregate_tokens_per_second: 100,
                    passed: true,
                  },
                ],
              },
            ]
          : [],
        recommendations: starts
          ? [
              {
                run_id: "run",
                replica: "gpu",
                pool: "coding",
                model: "qwen",
                highest_passing: 2,
                suggested_max_in_flight: 1,
                measured_tokens_per_second: 64,
                suggested_weight: null,
                comparable_replicas: 1,
              },
            ]
          : [],
      };
    } else if (path === "capacity-benchmarks/gpu") {
      expect(req.method()).toBe("POST");
      expect(req.postDataJSON()).toEqual(plan);
      starts++;
      result = { accepted: true };
      await route.fulfill({ status: 202, json: result });
      return;
    }
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  const capacityMenu = page
    .getByRole("list", { name: "Infrastructure sections" })
    .getByRole("link", { name: "Scaling & capacity", exact: true });
  await capacityMenu.click();
  await expect(capacityMenu).toHaveAttribute("aria-current", "page");
  await expect(page).toHaveURL(/section=autoscaling/);
  await expect(page.getByRole("region", { name: "Fleet summary" })).toHaveCount(0);
  await page.getByRole("tab", { name: "Capacity tests" }).click();
  const panel = page.getByRole("region", { name: "Capacity benchmark" });
  await panel.getByLabel("Benchmark replica").selectOption("gpu");
  await panel.getByLabel("Workload profile", { exact: true }).selectOption("generation");
  await expect(panel.getByLabel("Output token limit")).toHaveValue("256");
  await expect(panel.getByRole("button", { name: "Start capacity benchmark" })).toBeDisabled();
  await panel.getByLabel("Workload profile", { exact: true }).selectOption("interactive");
  await panel.getByLabel("Maximum concurrency").fill("2");
  await panel.getByRole("button", { name: "Start capacity benchmark" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Start benchmark" }).click();
  await expect.poll(() => starts).toBe(1);
  await expect(panel.getByText("Capacity benchmark accepted.", { exact: false })).toBeVisible();
  await expect(panel.getByText("Passed", { exact: true })).toBeVisible();
  await expect(panel.getByRole("columnheader", { name: "Suggested max in-flight" })).toBeVisible();
  const performance = panel.getByRole("region", { name: "Performance optimization" });
  await expect(performance.getByText("Fits declared envelope · interactive")).toBeVisible();
  await performance.getByLabel("Compare workload profile").selectOption("generation");
  await expect(performance.getByText("No current passing profile measurements.")).toBeVisible();
  await performance.getByLabel("Compare workload profile").selectOption("interactive");
  await expect(performance.getByText("Fits declared envelope · interactive")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Start capacity benchmark" })).toBeDisabled();
});
