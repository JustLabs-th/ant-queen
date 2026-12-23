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
  // Add machine sits on the title row, beside the page heading.
  await page.getByRole("button", { name: "Add machine", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Add compute node" });
  // The access each goal needs is explained before any details are asked for.
  await expect(dialog.getByRole("radio", { name: /Monitor GPU/ })).toBeChecked();
  await expect(dialog.getByRole("radio", { name: /Manage model services/ })).toBeVisible();
  await dialog.getByLabel("Node ID").fill("spark-lab");
  await dialog.getByLabel("IP address").fill("192.0.2.10");
  telemetryFails = true;
  // The dialog makes the page behind it inert, so trigger the refresh the way a poll would.
  await page.getByRole("button", { name: "Refresh", exact: true }).dispatchEvent("click");
  await expect(
    page.getByRole("alert").filter({ hasText: "Node telemetry unavailable" }),
  ).toBeVisible();
  await expect(dialog.getByLabel("Node ID")).toHaveValue("spark-lab");
  await expect(dialog.getByLabel("IP address")).toHaveValue("192.0.2.10");
  telemetryFails = false;
  await expect(dialog.getByRole("button", { name: "Save node" })).toBeDisabled();
  await dialog.getByRole("button", { name: "Discover host fingerprint" }).click();
  await expect(dialog.getByText(fingerprint, { exact: true })).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Test connection" })).toBeDisabled();
  await dialog
    .getByLabel("Paste the independently verified SHA256 fingerprint")
    .fill("SHA256:wrong");
  await expect(dialog.getByRole("button", { name: "Test connection" })).toBeDisabled();
  await dialog.getByLabel("Paste the independently verified SHA256 fingerprint").fill(fingerprint);
  await dialog.getByRole("button", { name: "Test connection" }).click();
  await expect(dialog.getByText("Connection verified", { exact: false })).toBeVisible();
  await dialog.getByRole("button", { name: "Save node" }).click();
  expect(writes).toBe(1);

  // The saved node is a row with its picture and memory; it opens the machine page.
  await expect(page.getByRole("row", { name: /spark-lab/ }).getByText("DGX Spark")).toBeVisible();
  await page.getByRole("link", { name: "spark-lab, open machine" }).click();
  await expect(page).toHaveURL(/node=spark-lab/);
  await expect(page.getByRole("heading", { level: 1, name: "spark-lab" })).toBeVisible();
  await page.getByRole("tab", { name: "Settings" }).click();
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const edit = page.getByRole("dialog", { name: "Edit node" });
  await expect(edit.getByLabel("Node ID")).toHaveValue("spark-lab");
  await expect(edit.getByRole("button", { name: "Save node" })).toBeDisabled();
  await edit.getByRole("button", { name: "Cancel" }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  await page
    .getByRole("dialog", { name: "Remove spark-lab?" })
    .getByRole("button", { name: "Remove" })
    .click();
  // Removing returns to the list, where the row is gone.
  await expect(page.getByRole("link", { name: "spark-lab, open machine" })).toHaveCount(0);
  await expect(page.getByRole("heading", { level: 1, name: "Machines & engines" })).toBeVisible();
});
