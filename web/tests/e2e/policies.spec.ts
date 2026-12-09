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
  // The fixture runs with SSO off, so the page says the policies are not in effect yet.
  await expect(page.getByRole("note")).toContainText("SSO is off");

  const group = `browser-${Date.now()}`;
  await page.getByRole("button", { name: "Create policy", exact: true }).click();
  await page.getByRole("complementary").getByLabel(/^Name/).fill(`/${group}`);
  await page.getByLabel("Monthly budget per person, USD").fill("2.5");
  await page
    .getByRole("complementary")
    .getByRole("button", { name: "Create policy", exact: true })
    .click();
  // A leading "/" is dropped, as the gateway does.
  const row = page.getByRole("row").filter({ hasText: group });
  await expect(row).toContainText("IdP group");
  await expect(row).toContainText("$2.50");
  expect(await stored(group)).toMatchObject({ rpm: 30, monthly_budget_microusd: 2_500_000 });

  await page.getByRole("button", { name: "Create policy", exact: true }).click();
  await page.getByRole("complementary").getByLabel(/^Name/).fill(group);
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
