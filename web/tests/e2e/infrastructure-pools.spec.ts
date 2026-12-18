import { expect, test } from "@playwright/test";

test.beforeEach(async ({ page }) => {
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes") result = { enabled: true, nodes: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "autoscaling") result = { pools: [] };
    await route.fulfill({ json: result });
  });
});

test("a managed-pools page shows one part at a time, in tabs that keep their place in the URL", async ({
  page,
}) => {
  await page.goto("/admin?view=infrastructure&section=placement");
  const tabs = page.getByRole("tablist", { name: "Sections of this page" });
  await expect(tabs.getByRole("tab")).toHaveText([
    "1 Plan placement",
    "2 Activate",
    "3 Canary rollout",
  ]);
  await expect(tabs.getByRole("tab", { name: "1 Plan placement" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByRole("region", { name: "Model placement planner" })).toBeVisible();
  // Only the chosen part is on the page.
  await expect(page.getByRole("region", { name: "Model canary rollout" })).toHaveCount(0);

  await tabs.getByRole("tab", { name: "3 Canary rollout" }).click();
  await expect(page).toHaveURL(/tab=rollout/);
  await expect(page.getByRole("region", { name: "Model canary rollout" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Model placement planner" })).toHaveCount(0);

  // Arrow keys move between tabs, as in any tab list.
  await tabs.getByRole("tab", { name: "3 Canary rollout" }).press("ArrowLeft");
  await expect(tabs.getByRole("tab", { name: "2 Activate" })).toHaveAttribute(
    "aria-selected",
    "true",
  );

  // Going to another page starts that page on its first tab.
  await page
    .getByRole("list", { name: "Infrastructure sections" })
    .getByRole("link", { name: "Scaling & capacity", exact: true })
    .click();
  await expect(page).not.toHaveURL(/tab=/);
  await expect(page.getByRole("tab", { name: "Autoscaling" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
});

test("an old link to a page that became a tab opens that tab", async ({ page }) => {
  await page.goto("/admin?view=infrastructure&section=rollout");
  await expect(page.getByRole("heading", { level: 1, name: "Deploy a model" })).toBeVisible();
  await expect(page.getByRole("tab", { name: "3 Canary rollout" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.goto("/admin?view=infrastructure&section=maintenance");
  await expect(page.getByRole("tab", { name: "Maintenance" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
});

test("the page says that a single direct engine does not need managed pools", async ({ page }) => {
  await page.goto("/admin?view=infrastructure&section=replicas");
  await expect(page.getByText(/does not need any of this/)).toBeVisible();
});
