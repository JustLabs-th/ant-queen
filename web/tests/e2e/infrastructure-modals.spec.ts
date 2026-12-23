import { expect, test } from "@playwright/test";

test("adding an engine or a node opens a dialog that Escape closes without saving", async ({
  page,
}) => {
  const writes: string[] = [];
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.split("/infrastructure/")[1];
    if (request.method() !== "GET" && path !== "engine-providers/test") writes.push(path);
    let result: unknown = [];
    if (path === "nodes") result = { enabled: true, nodes: [] };
    else if (path === "node-registry")
      result = {
        enabled: true,
        nodes: [
          {
            id: "spark-a5a3",
            host: "192.168.100.27",
            port: 22,
            user: "queen-monitor",
            kind: "gb10",
            cluster: "",
            fingerprint: "",
            revision: "a".repeat(32),
            source: "registry",
          },
        ],
      };
    else if (path === "engine-providers")
      result = {
        engines: [],
        nodes: [{ id: "spark-a5a3", host: "192.168.100.27", kind: "gb10" }],
        kinds: [{ name: "tensorfold", protocol: "openai", metric_contract: true }],
        inventory_available: true,
      };
    await route.fulfill({ json: result });
  });
  await page.goto("/admin?view=infrastructure&section=nodes");

  // Add machine is on the list page, beside the heading.
  await page.getByRole("button", { name: "Add machine" }).click();
  const node = page.getByRole("dialog", { name: "Add compute node" });
  await expect(node).toBeVisible();
  await expect(node.getByRole("button", { name: "Save node" })).toBeDisabled();
  await node.getByRole("button", { name: "Close" }).click();
  await expect(node).toBeHidden();

  // Add engine is on a machine's own page.
  await page.getByRole("link", { name: "spark-a5a3, open machine" }).click();
  await page.getByRole("button", { name: "Add engine" }).click();
  const engine = page.getByRole("dialog", { name: "Add inference engine" });
  await expect(engine).toBeVisible();
  await expect(engine.getByLabel("Compute node")).toHaveValue("spark-a5a3");
  await engine.getByLabel("Provider name").fill("spark-qwen4");
  await expect(engine.getByRole("button", { name: "Register engine" })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(engine).toBeHidden();

  // Reopening starts from an empty form: nothing typed before was kept or sent.
  await page.getByRole("button", { name: "Add engine" }).click();
  await expect(
    page.getByRole("dialog", { name: "Add inference engine" }).getByLabel("Provider name"),
  ).toHaveValue("");
  expect(writes).toEqual([]);
});
