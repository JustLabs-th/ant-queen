import { expect, test, type Page } from "@playwright/test";

const uuid = "GPU-aaaa1111-2222-3333-4444-555566667777";
const run = "A".repeat(26);
const model = "qwen/coder";
const now = () => new Date().toISOString();
const replica = (patch: object) => ({
  id: "coding-gpu",
  node: "gpu-lab",
  pool: "coding",
  engine: "vllm",
  state: "drained",
  ready: false,
  models: [model],
  observed_at: now(),
  in_flight: 0,
  can_start: true,
  can_stop: true,
  managed_profile: true,
  supervised: true,
  benchmark_model: model,
  model_revision: "r7",
  devices: [uuid],
  ...patch,
});

type State = {
  active: boolean;
  lastInPool?: boolean;
  replicas: object[];
  provider?: string;
  aliases: string[];
};
async function mock(page: Page, state: State) {
  const sent: { path: string; body: unknown }[] = [];
  await page.route("**/admin/api/impact?*", async (route) => {
    const kind = new URL(route.request().url()).searchParams.get("kind");
    await route.fulfill({
      json: {
        groups:
          kind === "pool"
            ? {
                providers: { count: 1, names: ["coding-pool"] },
                aliases: { count: 1, names: ["team-coder"] },
                keys: { count: 1, names: ["ERP"] },
              }
            : { policies: { count: 1, names: ["engineering"] } },
        delete_blocker: "",
      },
    });
  });
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (request.method() !== "GET") {
      sent.push({ path, body: request.postDataJSON() });
      if (path.startsWith("pool-providers/")) state.provider = path.split("/")[1];
      if (path === "pool-model-aliases") state.aliases.push(request.postDataJSON().alias);
      result = {};
    } else if (path === "nodes")
      result = {
        enabled: true,
        nodes: [
          {
            id: "gpu-lab",
            kind: "nvidia",
            status: "online",
            observed_at: now(),
            cpu_pct: 1,
            memory_total_mib: 131072,
            memory_used_mib: 32768,
            gpus: [{ name: "RTX 6000 Ada", uuid, index: 0 }],
          },
        ],
      };
    else if (path === "replicas") result = state.replicas;
    else if (path === "deployment-profiles") result = { enabled: true, profiles: [] };
    else if (path === "activation")
      result = {
        schema_version: 1,
        targets: [
          {
            id: "coding-gpu",
            node: "gpu-lab",
            pool: "coding",
            engine: "vllm",
            model,
            replica_state: state.active ? "active" : "drained",
            ready: state.active,
            observed_at: now(),
            exact_model_observed: state.active,
            idle_observed: state.active,
            in_flight: 0,
            last_in_pool: state.lastInPool,
            can_start: !state.active,
            can_prepare: false,
            can_verify: false,
            can_activate: false,
            can_rollback: state.active,
            can_cancel: false,
            ...(state.active && {
              run: {
                id: run,
                model,
                state: "activated",
                message: "Verified routing enabled",
                started_at: now(),
                started_by_wizard: true,
                smoke_passed: true,
              },
            }),
          },
        ],
      };
    else if (path === "model-inventory")
      result = {
        inventory: {
          schema_version: 1,
          observed_at: now(),
          available: true,
          truncated: false,
          pools: [],
          models: [],
        },
        providers: state.provider
          ? [
              {
                name: state.provider,
                kind: "pool",
                pool: "coding",
                source: "ui",
                configured: true,
                importable: true,
              },
            ]
          : [],
        aliases: state.aliases.map((name) => ({
          name,
          model: { provider: state.provider, model },
          status: "eligible",
          pool: "coding",
        })),
      };
    await route.fulfill({ json: result });
  });
  return sent;
}
const activate = "/admin?view=infrastructure&section=placement&tab=activate&profile=coding-gpu";

test("a start names the machine, revision, GPU and neighbours before it is confirmed", async ({
  page,
}) => {
  await mock(page, {
    active: false,
    replicas: [replica({}), replica({ id: "vision", pool: "vision", state: "active" })],
    aliases: [],
  });
  // A machine links here with its profile already chosen.
  await page.goto(activate);
  const review = page.getByRole("region", { name: "Activation review" });
  for (const text of ["gpu-lab", "r7", `RTX 6000 Ada (${uuid})`, "32 / 128 GiB", "vision (active)"])
    await expect(review).toContainText(text);
  await expect(review.getByLabel("Linked to this pool")).toContainText("team-coder");
  await expect(page.getByRole("region", { name: "Open to users" })).toHaveCount(0);
});

