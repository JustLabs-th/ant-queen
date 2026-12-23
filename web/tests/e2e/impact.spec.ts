import { test, expect } from "@playwright/test";

test("preview dependencies on edit and block unsafe deletion", async ({ page, request }) => {
  const headers = { "X-Gateway-Admin": "1" };
  const name = "impact-" + Date.now();
  const policy = await request.put("/admin/api/policies", {
    headers,
    data: { name, allowed_models: ["fast"], rpm: 30, concurrency: 2 },
  });
  expect(policy.ok()).toBeTruthy();
  const created = await request.post("/admin/api/keys", {
    headers,
    data: { name: "ERP " + name, policy_name: name },
  });
  expect(created.ok()).toBeTruthy();
  const { key } = await created.json();
  try {
    await page.goto("/admin?view=policies");
    const row = page.getByRole("row").filter({ hasText: name });
    await row.getByRole("button", { name: "Edit" }).click();
    await expect(page.getByLabel("Change impact")).toContainText("ERP " + name);
    await page.getByRole("button", { name: "Cancel", exact: true }).click();
    await row.getByRole("button", { name: "Delete" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText("Deletion blocked");
    await expect(dialog.getByRole("button", { name: "Delete policy" })).toBeDisabled();
    await dialog.getByRole("button", { name: "Keep policy" }).click();
    await page.goto("/admin?view=models");
    const model = page.getByRole("row").filter({ has: page.getByText("fast", { exact: true }) });
    await model.getByRole("button", { name: "Edit" }).click();
    await expect(page.getByLabel("Change impact")).toContainText("ERP " + name);
  } finally {
    await request.delete("/admin/api/keys/" + key.id, { headers });
    await request.delete("/admin/api/policies?name=" + name, { headers });
  }
});

test("provider can be deleted after its alias is moved", async ({ page, request }) => {
  const headers = { "X-Gateway-Admin": "1" };
  const name = "connection-" + Date.now();
  const alias = "chat-" + Date.now();
  const providerPath = "/admin/api/providers/" + name;
  const modelPath = "/admin/api/models/" + alias;
  const create = await request.put(providerPath, {
    headers,
    data: { type: "openai", base_url: "https://example.invalid/v1", api_key: "fixture-only" },
  });
  expect(create.ok()).toBeTruthy();
  const model = {
    model: "demo",
    max_input_tokens: 2048,
    max_output_tokens: 128,
    input_usd_per_million: 1,
    output_usd_per_million: 2,
  };
  try {
    expect(
      (await request.put(modelPath, { headers, data: { ...model, provider: name } })).ok(),
    ).toBeTruthy();
    await page.goto("/admin?view=providers");
    const row = page.getByRole("row").filter({ hasText: name });
    await row.getByRole("button", { name: "Edit" }).click();
    await expect(page.getByLabel("Change impact")).toContainText(alias);
    await page.getByLabel("Base URL").fill("https://new.example.invalid/v1");
    await expect(page.getByText(/clears the saved credential/)).toBeVisible();
    await page.getByRole("button", { name: "Cancel", exact: true }).click();
    const dialog = page.getByRole("dialog");
    const remove = dialog.getByRole("button", { name: "Delete provider" });
    await row.getByRole("button", { name: "Delete" }).click();
    await expect(dialog).toContainText(alias);
    await expect(remove).toBeDisabled();
    await dialog.getByRole("button", { name: "Cancel" }).click();
    expect(
      (await request.put(modelPath, { headers, data: { ...model, provider: "openai" } })).ok(),
    ).toBeTruthy();
    await row.getByRole("button", { name: "Delete" }).click();
    await expect(remove).toBeEnabled();
    await remove.click();
    await expect(row).toHaveCount(0);
  } finally {
    await request.delete(modelPath, { headers });
    await request.delete(providerPath, { headers });
  }
});
