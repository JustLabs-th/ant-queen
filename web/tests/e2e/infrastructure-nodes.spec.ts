import { expect, test } from "@playwright/test";

test("node wizard requires independent fingerprint confirmation before saving", async ({
  page,
}) => {
  const fingerprint = "SHA256:fixture-fingerprint";
  let nodes: Record<string, unknown>[] = [];
  let verifiedTests = 0;
  let writes = 0;
  let telemetryFails = false;
  const sample = {
    id: "spark-lab",
    kind: "gb10",
    status: "online",
    observed_at: new Date().toISOString(),
    cpu_pct: 12,
    memory_total_mib: 131072,
    memory_used_mib: 4096,
    gpus: [{ name: "NVIDIA GB10" }],
  };
  await page.route("**/admin/api/me", (route) =>
    route.fulfill({ json: { id: "fixture-owner", role: "owner", auth_mode: "disabled" } }),
  );
  await page.route("**/admin/api/models", (route) =>
    route.fulfill({ json: { models: {}, providers: {} } }),
  );
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes") {
      if (telemetryFails) {
        await route.fulfill({ status: 503, body: "Collector temporarily unavailable" });
        return;
      }
      result = { enabled: true, nodes: nodes.length ? [sample] : [] };
    } else if (path === "node-registry") {
      result = { enabled: true, nodes };
    } else if (path === "engine-providers") {
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    } else if (path === "topology") {
      result = { enabled: true, min_ready_replicas: 1, nodes: [] };
    } else if (path === "analytics") {
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    } else if (path === "node-registry/test") {
      const draft = request.postDataJSON();
      const verified = draft.fingerprint === fingerprint;
      if (verified) verifiedTests++;
      result = verified
        ? { fingerprint, verified: true, kind: "gb10", sample }
        : { fingerprint, verified: false };
    } else if (path === "node-registry/spark-lab" && request.method() === "PUT") {
      const draft = request.postDataJSON();
      expect(draft.fingerprint).toBe(fingerprint);
      expect(draft.kind).toBe("gb10");
      expect(verifiedTests).toBe(1);
      writes++;
      result = { ...draft, revision: "0123456789abcdef0123456789abcdef", source: "registry" };
      nodes = [result as Record<string, unknown>];
    } else if (path === "node-registry/spark-lab" && request.method() === "DELETE") {
      expect(request.postDataJSON().revision).toBe("0123456789abcdef0123456789abcdef");
      nodes = [];
      result = { accepted: true };
    }
    await route.fulfill({ json: result });
  });

  await page.goto("/admin?view=infrastructure");
  await page.getByRole("link", { name: "Machines & engines", exact: true }).click();
  const panel = page.getByRole("region", { name: "Node management" });
  await panel.getByRole("button", { name: "Add node", exact: true }).click();
  await panel.getByLabel("Node ID").fill("spark-lab");
  await panel.getByLabel("IP address").fill("192.0.2.10");
  telemetryFails = true;
  // The dialog makes the page behind it inert, so trigger the refresh the way a poll would.
  await page.getByRole("button", { name: "Refresh", exact: true }).dispatchEvent("click");
  await expect(
    page.getByRole("alert").filter({ hasText: "Node telemetry unavailable" }),
  ).toBeVisible();
  await expect(panel.getByLabel("Node ID")).toHaveValue("spark-lab");
  await expect(panel.getByLabel("IP address")).toHaveValue("192.0.2.10");
  telemetryFails = false;
  await expect(panel.getByRole("button", { name: "Save node" })).toBeDisabled();
  await panel.getByRole("button", { name: "Discover host fingerprint" }).click();
  await expect(panel.getByText(fingerprint, { exact: true })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Test connection" })).toBeDisabled();
  await panel
    .getByLabel("Paste the independently verified SHA256 fingerprint")
    .fill("SHA256:wrong");
  await expect(panel.getByRole("button", { name: "Test connection" })).toBeDisabled();
  await panel.getByLabel("Paste the independently verified SHA256 fingerprint").fill(fingerprint);
  await panel.getByRole("button", { name: "Test connection" }).click();
  await expect(panel.getByText("Connection verified", { exact: false })).toBeVisible();
  await panel.getByRole("button", { name: "Save node" }).click();
  await expect(panel.getByRole("row").filter({ hasText: "spark-lab" })).toBeVisible();
  expect(writes).toBe(1);
  const row = panel.getByRole("row").filter({ hasText: "spark-lab" });
  await row.getByRole("button", { name: "Edit" }).click();
  await expect(panel.getByLabel("Node ID")).toHaveValue("spark-lab");
  await expect(panel.getByRole("button", { name: "Save node" })).toBeDisabled();
  await panel.getByRole("button", { name: "Cancel" }).click();
  await row.getByRole("button", { name: "Remove" }).click();
  await page
    .getByRole("dialog", { name: "Remove spark-lab?" })
    .getByRole("button", { name: "Remove" })
    .click();
  await expect(panel.getByRole("row").filter({ hasText: "spark-lab" })).toHaveCount(0);
});
