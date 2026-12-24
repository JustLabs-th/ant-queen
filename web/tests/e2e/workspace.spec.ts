import { test, expect } from "@playwright/test";
test("Playground, inspector, timing, replay and analytics", async ({ page, request }, info) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const created = await request.post("/admin/api/keys", {
    headers: { "X-Gateway-Admin": "1" },
    data: {
      name: `playground-${Date.now()}`,
      allowed_models: ["fast", "quality"],
      rpm: 60,
      concurrency: 3,
      monthly_budget_microusd: 0,
    },
  });
  expect(created.ok()).toBeTruthy();
  const { token, key } = await created.json();
  try {
    await page.goto("/admin");
    await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
    await page.getByRole("link", { name: "Playground", exact: true }).click();
    await page.getByLabel("Gateway API key", { exact: true }).fill(token);
    await page
      .getByRole("textbox", { name: "User message", exact: true })
      .fill("สวัสดี from Playground");
    await page.getByRole("button", { name: "Run request", exact: false }).click();
    await expect(page.locator(".playground-output .message-text")).toContainText("Hello OpenAI");
    await expect(page.locator(".playground-output .pill")).toHaveText("Completed");
    await expect(page.locator(".usage-note")).toContainText("reported");
    await expect(page.locator(".playground-output .playground-route")).toContainText(
      "openai / mock-openai",
    );
    await page.getByText("cURL command", { exact: true }).click();
    const curl = await page.locator(".curl-example pre").innerText();
    expect(curl).toContain("$GATEWAY_API_KEY");
    expect(curl).not.toContain(token);
    expect(curl).toContain("\\\n");
    await page.getByRole("button", { name: "View in Requests", exact: true }).click();
    const inspector = page.getByRole("dialog");
    await expect(inspector).toBeVisible();
    await expect(page).toHaveURL(/view=requests&request=/);
    await page.getByRole("button", { name: "Show request and response", exact: true }).click();
    await expect(inspector.getByText("สวัสดี from Playground", { exact: true })).toBeVisible();
    await expect(inspector.getByText("Hello OpenAI", { exact: true })).toBeVisible();
    await page.getByRole("tab", { name: "Attempts", exact: true }).click();
    await expect(inspector.getByText("Attempt 1", { exact: true })).toBeVisible();
    await page.getByRole("tab", { name: "Timing", exact: true }).click();
    await expect(inspector.getByRole("heading", { name: "Timeline" })).toBeVisible();
    await expect(page).toHaveURL(/tab=timing/);
    await expect(inspector.getByText("First streamed output", { exact: true })).toBeVisible();
    await page.screenshot({ path: info.outputPath("inspector-desktop.png"), fullPage: true });
    await page.getByRole("button", { name: "Open in Playground", exact: false }).click();
    await expect(page.getByRole("textbox", { name: "User message", exact: true })).toHaveValue(
      "สวัสดี from Playground",
    );
    await expect(page.getByLabel("Gateway API key", { exact: true })).toHaveValue("");
    await page.screenshot({ path: info.outputPath("playground-desktop.png"), fullPage: true });
    const rejected = await request.post("/v1/chat/completions", {
      headers: { Authorization: `Bearer ${token}` },
      data: { model: "unlisted", messages: [{ role: "user", content: "test" }] },
    });
    expect(rejected.status()).toBe(403);
    await page.getByRole("link", { name: "Overview", exact: true }).click();
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    await expect(page.locator(".chart-panel")).toHaveAttribute("aria-busy", "false");
    await expect(
      page.getByRole("img", { name: "Traffic over the selected time range" }),
    ).toBeVisible();
    const activity = page.getByRole("region", { name: "Provider attempts" });
    await expect(activity.getByRole("cell", { name: "openai", exact: true })).toBeVisible();
    await expect(activity.getByText(/^First output P95/)).toBeVisible();
    await page.getByLabel("Refresh every 30s").check();
    await page.getByRole("button", { name: /^P95 latency/ }).click();
    await expect(page).toHaveURL(/metric=p95_latency_ms/);
    await expect(
      page.getByRole("img", { name: "P95 latency over the selected time range" }),
    ).toBeVisible();
    await page.getByLabel("Inspect time bucket", { exact: true }).fill("0");
    await page.getByRole("button", { name: "Last 7 days", exact: true }).click();
    await expect(page).toHaveURL(/range=7d/);
    await expect(page.locator(".chart-panel")).toHaveAttribute("aria-busy", "false");
    await expect(page.locator(".activity-chart circle[data-sample]").first()).toBeVisible();
    await expect(page.locator(".chart-readout strong")).not.toHaveText(/^—/);
    await page.screenshot({ path: info.outputPath("overview-desktop.png"), fullPage: true });
    await page.setViewportSize({ width: 390, height: 844 });
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
    ).toBe(true);
    await page.screenshot({ path: info.outputPath("overview-mobile.png"), fullPage: true });
    expect(
      await activity.locator(".table-scroll").evaluate((el) => el.scrollWidth <= el.clientWidth),
    ).toBe(true);
    await page
      .getByRole("listitem")
      .filter({ hasText: "model not allowed" })
      .getByRole("button", { name: "Inspect latest request" })
      .click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await expect(page).toHaveURL(new RegExp("request=" + rejected.headers()["x-request-id"]));
    expect(errors).toEqual([]);
  } finally {
    await request
      .delete(`/admin/api/keys/${key.id}`, { headers: { "X-Gateway-Admin": "1" } })
      .catch(() => {});
  }
});
test("Inspector shows function arguments, tool results, and nonstream conversation", async ({
  page,
  request,
}) => {
  const created = await request.post("/admin/api/keys", {
    headers: { "X-Gateway-Admin": "1" },
    data: {
      name: `tools-${Date.now()}`,
      allowed_models: ["fast"],
      rpm: 20,
      concurrency: 2,
      monthly_budget_microusd: 0,
    },
  });
  const { token, key } = await created.json();
  try {
    const response = await request.post("/v1/chat/completions", {
      headers: { Authorization: `Bearer ${token}` },
      data: {
        model: "fast",
        max_tokens: 100,
        messages: [
          { role: "user", content: "Check the weather" },
          {
            role: "assistant",
            content: null,
            tool_calls: [
              {
                id: "call_weather",
                type: "function",
                function: { name: "weather", arguments: '{"city":"Bangkok"}' },
              },
            ],
          },
          { role: "tool", tool_call_id: "call_weather", content: "Sunny" },
          { role: "user", content: "Summarize it" },
        ],
      },
    });
    expect(response.status()).toBe(200);
    const id = response.headers()["x-request-id"];
    // A shared link opens the same request without clicking through the list.
    await page.goto(`/admin?view=requests&request=${id}`);
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.getByRole("button", { name: "Show request and response", exact: true }).click();
    await page.getByRole("tab", { name: "Tools", exact: true }).click();
    await expect(page.getByRole("dialog").getByText("Sunny", { exact: true })).toBeVisible();
    await expect(
      page.getByRole("dialog").locator("pre").filter({ hasText: "Bangkok" }),
    ).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page).not.toHaveURL(/request=/);
    await page.goBack();
    await expect(page.getByRole("dialog")).toBeVisible();
  } finally {
    await request
      .delete(`/admin/api/keys/${key.id}`, { headers: { "X-Gateway-Admin": "1" } })
      .catch(() => {});
  }
});