test("a drain shows who depends on the pool and what is ready to take over", async ({ page }) => {
  await mock(page, {
    active: true,
    replicas: [
      replica({ state: "active", ready: true, in_flight: 3 }),
      replica({ id: "coding-spare", state: "active", ready: true }),
      replica({ id: "coding-cold", state: "active", ready: false }),
    ],
    aliases: [],
  });
  await page.goto("/admin?view=infrastructure&section=replicas&tab=replicas");
  await page
    .getByRole("article", { name: "Replica coding-gpu" })
    .getByRole("button", { name: "Drain" })
    .click();
  const dialog = page.getByRole("dialog", { name: "Drain coding-gpu?" });
  await expect(dialog.getByText("Requests in progress").locator("..")).toContainText("3");
  await expect(dialog.getByText("Ready to take over").locator("..")).toHaveText(
    "Ready to take overcoding-spare",
  );
  await expect(dialog.getByLabel("Linked to this pool")).toContainText("ERP");
  await expect(dialog.getByRole("button", { name: "Drain" })).toBeEnabled();
});

test("rolling back the last replica needs a yes to the downtime", async ({ page }) => {
  const sent = await mock(page, {
    active: true,
    lastInPool: true,
    replicas: [replica({ state: "active", ready: true })],
    aliases: [],
  });
  await page.goto(activate);
  const review = page.getByRole("region", { name: "Activation review" });
  await expect(review.getByText("Ready to take over").locator("..")).toContainText("None");
  const rollback = review.getByRole("button", { name: "Rollback routing (drain)" });
  await expect(rollback).toBeDisabled();
  await review.getByRole("checkbox", { name: /No other replica in coding/ }).check();
  await review.getByRole("checkbox", { name: /I reviewed/ }).check();
  await rollback.click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toEqual({
    path: "activation/coding-gpu/rollback",
    body: { acknowledge: true, run_id: run, accept_downtime: true },
  });
});

test("an active replica is opened to users step by step, up to a real request", async ({
  page,
}) => {
  const state: State = {
    active: true,
    replicas: [replica({ state: "active", ready: true })],
    aliases: [],
  };
  const sent = await mock(page, state);
  await page.goto(activate);
  const steps = page.getByRole("region", { name: "Open to users" });
  await expect(steps.getByRole("button", { name: "Add alias" })).toHaveCount(0);
  await steps.getByRole("button", { name: "Create provider" }).click();
  const provider = page.getByRole("dialog", { name: "Create pool provider" });
  await expect(provider.getByLabel("Pool provider name")).toHaveValue("coding-pool");
  await provider.getByRole("button", { name: "Save pool provider" }).click();

  // The chosen profile survives the catalog refresh, and the next step is now possible.
  await steps.getByRole("button", { name: "Add alias" }).click();
  const alias = page.getByRole("dialog", { name: "Add alias" });
  await alias.locator('input[name="name"]').fill("fast");
  await alias.locator('input[name="input"]').fill("4096");
  await alias.locator('input[name="output"]').fill("512");
  await alias.getByRole("button", { name: /save/i }).click();
  await expect(steps).toContainText("engineering");
  expect(sent.map((s) => s.path)).toEqual(["pool-providers/coding-pool", "pool-model-aliases"]);
  expect(sent[0].body).toEqual({ pool: "coding" });

  await steps.getByRole("link", { name: "Try in Playground" }).click();
  await expect(page).toHaveURL(/view=playground/);
  await expect(page.getByRole("combobox", { name: "Model" })).toHaveValue("fast");
});

test("a request names its replica, start command and GPU", async ({ page }) => {
  const id = "R".repeat(26);
  const attempt = {
    id: "T".repeat(26),
    request_id: id,
    ordinal: 1,
    provider: "coding-pool",
    model,
    state: "completed",
    http_status: 200,
    started_at: now(),
    finished_at: now(),
  };
  await page.route(`**/admin/api/requests/${id}`, (route) =>
    route.fulfill({
      json: {
        request: {
          id,
          state: "completed",
          model: "fast",
          provider: "coding-pool",
          usage_status: "reported",
          started_at: now(),
          finished_at: now(),
        },
        attempts: [
          {
            ...attempt,
            served_by: {
              pool: "coding",
              replica: "coding-gpu",
              node: "gpu-lab",
              operation: run,
              devices: [uuid],
            },
          },
          { ...attempt, id: "U".repeat(26), ordinal: 2, served_by: null },
        ],
      },
    }),
  );
  await page.goto(`/admin?view=requests&request=${id}&tab=attempts`);
  const attempts = page.getByRole("tabpanel").getByRole("listitem");
  for (const text of ["coding-gpu in pool coding", "gpu-lab", run, uuid])
    await expect(attempts.first()).toContainText(text);
  await expect(attempts.last()).not.toContainText("Replica");
});
