import { test, expect } from "@playwright/test";

test("policies: create, reject duplicate, edit and delete", async ({ page, request }) => {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  const admin = { "X-Gateway-Admin": "1" };
  const stored = async (name: string) =>
    (
      (await (await request.get("/admin/api/policies", { headers: admin })).json()) as {
        name: string;
        rpm: number;
        monthly_budget_microusd: number;
      }[]
    ).find((p) => p.name === name);

  await page.goto("/admin");
  await page.getByRole("link", { name: "Policies", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Policies" })).toBeVisible();
  await expect(page).toHaveURL(/view=policies/);
  // Linked keys can use policies even without SSO.
  await expect(page.getByRole("note")).toContainText("SSO is off");

  const group = `browser-${Date.now()}`;
  await page.getByRole("button", { name: "Create policy", exact: true }).click();
  await page
    .getByRole("complementary")
    .getByLabel(/^Policy name/)
    .fill(`/${group}`);
  await page.getByLabel("Monthly budget per identity, USD").fill("2.5");
  await page
    .getByRole("complementary")
    .getByRole("checkbox", { name: "fast", exact: true })
    .check();
  await page.getByRole("button", { name: "Preview access" }).click();
  await expect(page.getByRole("complementary").getByRole("status")).toContainText("$2.50");
  expect(await stored(group)).toBeUndefined();
  await page
    .getByRole("complementary")
    .getByRole("button", { name: "Create policy", exact: true })
    .click();
  // A leading "/" is dropped, as the gateway does.
  const row = page.getByRole("row").filter({ hasText: group });
  await expect(row).toContainText("API keys or roles");
  await expect(row).toContainText("$2.50");
  expect(await stored(group)).toMatchObject({ rpm: 30, monthly_budget_microusd: 2_500_000 });

  await page.getByRole("button", { name: "Create policy", exact: true }).click();
  await page
    .getByRole("complementary")
    .getByLabel(/^Policy name/)
    .fill(group);
  await page
    .getByRole("complementary")
    .getByRole("checkbox", { name: "fast", exact: true })
    .check();
  await page
    .getByRole("complementary")
    .getByRole("button", { name: "Create policy", exact: true })
    .click();
  // Next.js adds its own route announcer with role=alert, so look inside the page.
  await expect(page.locator("#main").getByRole("alert")).toContainText(
    `${group} already has a policy`,
  );
  await page.getByRole("button", { name: "Cancel", exact: true }).click();

  await row.getByRole("button", { name: "Edit", exact: true }).click();
  await expect(page.getByRole("heading", { name: `Edit ${group}` })).toBeVisible();
  await page.getByLabel("Requests per minute").fill("90");
  await page.getByRole("button", { name: "Save policy", exact: true }).click();
  await expect(row).toContainText("90 per minute");
  expect((await stored(group))?.rpm).toBe(90);

  await row.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: `Delete the policy for ${group}?` }),
  ).toBeVisible();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Delete policy", exact: true })
    .click();
  await expect(row).toHaveCount(0);
  expect(await stored(group)).toBeUndefined();

  await page.getByRole("link", { name: "Audit log", exact: true }).click();
  await expect(page.getByRole("cell", { name: "policy.put", exact: true }).first()).toBeVisible();
  await expect(
    page.getByRole("cell", { name: "policy.delete", exact: true }).first(),
  ).toBeVisible();
  expect(errors).toEqual([]);
});

test("create a linked key without entering limits twice", async ({ page, request }) => {
  const name = "linked-" + Date.now();
  const headers = { "X-Gateway-Admin": "1" };
  const created = await request.put("/admin/api/policies", {
    headers,
    data: {
      name,
      allowed_models: ["fast"],
      rpm: 42,
      concurrency: 2,
      monthly_budget_microusd: 3000000,
    },
  });
  expect(created.ok()).toBeTruthy();
  await page.goto("/admin");
  await page.getByRole("link", { name: "API keys", exact: true }).click();
  await page.getByRole("button", { name: "Create API key" }).click();
  await page.getByLabel("Key name").fill(name);
  const form = page.getByRole("complementary");
  await form.getByLabel("Permissions").selectOption(name);
  await expect(form.getByRole("status")).toContainText("42 requests per minute");
  await expect(form.locator("input[name=rpm]")).toHaveCount(0);
  await form.getByRole("button", { name: "Create key" }).click();
  await expect(page.getByText("Copy the key for " + name + " now")).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: name })).toContainText("Policy · " + name);
  const token = await page.locator(".secret code").innerText();
  await page.getByRole("button", { name: /Test in Playground/ }).click();
  await expect(page.getByLabel("Gateway API key", { exact: true })).toHaveValue(token);
  expect(page.url()).not.toContain(token);
  const input = page.getByLabel("Gateway API key", { exact: true });
  await input.fill("gw_invalid");
  await page.getByRole("button", { name: "Check access" }).click();
  await expect(page.locator(".playground-access")).toContainText("Key rejected");
  await expect(page.getByRole("button", { name: "Run request" })).toBeDisabled();
  await input.fill(token);
  await page.getByRole("button", { name: "Check access" }).click();
  await expect(page.locator(".playground-access")).toContainText("1 available");
  await expect(page.getByLabel("Model alias").locator("option")).toHaveCount(1);
  await page.getByRole("link", { name: "Overview", exact: true }).click();
  await page.getByRole("link", { name: "Playground", exact: true }).click();
  await expect(page.getByLabel("Gateway API key", { exact: true })).toHaveValue("");
});