test("compare two models without silently sending a second request", async ({ page, request }) => {
  const headers = { "X-Gateway-Admin": "1" };
  const res = await request.post("/admin/api/keys", {
    headers,
    data: { name: "compare", allowed_models: ["fast", "quality"], rpm: 20, concurrency: 2 },
  });
  const { key, token } = await res.json();
  try {
    await page.goto("/admin?view=playground");
    await page.getByLabel("Gateway API key", { exact: true }).fill(token);
    await page.getByLabel("User message").fill("Hello");
    const run = page.getByRole("button", { name: "Run request" });
    await run.click();
    await page.getByRole("button", { name: "Pin for comparison" }).click();
    await page.getByLabel("Model alias").selectOption("quality");
    await expect(page.getByLabel("Pinned result")).toContainText("Hello OpenAI");
    await run.click();
    await expect(page.locator(".playground-output")).toContainText("Hello Claude");
    await expect(page.getByLabel("Pinned result")).toContainText("Hello OpenAI");
    await page.setViewportSize({ width: 390, height: 844 });
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    ).toBeTruthy();
  } finally {
    await request.delete("/admin/api/keys/" + key.id, { headers });
  }
});

test("budget checks and in-place pricing recovery preserve the prompt and key", async ({
  page,
  request,
}) => {
  const headers = { "X-Gateway-Admin": "1" };
  const alias = "legacy-" + Date.now();
  const path = "/admin/api/models/" + alias;
  const model = {
    provider: "openai",
    model: "mock-openai",
    max_input_tokens: 10000,
    max_output_tokens: 1000,
    input_usd_per_million: 0,
    output_usd_per_million: 0,
  };
  expect((await request.put(path, { headers, data: model })).ok()).toBeTruthy();
  const res = await request.post("/admin/api/keys", {
    headers,
    data: {
      name: alias,
      allowed_models: [alias],
      rpm: 20,
      concurrency: 2,
      monthly_budget_microusd: 5000000,
    },
  });
  const { key, token } = await res.json();
  try {
    await page.goto("/admin?view=playground");
    const input = page.getByLabel("Gateway API key", { exact: true });
    await input.fill(token);
    await page.getByLabel("Model alias").selectOption(alias);
    const prompt = page.getByLabel("User message");
    await prompt.fill("original");
    await page.getByRole("button", { name: "Check access" }).click();
    const run = page.getByRole("button", { name: "Run request" });
    await expect(page.getByRole("button", { name: "Fix pricing" })).toBeVisible();
    await expect(run).toBeDisabled();
    await page.getByRole("button", { name: "Fix pricing" }).click();
    await page
      .getByRole("dialog")
      .getByLabel(/Free model/)
      .check();
    await page.getByRole("button", { name: "Save pricing" }).click();
    await expect(run).toBeEnabled();
    await expect(input).toHaveValue(token);
    await expect(prompt).toHaveValue("original");
    await run.click();
    await expect(page.locator(".playground-output")).toContainText("Hello OpenAI");
  } finally {
    await request.delete("/admin/api/keys/" + key.id, { headers });
    await request.delete(path, { headers });
  }
});

