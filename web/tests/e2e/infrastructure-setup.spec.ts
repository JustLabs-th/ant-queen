import { expect, test } from "@playwright/test";

test("managed setup explicitly registers, resumes, previews and creates only a pool provider", async ({
  page,
}) => {
  let registered = false;
  let ready = false;
  let active = false;
  let previewed = false;
  const writes: string[] = [];
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (req.method() !== "GET") writes.push(path);
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles")
      result = {
        enabled: true,
        profiles: [
          {
            id: "spark",
            node: "dgx",
            pool: "coding",
            engine: "vllm",
            origin: "http://192.0.2.10:8000",
            registered,
          },
        ],
      };
    else if (path === "deployment-profiles/spark") {
      expect(req.method()).toBe("PUT");
      expect(req.postData()).toBeNull();
      registered = true;
      result = {};
    } else if (path === "replicas")
      result = registered
        ? [
            {
              id: "spark",
              node: "dgx",
              pool: "coding",
              state: active ? "active" : "drained",
              ready,
              models: ready ? ["qwen/coder"] : [],
              observed_at: new Date().toISOString(),
              managed_profile: true,
              can_start: true,
              can_stop: true,
              in_flight: 0,
            },
          ]
        : [];
    else if (path === "replicas/spark/resume") {
      expect(req.method()).toBe("POST");
      expect(ready).toBe(true);
      active = true;
      result = {};
    } else if (path === "routing")
      result = {
        editable: true,
        pools: [
          {
            pool: "coding",
            policy: {
              strategy: "adaptive",
              max_in_flight: 4,
              max_waiting_requests: 0,
              max_kv_cache_ratio: 0,
            },
            revision: "a".repeat(64),
            models: ["qwen/coder"],
            registered: 1,
            available: active ? 1 : 0,
            in_flight: 0,
          },
        ],
      };
    else if (path === "routing/coding/preview") {
      expect(req.method()).toBe("GET");
      expect(url.searchParams.get("model")).toBe("qwen/coder");
      expect(active).toBe(true);
      previewed = true;
      result = {
        pool: "coding",
        model: "qwen/coder",
        selected: "spark",
        signals: [],
        candidates: [],
        observed_at: new Date().toISOString(),
      };
    } else if (path === "pool-providers/coding-pool") {
      expect(req.postDataJSON()).toEqual({ pool: "coding" });
      expect(req.method()).toBe("PUT");
      expect(previewed).toBe(true);
      result = { name: "coding-pool", pool: "coding" };
    } else if (req.method() !== "GET") {
      throw new Error("Unexpected wizard write: " + path);
    }
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("button", { name: "Start guided setup" }).click();
  const setup = page.getByRole("region", { name: "Infrastructure setup wizard" });
  await setup.getByRole("radio", { name: /Managed pool/ }).check();
  await setup.getByRole("button", { name: "Start setup" }).click();
  await setup.getByLabel("Deployment profile").selectOption("spark");
  await setup.getByRole("button", { name: "Register drained replica" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Register replica" }).click();
  await expect(setup.getByRole("button", { name: "Resume ready replica" })).toBeDisabled();
  await expect(setup.getByRole("button", { name: "Continue to routing" })).toBeDisabled();
  ready = true;
  await expect(setup.getByText("Discovered model IDs: qwen/coder")).toBeVisible();
  await setup.getByRole("button", { name: "Resume ready replica" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Resume replica" }).click();
  await setup.getByRole("button", { name: "Continue to routing" }).click();
  await expect(setup.getByLabel("Routing pool")).toHaveValue("coding");
  await expect(setup.getByLabel("Routing pool")).toBeDisabled();
  await setup.getByRole("button", { name: "Preview routing" }).click();
  await setup.getByRole("button", { name: "Use this routing preview" }).click();
  await setup.getByLabel("Pool provider name").fill("coding-pool");
  await setup.getByRole("button", { name: "Save pool provider" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Create provider" }).click();
  await expect(setup.getByRole("heading", { name: "Managed pool provider created" })).toBeVisible();
  await expect(setup.getByText(/No alias was overwritten or automatically created/)).toBeVisible();
  expect(writes).toEqual([
    "deployment-profiles/spark",
    "replicas/spark/resume",
    "pool-providers/coding-pool",
  ]);
});

test("setup wizard is not offered to read-only infrastructure admins", async ({ page }) => {
  await page.route("**/admin/api/me", async (route) =>
    route.fulfill({
      json: {
        id: "fixture-admin",
        email: "admin@example.test",
        role: "admin",
        auth_mode: "disabled",
        can_read_payload: false,
      },
    }),
  );
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    expect(route.request().method()).toBe("GET");
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await expect(page.getByRole("region", { name: "Fleet summary" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Start guided setup" })).toHaveCount(0);
});
