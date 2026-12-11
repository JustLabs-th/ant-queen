import { test, expect } from "@playwright/test";
import { createHash, randomBytes } from "node:crypto";

const admin = { "X-Gateway-Admin": "1" };

test("An Admin writes what a worker is for", async ({ page, request }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const label = `e2e-${Date.now()}`;
  const enrollment = await request.post("/admin/api/workers/enrollments", {
    headers: admin,
    data: { label, ttl_hours: 1 },
  });
  expect(enrollment.ok()).toBeTruthy();
  const { token } = await enrollment.json();
  const secretHash = createHash("sha256").update(randomBytes(32).toString("hex")).digest("hex");
  const enrolled = await request.post("/v1/link/enroll", {
    data: { token, secret_hash: secretHash },
  });
  expect(enrolled.ok()).toBeTruthy();
  const { worker_id: id } = await enrolled.json();

  await page.goto("/admin");
  await page.getByRole("link", { name: "Workers", exact: true }).click();
  // Jobs are made in Ant Code; here an Admin sees them all.
  await expect(page.getByRole("region", { name: "Jobs" })).toContainText("No jobs yet.");
  const row = page.getByRole("row").filter({ hasText: id });
  await row.getByRole("button", { name: "Instructions", exact: true }).click();
  const panel = page.getByRole("complementary", { name: `Instructions for ${label}` });
  const box = panel.getByRole("textbox", { name: "What this worker is for" });
  await box.fill("Builds the mobile app. Projects are in /srv/build.");
  await expect(panel).toContainText("50 of 20,000 characters");
  await panel.getByRole("button", { name: "Save instructions", exact: true }).click();
  await expect(panel).toBeHidden();
  await expect(row).toContainText("Builds the mobile app.");

  const workers = await request.get("/admin/api/workers", { headers: admin });
  const saved = (await workers.json()).find((w: { id: string }) => w.id === id);
  expect(saved.instructions).toBe("Builds the mobile app. Projects are in /srv/build.");
  await request.post(`/admin/api/workers/${id}/revoke`, { headers: admin });
  expect(errors).toEqual([]);
});
