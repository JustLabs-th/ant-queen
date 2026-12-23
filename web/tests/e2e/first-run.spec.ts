import { test, expect } from "@playwright/test";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";

test("empty catalog to first budgeted chat", async ({ page }, info) => {
  test.skip(
    process.env.QUEEN_EMPTY_CATALOG !== "1",
    "Requires the dedicated empty browser fixture",
  );
  const hits: string[] = [];
  const mock = createServer((req, res) => {
    hits.push(req.url ?? "");
    res.setHeader("Content-Type", "application/json");
    if (req.headers.authorization !== "Bearer fixture-key") {
      res.writeHead(401);
      res.end();
      return;
    }
    if (req.url === "/v1/models") {
      res.end(JSON.stringify({ data: [{ id: "example-chat" }] }));
      return;
    }
    res.end(
      JSON.stringify({
        id: "sample",
        object: "chat.completion",
        model: "example-chat",
        choices: [
          {
            index: 0,
            message: { role: "assistant", content: "First chat OK" },
            finish_reason: "stop",
          },
        ],
        usage: { prompt_tokens: 8, completion_tokens: 3, total_tokens: 11 },
      }),
    );
  });
  await new Promise<void>((resolve) => mock.listen(0, "127.0.0.1", resolve));
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  const nav = (name: string) => page.getByRole("link", { name, exact: true }).click();
  const form = page.locator("aside.side-panel");
  const screen = async (name: string) =>
    page.screenshot({ path: info.outputPath(name + ".png"), fullPage: true });
  try {
    await page.goto("/admin");
    await expect(page.getByRole("heading", { name: "Overview", level: 1 })).toBeVisible();
    await expect(page.getByText("No inference traffic in this range.").first()).toBeVisible();
    await screen("start");
    await button("Connect a provider").click();
    await form.getByLabel("Start from").selectOption("custom-openai");
    await form.locator("[name=provider-name]").fill("lab");
    await form
      .getByLabel("Base URL")
      .fill("http://127.0.0.1:" + (mock.address() as AddressInfo).port + "/v1");
    await form.locator("[name=api_key]").fill("fixture-key");
    await button("Test connection").click();
    await form.getByLabel("Configure a chat model").selectOption("example-chat");
    await button("Save & configure alias").click();
    await expect(form.locator("[name=model]")).toHaveValue("example-chat");
    await form.locator("[name=name]").fill("assistant");
    await screen("alias");
    await button("Save alias").click();
    await expect(form).toHaveCount(0);
    await button("Create policy for assistant").click();
    await form.getByLabel(/^Policy name/).fill("Engineering");
    await expect(form.getByRole("checkbox", { name: "assistant", exact: true })).toBeChecked();
    await form.locator("[name=budget]").fill("5");
    await expect(form.getByRole("button", { name: "Create policy" })).toBeDisabled();
    await button("Fix pricing").click();
    const dialog = page.getByRole("dialog");
    await dialog.locator("[name=input_price]").fill("1");
    await dialog.locator("[name=output_price]").fill("2");
    await button("Save pricing").click();
    await expect(dialog).toHaveCount(0);
    await button("Preview access").click();
    await expect(form.getByRole("status")).toContainText("$5.00");
    await screen("policy");
    await form.getByRole("button", { name: "Create policy" }).click();
    await expect(form).toHaveCount(0);
    await button("Create key for Engineering").click();
    await form.getByLabel("Key name").fill("Demo");
    await expect(form.getByLabel("Permissions")).toHaveValue("Engineering");
    await button("Create key").click();

    await page.getByRole("button", { name: /Test in Playground/ }).click();
    await button("Check access").click();
    await expect(page.locator(".playground-access")).toContainText("1 available");
    await page.getByLabel("Stream response").uncheck();
    await page.getByLabel("User message").fill("hello");
    await page.setViewportSize({ width: 390, height: 844 });
    await button("Run request").click();
    await expect(page.locator(".playground-output")).toContainText("First chat OK");
    await expect(page.locator(".playground-output .playground-route")).toContainText(
      "lab / example-chat",
    );
    expect(hits).toEqual(["/v1/models", "/v1/chat/completions"]);

    await expect(page.locator(".playground-output .message-text")).toBeInViewport();
    await screen("mobile");
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    ).toBeTruthy();
    await nav("Overview");
    await expect(page.getByLabel("First request setup")).toHaveCount(0);
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    ).toBeTruthy();
  } finally {
    mock.close();
  }
});
