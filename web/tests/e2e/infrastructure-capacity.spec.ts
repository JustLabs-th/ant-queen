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
  const panel = page.getByRole("region", { name: "Capacity benchmark" });
  await panel.getByLabel("Benchmark replica").selectOption("gpu");
  await panel.getByLabel("Maximum concurrency").fill("2");
  page.once("dialog", (dialog) => dialog.accept());
  await panel.getByRole("button", { name: "Start capacity benchmark" }).click();
  await expect.poll(() => starts).toBe(1);
  await expect(panel.getByText("Capacity benchmark accepted.", { exact: false })).toBeVisible();
  await expect(panel.getByText("Passed", { exact: true })).toBeVisible();
  await expect(panel.getByRole("columnheader", { name: "Suggested max in-flight" })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Start capacity benchmark" })).toBeDisabled();
});
