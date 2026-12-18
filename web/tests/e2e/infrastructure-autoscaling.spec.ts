import { expect, test } from "@playwright/test";

for (const owner of [true, false]) {
  test(
    "autoscaling " + (owner ? "requires explicit Owner acknowledgement" : "is read-only for Admin"),
    async ({ page }) => {
      let started = !owner;
      let stopped = false;
      const actions: string[] = [];
      await page.route("**/admin/api/infrastructure/**", async (route) => {
        const req = route.request();
        const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
        let result: unknown = [];
        if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
        else if (path === "engine-providers")
          result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
        else if (path === "analytics")
          result = { enabled: false, series: [], alerts: [], benchmarks: [] };
        else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
        else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
        else if (
          path === "autoscaling" ||
          path === "autoscaling/coding/start" ||
          path === "autoscaling/coding/stop"
        ) {
          if (req.method() === "POST") {
            expect(req.postDataJSON().acknowledge).toBe(true);
            expect(owner).toBe(true);
            actions.push(path);
            if (path.endsWith("/stop")) {
              expect(req.postDataJSON().run_id).toBe("A".repeat(26));
              stopped = true;
            } else started = true;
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
                      state: stopped ? "stopped" : "running",
                      message: "Collecting fresh capacity samples",
                      active: 1,
                      capacity: 4,
                      in_flight: 0,
                      waiting: 0,
                      utilization_percent: 0,
                      expires_at: new Date().toISOString(),
                      events: [],
                      qualification: {
                        replica: "standby",
                        state: stopped ? "cancelled" : "checking",
                        requested_at: new Date().toISOString(),
                      },
                    }
                  : undefined,
              },
            ],
          };
        } else if (req.method() !== "GET") throw new Error("Unexpected mutation " + path);
        await route.fulfill({ json: result });
      });
      if (!owner)
        await page.route("**/admin/api/me", (route) =>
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
      await page.getByRole("link", { name: "Scaling & capacity", exact: true }).click();
      const panel = page.getByRole("region", { name: "Auto scaling and capacity" });
      await panel.getByRole("button", { name: "Open autoscaling" }).click();
      await panel
        .getByRole("combobox", { name: "Scaling pool", exact: true })
        .selectOption("coding");
      const enable = panel.getByRole("button", { name: "Enable autoscaling" });
      if (!owner) {
        await expect(panel.getByText(/Admin observation only/)).toBeVisible();
        await expect(enable).toHaveCount(0);
        await expect(panel.getByText("standby: checking")).toBeVisible();
        expect(actions).toHaveLength(0);
        return;
      }
      await expect(enable).toBeDisabled();
      await panel.getByRole("checkbox", { name: /I authorize/ }).check();
      await enable.click();
      await expect(panel.getByRole("heading", { name: "Scaling window: running" })).toBeVisible();
      await expect(panel.getByRole("button", { name: "Stop autoscaling" })).toBeDisabled();
      expect(started).toBe(true);
      await expect(panel.getByText("standby: checking")).toBeVisible();
      await expect(panel.getByText(/Replica remains drained/)).toBeVisible();
      await panel.getByRole("checkbox", { name: /I authorize/ }).check();
      await panel.getByRole("button", { name: "Stop autoscaling" }).click();
      await expect(panel.getByRole("heading", { name: "Scaling window: stopped" })).toBeVisible();
      await expect(panel.getByText("standby: cancelled")).toBeVisible();
      expect(actions).toEqual(["autoscaling/coding/start", "autoscaling/coding/stop"]);
    },
  );
}
