import { expect, test, type Page } from "@playwright/test";

const uuid = "GPU-aaaa1111-2222-3333-4444-555566667777";
const at = (secondsAgo: number) => new Date(Date.now() - secondsAgo * 1000).toISOString();
const id = (letter: string) => letter.repeat(26);
const operation = (letter: string, patch: object) => ({
  id: id(letter),
  source: "console",
  action: "start",
  replica: "coding",
  node: "gpu-lab",
  pool: "coding",
  state: "waiting_for_engine",
  message: "the start command ended; waiting for the engine to answer",
  created_at: at(65),
  updated_at: at(60),
  ...patch,
});
const replica = (patch: object) => ({
  id: "coding",
  node: "gpu-lab",
  pool: "coding",
  engine: "vllm",
  state: "stopped",
  ready: false,
  models: ["Qwen-8B"],
  observed_at: at(1),
  in_flight: 0,
  can_start: true,
  can_stop: true,
  can_restart: true,
  managed_profile: true,
  supervised: true,
  ...patch,
});

type Sent = { path: string; body: Record<string, unknown> | null };
async function mock(
  page: Page,
  state: { replicas?: object[]; operations?: object[]; loseAnswers?: number },
) {
  const sent: Sent[] = [];
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.split("/infrastructure/")[1];
    if (request.method() === "POST") {
      sent.push({ path, body: request.postDataJSON() });
      if (state.loseAnswers) {
        state.loseAnswers--;
        await route.fulfill({ status: 502, body: "infrastructure collector unavailable" });
        return;
      }
      await route.fulfill({ status: 202, json: { accepted: true, operation_id: id("A") } });
      return;
    }
    let result: unknown = [];
    if (path === "replicas") result = state.replicas ?? [];
    else if (path === "deployment-profiles") result = { enabled: true, profiles: [] };
    else if (path === "operations")
      result = {
        enabled: false,
        incidents: [],
        pools: [],
        service_operations: state.operations ?? [],
        journal_persistent: true,
      };
    await route.fulfill({ json: result });
  });
  return sent;
}
const replicas = "/admin?view=infrastructure&section=replicas&tab=replicas";
const operations = "/admin?view=infrastructure&section=operations&tab=operations";

test("a start is confirmed first, and a retry after a lost answer is the same request", async ({
  page,
}) => {
  const sent = await mock(page, { replicas: [replica({})], loseAnswers: 1 });
  await page.goto(replicas);
  const start = page.getByRole("button", { name: "Start", exact: true });
  const confirm = page.getByRole("dialog", { name: "Start coding?" });
  await start.click();
  await expect(confirm).toContainText("on gpu-lab");
  await expect(confirm).toContainText("Requests stay off");
  expect(sent).toEqual([]);
  await confirm.getByRole("button", { name: "Start" }).click();
  await expect(page.getByText("collector unavailable")).toBeVisible();
  await start.click();
  await confirm.getByRole("button", { name: "Start" }).click();
  await expect(page.getByText("Start of coding was accepted.")).toBeVisible();
  expect(sent).toHaveLength(2);
  expect(sent[0].body?.key).toMatch(/^[0-9a-f]{32}$/);
  expect(sent[1].body?.key).toBe(sent[0].body?.key);

  // The next start is a new intent.
  await start.click();
  await confirm.getByRole("button", { name: "Start" }).click();
  await expect.poll(() => sent.length).toBe(3);
  expect(sent[2].body?.key).not.toBe(sent[0].body?.key);
  await page.getByRole("link", { name: "Follow it in Operations" }).click();
  await expect(page.getByRole("region", { name: "Service commands" })).toBeVisible();
});

test("an older static replica says that it takes requests at once", async ({ page }) => {
  await mock(page, { replicas: [replica({ managed_profile: false, supervised: false })] });
  await page.goto(replicas);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Start coding?" })).toContainText(
    "takes requests from coding as soon as the command ends",
  );
});

test("draining the last replica needs an explicit yes", async ({ page }) => {
  const sent = await mock(page, {
    replicas: [
      replica({ state: "active", ready: true, last_in_pool: true }),
      replica({ id: "spare", state: "active", ready: true }),
    ],
  });
  await page.goto(replicas);
  const drain = (name: string) =>
    page.getByRole("article", { name: `Replica ${name}` }).getByRole("button", { name: "Drain" });
  await drain("coding").click();
  const confirm = page.getByRole("dialog", { name: "Drain coding?" });
  await expect(confirm.getByRole("button", { name: "Drain" })).toBeDisabled();
  await confirm.getByRole("checkbox", { name: /No other replica in coding/ }).check();
  await confirm.getByRole("button", { name: "Drain" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body?.accept_downtime).toBe(true);

  await drain("spare").click();
  await page
    .getByRole("dialog", { name: "Drain spare?" })
    .getByRole("button", { name: "Drain" })
    .click();
  await expect.poll(() => sent.length).toBe(2);
  expect(sent[1].body).not.toHaveProperty("accept_downtime");
});

test("commands can be followed, and only an unknown one asks for a decision", async ({ page }) => {
  const sent = await mock(page, {
    operations: [
      operation("A", { state: "unknown", message: "no answer after the command was sent" }),
      operation("B", { replica: "vision" }),
      operation("C", {
        replica: "done",
        state: "succeeded",
        finished_at: at(55),
        report: {
          unit: "queen-model@done.service",
          state: "active",
          pid: 42,
          gpus: [uuid],
          other_gpus: [],
        },
      }),
    ],
  });
  await page.goto(operations);
  const commands = page.getByRole("region", { name: "Service commands" });
  const row = (name: string) => commands.getByRole("row", { name: new RegExp(`Start ${name}`) });
  await expect(row("vision")).toContainText("Waiting for engine");
  await expect(row("vision")).toContainText("for 1 min");
  await expect(row("vision").getByRole("button")).toHaveCount(0);
  await expect(row("done")).toContainText("took 10 s");
  await expect(row("done")).toContainText(uuid);
  await expect(row("coding")).toContainText("Outcome unknown");
  // Neither choice repeats the command.
  await row("coding").getByRole("button", { name: "Recheck status" }).click();
  await expect.poll(() => sent.map((s) => s.path)).toEqual([`operations/${id("A")}/recheck`]);
  await row("coding").getByRole("button", { name: "I checked the machine" }).click();
  const confirm = page.getByRole("dialog", { name: "Settle the start of coding?" });
  await expect(confirm).toContainText("requests stay off");
  await confirm.getByRole("button", { name: "I checked the machine" }).click();
  await expect.poll(() => sent.length).toBe(2);
  expect(sent[1].path).toBe(`operations/${id("A")}/close`);
});
