import { expect, test } from "@playwright/test";

test("autoscaling requires explicit Owner acknowledgement", async ({ page }) => {
  let started = false;
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "autoscaling" || path === "autoscaling/coding/start") {
      if (req.method() === "POST") {
        expect(req.postDataJSON().acknowledge).toBe(true);
        started = true;
      }
      result = {
        pools: [
          {
            pool: "coding",
            replicas: 2,
            active: 1,
            run: started
              ? {
                  id: "A".repeat(26),
                  state: "running",
                  message: "Collecting fresh capacity samples",
                  active: 1,
                  capacity: 4,
                  in_flight: 0,
                  waiting: 0,
                  utilization_percent: 0,
                  expires_at: new Date().toISOString(),
                  events: [],
                }
              : undefined,
          },
        ],
      };
    } else if (req.method() !== "GET") throw new Error("Unexpected mutation " + path);
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  const panel = page.getByRole("region", { name: "Auto scaling and capacity" });
  await panel.getByRole("combobox", { name: "Scaling pool" }).selectOption("coding");
  const enable = panel.getByRole("button", { name: "Enable autoscaling" });
  await expect(enable).toBeDisabled();
  await panel.getByRole("checkbox", { name: /I authorize/ }).check();
  await enable.click();
  await expect(panel.getByRole("heading", { name: "Scaling window: running" })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Stop autoscaling" })).toBeDisabled();
  expect(started).toBe(true);
});
