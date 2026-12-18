import { expect, test } from "@playwright/test";

test("owner supervises drain then restart and waits for next replica confirmation", async ({
  page,
}) => {
  const id = "A".repeat(26);
  const now = new Date().toISOString();
  let state = "none";
  let drains = 0,
    restarts = 0;
  const plan = {
    replicas: ["r0", "r1"],
    window_minutes: 30,
    drain_timeout_seconds: 120,
    ready_timeout_seconds: 180,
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
    else if (path === "maintenance" && req.method() === "GET") {
      result = {
        enabled: true,
        locked: state === "awaiting_restart",
        min_ready_replicas: 1,
        candidates: ["r0", "r1"].map((replica) => ({
          replica,
          node: replica,
          pool: "coding",
          engine: "vllm",
          eligible: true,
          model_count: 1,
        })),
        runs:
          state === "none"
            ? []
            : [
                {
                  id,
                  plan,
                  state: state === "next" ? "awaiting_step" : state,
                  created_at: now,
                  expires_at: new Date(Date.now() + 1800000).toISOString(),
                  current: state === "next" ? 1 : 0,
                  cancel_requested: false,
                  steps: [
                    {
                      replica: "r0",
                      state:
                        state === "next"
                          ? "completed"
                          : state === "awaiting_restart"
                            ? "awaiting_restart"
                            : "pending",
                      model_count: 1,
                    },
                    { replica: "r1", state: "pending", model_count: 0 },
                  ],
                  message:
                    state === "next"
                      ? "replica resumed; confirm next drain"
                      : state === "awaiting_restart"
                        ? "drained with fresh idle observation"
                        : "preflight passed; confirm first drain",
                },
              ],
      };
    } else if (path === "maintenance" && req.method() === "POST") {
      expect(req.postDataJSON()).toEqual(plan);
      state = "awaiting_step";
      result = { id, state };
    } else if (path === "maintenance/" + id + "/steps/r0/drain") {
      expect(req.method()).toBe("POST");
      expect(req.postData()).toBeNull();
      drains++;
      state = "awaiting_restart";
      result = { accepted: true };
    } else if (path === "maintenance/" + id + "/steps/r0/restart") {
      expect(req.method()).toBe("POST");
      expect(req.postData()).toBeNull();
      restarts++;
      state = "next";
      result = { accepted: true };
    } else if (path === "maintenance/" + id + "/cancel") {
      state = "cancelled";
      result = { accepted: true };
    }
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Operations & maintenance", exact: true }).click();
  await page.getByRole("tab", { name: "Maintenance" }).click();
  const panel = page.getByRole("region", { name: "Maintenance and recovery" });
  await panel.getByLabel("Select r0").check();
  await panel.getByLabel("Select r1").check();
  await panel.getByRole("button", { name: "Create maintenance window" }).click();
  await expect(panel.getByRole("button", { name: "Confirm drain r0" })).toBeVisible();
  expect(drains).toBe(0);
  expect(restarts).toBe(0);
  await panel.getByRole("button", { name: "Confirm drain r0" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Drain replica" }).click();
  await expect(panel.getByRole("button", { name: "Confirm restart r0" })).toBeVisible();
  expect(drains).toBe(1);
  expect(restarts).toBe(0);
  await panel.getByRole("button", { name: "Confirm restart r0" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Restart replica" }).click();
  await expect(panel.getByRole("button", { name: "Confirm drain r1" })).toBeVisible();
  expect(restarts).toBe(1);
  await panel.getByRole("button", { name: "Cancel window" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Cancel maintenance" }).click();
  await expect(panel.getByText("Cancellation accepted.", { exact: false })).toBeVisible();
  await expect(panel.getByText("cancelled · r0, r1", { exact: false })).toBeVisible();
});
