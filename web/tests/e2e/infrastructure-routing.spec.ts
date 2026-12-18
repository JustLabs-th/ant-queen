import { expect, test } from "@playwright/test";

test("edit routing policy and preview exact model without inference", async ({ page }) => {
  let policy = {
    strategy: "weighted_least_inflight",
    max_in_flight: 0,
    max_waiting_requests: 0,
    max_kv_cache_ratio: 0,
  };
  let revision = "a".repeat(64);
  let saves = 0;
  let previews = 0;
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "routing")
      result = {
        editable: true,
        pools: [
          {
            pool: "coding",
            policy,
            revision,
            models: ["qwen/coder"],
            registered: 2,
            available: 2,
            in_flight: 1,
            admitted: 9,
            rejected: 0,
            capacity_rejected: 0,
          },
        ],
      };
    else if (path === "routing/coding") {
      expect(req.method()).toBe("PUT");
      const d = req.postDataJSON();
      expect(d.revision).toBe(revision);
      expect(d.policy).toEqual({
        strategy: "cache_aware",
        max_in_flight: 8,
        max_waiting_requests: 4,
        max_kv_cache_ratio: 0.9,
      });
      policy = d.policy;
      revision = "b".repeat(64);
      saves++;
      result = { accepted: true };
    } else if (path === "routing/coding/preview") {
      expect(req.method()).toBe("GET");
      expect(url.searchParams.get("model")).toBe("qwen/coder");
      expect(url.searchParams.get("stream")).toBe("true");
      previews++;
      result = {
        pool: "coding",
        model: "qwen/coder",
        stream: true,
        strategy: "cache_aware",
        selected: "gpu-2",
        signals: ["weighted_in_flight", "engine_queue"],
        candidates: [
          {
            id: "gpu-1",
            node: "spark",
            eligible: false,
            reason: "queue_limit",
            score: null,
            in_flight: 1,
            weight: 1,
            max_in_flight: 4,
            running_requests: 1,
            waiting_requests: 4,
            kv_cache_ratio: 0.8,
            memory_pressure: 0.7,
            memory_kind: "unified_host",
            header_latency_ms: null,
            latency_samples: 0,
            admissions: 9,
          },
          {
            id: "gpu-2",
            node: "rtx",
            eligible: true,
            score: 0.2,
            in_flight: 0,
            weight: 2,
            max_in_flight: 8,
            running_requests: 0,
            waiting_requests: 0,
            kv_cache_ratio: 0.3,
            prefix_cache_hit_ratio: 0.75,
            prefix_cache_queried_tokens: 256,
            memory_pressure: 0.4,
            memory_kind: "peak_gpu",
            header_latency_ms: null,
            latency_samples: 0,
            admissions: 0,
          },
        ],
        pool_in_flight: 1,
        pool_max_in_flight: 8,
        capacity_blocked: false,
        observed_at: new Date().toISOString(),
      };
    }
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Replicas & routing", exact: true }).click();
  await page.getByRole("tab", { name: "Routing" }).click();
  const panel = page.getByRole("region", { name: "Routing and capacity" });
  await panel.getByRole("button", { name: "Edit routing policy" }).click();
  await panel.getByLabel("Strategy").selectOption("cache_aware");
  await panel.getByLabel("Max pool in-flight").fill("8");
  await panel.getByLabel("Max engine waiting requests").fill("4");
  await panel.getByLabel("Max KV cache percent").fill("90");
  await panel.getByRole("button", { name: "Save routing policy" }).click();
  await expect.poll(() => saves).toBe(1);
  await expect(panel.getByText("Routing policy saved.", { exact: false })).toBeVisible();
  await expect(panel.getByText("Cache-aware adaptive", { exact: false })).toBeVisible();
  await panel.getByRole("button", { name: "Preview routing" }).click();
  await expect.poll(() => previews).toBe(1);
  await expect(panel.getByText("Would select: gpu-2", { exact: false })).toBeVisible();
  await expect(panel.getByText("Queue limit reached", { exact: true })).toBeVisible();
  await expect(panel.getByText("Prefix hit: 75%")).toBeVisible();
  await expect(panel.getByText("Queried tokens: 256")).toBeVisible();
});
