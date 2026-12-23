import { test, expect } from "@playwright/test";
test("open admin → create key → inference → full payload → rotate and revoke", async ({
  page,
  request,
}, testInfo) => {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (m) => {
    if (m.type() === "error" && m.text().includes("Content Security Policy")) errors.push(m.text());
  });
  const opened = await page.goto("/admin");
  // The pages that show captured conversations limit what they load and where they may send it.
  expect(opened?.headers()["content-security-policy"]).toContain("connect-src 'self'");
  await page.getByRole("link", { name: "Requests", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Requests" })).toBeVisible();
  await expect(page).toHaveURL(/view=requests/);
  await expect(page.getByText("Open access", { exact: true })).toBeVisible();
  await page.getByRole("link", { name: "API keys", exact: true }).click();
  const keyName = `browser-${Date.now()}`;
  await page.getByRole("button", { name: "Create API key", exact: true }).click();
  await page.getByLabel("Key name").fill(keyName);
  await page
    .getByRole("complementary")
    .getByRole("checkbox", { name: "fast", exact: true })
    .check();
  await page.getByRole("button", { name: "Create key", exact: true }).click();
  await expect(page.getByText(`Copy the key for ${keyName} now`)).toBeVisible();
  const token = (await page.locator(".secret code").textContent())!;
  expect(token).toMatch(/^gw_/);
  await page.getByRole("button", { name: "I saved it", exact: true }).click();
  const response = await request.post("/v1/chat/completions", {
    headers: { Authorization: `Bearer ${token}` },
    data: {
      model: "fast",
      messages: [{ role: "user", content: "browser private prompt" }],
      max_tokens: 100,
    },
  });
  expect(response.status()).toBe(200);
  expect((await response.json()).choices[0].message.content).toBe("Hello OpenAI");
  const id = response.headers()["x-request-id"];
  await page.getByRole("link", { name: "Requests", exact: true }).click();
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await page.getByRole("button", { name: `${id.slice(0, 14)}…`, exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`request=${id}`));
  await page.getByRole("button", { name: "Show request and response" }).click();
  await page.getByRole("tab", { name: "Raw JSON", exact: true }).click();
  const input = page
    .locator("details")
    .filter({ has: page.getByText("client_request", { exact: true }) });
  await input.locator("summary").click();
  await expect(input.locator("pre")).toContainText("browser private prompt");
  const output = page
    .locator("details")
    .filter({ has: page.getByText("client_response", { exact: true }) });
  await output.locator("summary").click();
  await expect(output.locator("pre")).toContainText("Hello OpenAI");
  await page.screenshot({ path: testInfo.outputPath("request-desktop.png"), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(
    true,
  );
  await page.screenshot({ path: testInfo.outputPath("request-mobile.png"), fullPage: true });
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.getByRole("button", { name: "Close inspector", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.getByRole("link", { name: "API keys", exact: true }).click();
  const row = page.getByRole("row").filter({ hasText: keyName });
  await row.getByRole("button", { name: "Rotate", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Rotate key", exact: true }).click();
  await expect(page.getByText(`Copy the key for ${keyName} now`)).toBeVisible();
  const rotated = (await page.locator(".secret code").textContent())!;
  expect(rotated).not.toBe(token);
  expect(
    (await request.get("/v1/models", { headers: { Authorization: `Bearer ${token}` } })).status(),
  ).toBe(401);
  expect(
    (await request.get("/v1/models", { headers: { Authorization: `Bearer ${rotated}` } })).status(),
  ).toBe(200);
  await page.getByRole("button", { name: "I saved it", exact: true }).click();
  await row.getByRole("button", { name: "Revoke", exact: true }).click();
  await expect(page.getByRole("heading", { name: `Revoke ${keyName}?` })).toBeVisible();
  await page.getByRole("dialog").getByRole("button", { name: "Revoke key", exact: true }).click();
  await expect(row.getByText("Revoked", { exact: true })).toBeVisible();
  await expect(row.getByRole("button", { name: "Revoke", exact: true })).toHaveCount(0);
  expect(
    (await request.get("/v1/models", { headers: { Authorization: `Bearer ${rotated}` } })).status(),
  ).toBe(401);
  await page.getByRole("link", { name: "Audit log", exact: true }).click();
  await expect(
    page.getByRole("cell", { name: "key.revoke_attempt", exact: true }).first(),
  ).toBeVisible();
  expect(errors).toEqual([]);
});
