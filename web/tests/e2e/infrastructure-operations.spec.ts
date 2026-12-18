import { expect, test } from "@playwright/test";

test("owner triages and acknowledges an incident without resolving it", async ({ page }) => {
  const id = "A".repeat(26);
  const now = new Date().toISOString();
  let acks = 0;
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
    else if (path === "operations") {
      result = {
        enabled: true,
        observed_at: now,
        last_sample_at: now,
        sampling_stale: false,
        active: 1,
        critical: 1,
        unacknowledged: acks ? 0 : 1,
        header_window_seconds: 300,
        header_sample_limit: 256,
        incidents: [
          {
            incident_id: id,
            series: { kind: "node", id: "spark" },
            severity: "critical",
            rule: "node_unavailable",
            state: "firing",
            message: "Node offline or stale",
            observation: "breaching",
            since: now,
            updated: now,
            evaluated_at: now,
            acknowledged_at: acks ? now : undefined,
            runbook: ["Check node reachability and SSH configuration."],
          },
        ],
        pools: [
          {
            pool: "coding",
            in_flight: 2,
            admitted: 5,
            rejected: 1,
            capacity_rejected: 1,
            successful_headers: 2,
            rate_limited: 0,
            client_errors: 0,
            server_errors: 1,
            other_headers: 0,
            transport_errors: 0,
            caller_ended: 0,
            latency_samples: 2,
            p50_header_ms: 120,
            p95_header_ms: null,
          },
        ],
      };
    } else if (path === "incidents/" + id + "/acknowledge") {
      expect(req.method()).toBe("POST");
      expect(req.postData()).toBeNull();
      acks++;
      result = { accepted: true };
    }
    await route.fulfill({ json: result });
  });
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Operations & maintenance", exact: true }).click();
  const ops = page.getByRole("region", { name: "Infrastructure operations" });
  await expect(ops.getByText("1 active incidents", { exact: true })).toBeVisible();
  await ops.getByLabel("Severity").selectOption("warning");
  await expect(ops.getByText("No matching incidents.")).toBeVisible();
  await ops.getByLabel("Severity").selectOption("critical");
  await ops.getByRole("button", { name: "Inspect spark: Node offline or stale" }).click();
  const details = ops.getByRole("region", { name: "Incident details" });
  await expect(details.getByText("Check node reachability and SSH configuration.")).toBeVisible();
  await details.getByRole("button", { name: "Acknowledge incident" }).click();
  await expect.poll(() => acks).toBe(1);
  await expect(ops.getByText("Acknowledged (active)", { exact: true })).toBeVisible();
  await expect(ops.getByText("1 active incidents", { exact: true })).toBeVisible();
  await expect(details.getByRole("button", { name: "Acknowledge incident" })).toHaveCount(0);
  await ops.getByLabel("Incident status").selectOption("unacknowledged");
  await expect(ops.getByText("No matching incidents.")).toBeVisible();
  await expect(ops.getByRole("columnheader", { name: "p95 headers (ms)" })).toBeVisible();
  await expect(ops.getByText("Unknown", { exact: true }).last()).toBeVisible();
});
