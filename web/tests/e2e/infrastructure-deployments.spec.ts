import { expect, test } from "@playwright/test";

test("register a deployment profile, restart safely and create its pool provider", async ({
  page,
}) => {
  let registered = false;
  let restarted = false;
  let poolCreated = false;
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "deployment-profiles")
      result = {
        enabled: true,
        profiles: [
          {
            id: "coding-gpu",
            node: "gpu",
            pool: "coding",
            engine: "vllm",
            origin: "http://192.0.2.20:8000",
            registered,
            can_start: true,
            can_stop: true,
            weight: 1,
            max_in_flight: 4,
            state: registered ? "drained" : "unregistered",
            can_remove: registered,
          },
        ],
      };
    else if (path === "deployment-profiles/coding-gpu") {
      expect(request.method()).toBe("PUT");
      expect(request.postData()).toBeNull();
      registered = true;
      result = { accepted: true };
    } else if (path === "replicas")
      result = registered
        ? [
            {
              id: "coding-gpu",
              node: "gpu",
              pool: "coding",
              engine: "vllm",
              state: "drained",
              ready: true,
              models: ["qwen/coder"],
              in_flight: 0,
              managed_profile: true,
              can_start: true,
              can_stop: true,
              can_restart: true,
              observed_at: new Date().toISOString(),
              capabilities: { health: true, discovery: true, metrics: true, idle_metrics: true },
            },
          ]
        : [];
    else if (path === "replicas/coding-gpu/restart") {
      expect(request.method()).toBe("POST");
      restarted = true;
      result = { accepted: true };
    } else if (path === "pool-providers/coding-pool") {
      expect(request.method()).toBe("PUT");
      expect(request.postDataJSON()).toEqual({ pool: "coding" });
      poolCreated = true;
      result = { name: "coding-pool", pool: "coding" };
    }
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Replicas & routing", exact: true }).click();
  const panel = page.getByRole("region", { name: "Model replicas" });
  await panel.getByRole("button", { name: "Register replica", exact: true }).click();
  const register = page.getByRole("dialog", { name: "Register coding-gpu?" });
  await register.getByRole("button", { name: "Cancel" }).click();
  expect(registered).toBe(false);
  await panel.getByRole("button", { name: "Register replica", exact: true }).click();
  await register.getByRole("button", { name: "Register", exact: true }).click();
  await expect(panel.getByRole("heading", { name: "coding-gpu · coding" })).toBeVisible();
  await panel.getByRole("button", { name: "Restart", exact: true }).click();
  await page
    .getByRole("dialog", { name: "Restart coding-gpu?" })
    .getByRole("button", { name: "Restart", exact: true })
    .click();
  await expect.poll(() => restarted).toBe(true);
  await panel.getByRole("button", { name: "Create pool provider", exact: true }).click();
  await panel.getByLabel("Pool provider name").fill("coding-pool");
  await expect(panel.getByText("Discovered model IDs: qwen/coder")).toBeVisible();
  await panel.getByRole("button", { name: "Save pool provider", exact: true }).click();
  await expect.poll(() => poolCreated).toBe(true);
  await expect(panel.getByText(/Pool provider coding-pool created/)).toBeVisible();
});
