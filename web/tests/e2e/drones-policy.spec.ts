import { expect, test } from "@playwright/test";

test("Owner edits, reviews and activates the Drones policy", async ({
  page,
  request,
}, testInfo) => {
  const headers = { "X-Gateway-Admin": "1" };
  const settings = "/admin/api/settings";
  const original = await request.get(settings);
  expect(original.ok()).toBe(true);
  const { client } = await original.json();
  try {
    await page.goto("/admin?view=settings&section=drones-policy");
    await expect(page.getByRole("link", { name: /Drones Policy/ })).toBeVisible();
    await expect(page.getByRole("heading", { name: "Drones Policy", exact: true })).toBeVisible();
    const company = page
      .locator("details")
      .filter({ has: page.getByText("Company defaults", { exact: true }) });
    // Before any release, the company starts from the starter policy.
    await expect(
      company.getByRole("definition").filter({ hasText: "workspace-write" }),
    ).toBeVisible();
    await expect(page.getByRole("button", { name: /apply migration/i })).toHaveCount(0);
    await company.getByText("Edit draft", { exact: true }).click();
    const draft = company.getByLabel("Instructions");
    await draft.fill("Browser QC draft");
    await company.getByRole("button", { name: "Add rule" }).click();
    await company.getByLabel("Command starts with").fill("git  push");
    await company.getByLabel("Reason shown").fill("Push through a pull request.");
    await company.getByRole("button", { name: "Save draft" }).click();
    await expect(company.getByText("Draft saved.")).toBeVisible();
    await page.reload();
    await company.getByText("Edit draft", { exact: true }).click();
    await expect(draft).toHaveValue("Browser QC draft");
    await expect(company.getByLabel("Command starts with")).toHaveValue("git push");
    const saved = await (await request.get("/admin/api/settings/drones-policy-preview")).json();
    const value = saved.drafts.company.policy;
    expect(value.commands.rules).toEqual([
      {
        prefix: ["git", "push"],
        decision: "forbidden",
        justification: "Push through a pull request.",
      },
    ]);
    await company.getByRole("button", { name: "Review draft" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Confirm review" }).click();
    await expect(company.getByText("Draft review confirmed.")).toBeVisible();
    await page.reload();
    await company.getByText("Edit draft", { exact: true }).click();
    await expect(company.getByText("Reviewed draft", { exact: true })).toBeVisible();
    const stale = await request.post("/admin/api/settings/drones-policy-draft/review", {
      headers,
      data: { policy: { ...value, instructions: "Stale draft" } },
    });
    expect(stale.status()).toBe(409);
    const audit = await request.get("/admin/api/audit");
    const events = await audit.text();
    expect(events).toContain("settings.drones_policy_draft");
    expect(events).toContain("settings.drones_policy_review");
    const settingsAfterDraft = await request.get(settings);
    expect((await settingsAfterDraft.json()).client).toEqual(client);
    const activation = page.getByRole("button", { name: "Activate reviewed policies" });
    await expect(activation).toBeDisabled();
    const releaseURL = "/admin/api/settings/drones-policy-release";
    const incomplete = await request.post(releaseURL, {
      headers,
      data: { policies: { company: value }, decision: "Incomplete fixture" },
    });
    expect(incomplete.status()).toBe(409);
    const preview = await request.get("/admin/api/settings/drones-policy-preview");
    const { roles } = await preview.json();
    for (const row of roles) {
      if (!row.tool_set) continue;
      const payload = { role: row.role, policy: { ...value, instructions: "Role review fixture" } };
      expect(
        (
          await request.put("/admin/api/settings/drones-policy-draft", { headers, data: payload })
        ).ok(),
      ).toBe(true);
      expect(
        (
          await request.post("/admin/api/settings/drones-policy-draft/review", {
            headers,
            data: payload,
          })
        ).ok(),
      ).toBe(true);
    }
    const key = await request.post("/admin/api/keys", {
      headers,
      data: { name: "Drones policy QC", allowed_models: ["fast"], rpm: 10, concurrency: 1 },
    });
    expect(key.ok()).toBe(true);
    const { token } = await key.json();
    const getConfig = () =>
      request.get("/v1/client-config", { headers: { Authorization: "Bearer " + token } });
    expect((await (await getConfig()).json()).codex).toBeUndefined();
    await page.reload();
    await activation.click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("What changed").fill("QC: first Drones policy.");
    await dialog.getByRole("button", { name: "Activate policies", exact: true }).click();
    await expect(page.getByText("A Drones policy release is active.")).toBeVisible();
    await page.getByText("Export for IT", { exact: true }).click();
    await page.getByRole("button", { name: "Build requirements.toml" }).click();
    const requirements = page.getByLabel("requirements.toml");
    await expect(requirements).toContainText(
      'allowed_sandbox_modes = ["read-only", "workspace-write"]',
    );
    await expect(requirements).toContainText(
      '{ pattern = [{ token = "git" }, { token = "push" }], decision = "forbidden"',
    );
    const download = page.waitForEvent("download");
    await page.getByRole("button", { name: "Download requirements.toml" }).click();
    expect((await download).suggestedFilename()).toBe("requirements.toml");
    await page.getByRole("button", { name: "Build queen.toml" }).click();
    await expect(page.getByLabel("queen.toml")).toContainText('url = "http://127.0.0.1:18080"');
    const published = await (await getConfig()).json();
    expect(published.codex.instructions).toBe("Browser QC draft");
    expect(await (await request.get("/admin/api/audit")).text()).toContain(
      "settings.drones_policy_activate",
    );

    await page.screenshot({ path: testInfo.outputPath("drones-policy-preview.png") });
  } finally {
    const restored = await request.put(settings, { headers, data: { client } });
    expect(restored.ok()).toBe(true);
  }
});