test("Playground opts into exact caching and reports a zero-charge hit", async ({
  page,
  request,
}) => {
  const headers = { "X-Gateway-Admin": "1" };
  const alias = "cache-" + Date.now();
  const path = "/admin/api/models/" + alias;
  expect(
    (
      await request.put(path, {
        headers,
        data: {
          provider: "openai",
          model: "mock-openai",
          max_input_tokens: 10000,
          max_output_tokens: 1000,
          input_usd_per_million: 1,
          output_usd_per_million: 2,
          cache_ttl_seconds: 60,
        },
      })
    ).ok(),
  ).toBeTruthy();
  const res = await request.post("/admin/api/keys", {
    headers,
    data: {
      name: alias,
      allowed_models: [alias],
      rpm: 20,
      concurrency: 2,
      monthly_budget_microusd: 5000000,
    },
  });
  const { key, token } = await res.json();
  try {
    await page.goto("/admin?view=playground");
    await page.getByLabel("Gateway API key", { exact: true }).fill(token);
    await page.getByLabel("Model alias").selectOption(alias);
    await page.getByLabel("User message").fill("same question");
    const cache = page.getByLabel(/Reuse identical answers/);
    await expect(cache).toBeDisabled();
    await page.getByLabel("Stream response").uncheck();
    await page.getByText("Temperature and system instructions", { exact: true }).click();
    await page.getByRole("spinbutton", { name: "Temperature" }).fill("0");
    await cache.check();
    const run = page.getByRole("button", { name: "Run request" });
    await run.click();
    await expect(page.getByText(/Cache miss ·/)).toBeVisible();
    await expect(page.getByText(/Usage reported/)).toBeVisible();
    await run.click();
    await expect(page.getByText(/Cache hit · No provider charge/)).toBeVisible();
    await expect(page.getByText(/Usage cache hit/)).toBeVisible();
  } finally {
    await request.delete("/admin/api/keys/" + key.id, { headers });
    await request.delete(path, { headers });
  }
});
