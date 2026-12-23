import { expect, test, type Page } from "@playwright/test";

// One machine per situation the console must tell apart: monitor-only, managed, external, stale
// and disconnected. Browser fixtures only: they say nothing about real hardware.
const at = (secondsAgo: number) => new Date(Date.now() - secondsAgo * 1000).toISOString();
const uuid = "GPU-5b7f1c3e-1111-2222-3333-444455556666";
const reading = (id: string, status: string, secondsAgo: number) => ({
  id,
  kind: "nvidia",
  status,
  observed_at: at(secondsAgo),
  cpu_pct: 10,
  memory_total_mib: 65536,
  memory_used_mib: 8192,
  gpus: [
    {
      name: "NVIDIA RTX 6000",
      index: 0,
      uuid,
      pci_bus_id: "00000000:41:00.0",
      utilization_pct: 1,
      temperature_c: 40,
      power_w: 50,
      memory_total_mib: 24576,
      memory_used_mib: 3072,
    },
  ],
});
const samples = [
  reading("watch-only", "online", 3),
  reading("gpu-lab", "online", 3),
  reading("spark-ext", "online", 3),
  reading("old-reading", "stale", 90),
  {
    ...reading("gone-dark", "offline", 2),
    gpus: [],
    memory_used_mib: null,
    memory_total_mib: null,
    error: "SSH host unreachable; check network route and firewall",
    last: reading("gone-dark", "online", 720),
  },
];

const refused = (reason: string, message: string, next: string) => ({
  allowed: false,
  reason,
  message,
  next,
});
const every = (action: unknown) =>
  Object.fromEntries(["start", "stop", "restart", "drain", "resume"].map((a) => [a, action]));
const unreachable = refused(
  "machine_unreachable",
  "Queen cannot reach this machine over SSH",
  "diagnose",
);
const missing = refused(
  "profile_missing",
  "Queen can read this machine, but no approved service is assigned to it",
  "view_profile_requirements",
);
const external = refused(
  "external_engine",
  "Queen can call this engine, but did not start it and cannot stop it",
  "view_profile_requirements",
);
const directProvider = refused(
  "direct_provider",
  "provider legacy calls this engine directly; move it to the pool first",
  "move_provider_to_pool",
);
const service = (id: string, patch: object) => ({
  id,
  source: "fleet",
  pool: "coding",
  engine: "vllm",
  profile: true,
  registered: true,
  managed: true,
  status: "stopped",
  traffic: "off",
  models: [],
  in_flight: 0,
  idle_known: false,
  actions: every({ allowed: true }),
  ...patch,
});
const node = (
  id: string,
  mode: string,
  services: { actions: Record<string, unknown> }[],
  actions: object,
) => ({
  node_id: id,
  mode,
  checked_at: at(1),
  services,
  checks: [
    { id: "ssh", status: "passed", detail: "Read over SSH from the controller" },
    { id: "profile", status: services.length ? "passed" : "failed", detail: "Profile fixture" },
    { id: "model_files", status: "not_checked", detail: "Queen does not read model files" },
  ],
  actions,
});
const idleUnknown = refused(
  "idle_unknown",
  "Queen cannot confirm that the engine is idle, so it will not stop it",
  "check_metrics",
);
const capabilities = [
  node("watch-only", "monitor", [], every(missing)),
  node(
    "gpu-lab",
    "managed",
    [
      service("coding-small", {}),
      service("vision-large", {
        pool: "vision",
        status: "running",
        traffic: "off",
        models: ["Vision-7B"],
        actions: { ...every({ allowed: true }), stop: idleUnknown },
      }),
    ],
    every({ allowed: true }),
  ),
  node(
    "spark-ext",
    "external",
    [
      service("spark-qwen4", {
        source: "engine",
        pool: undefined,
        managed: false,
        status: "unknown",
        traffic: "direct",
        actions: every(external),
      }),
    ],
    every(external),
  ),
  node(
    "old-reading",
    "managed",
    [service("old-service", { actions: every(unreachable) })],
    every(unreachable),
  ),
  node(
    "gone-dark",
    "managed",
    [service("dark-service", { status: "unknown", actions: every(unreachable) })],
    every(unreachable),
  ),
];

type State = { controllerDown?: boolean; nodes?: unknown[]; source?: string };
async function mock(page: Page, state: State = {}) {
  const writes: string[] = [];
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.split("/infrastructure/")[1];
    if (request.method() !== "GET") writes.push(`${request.method()} ${path}`);
    let result: unknown = [];
    if (path === "nodes") result = { enabled: true, nodes: samples };
    else if (path === "capabilities") {
      if (state.controllerDown) {
        await route.fulfill({ status: 502, body: "infrastructure controller unavailable" });
        return;
      }
      result = { enabled: true, nodes: state.nodes ?? capabilities };
    } else if (path === "node-registry")
      result = {
        enabled: true,
        nodes: samples.map((s) => ({
          id: s.id,
          host: "192.0.2.10",
          port: 2222,
          user: "queen-infra",
          kind: s.kind,
          source: state.source ?? (s.id === "watch-only" ? "registry" : "config"),
          fingerprint: "SHA256:trusted-until-now",
          revision: "a".repeat(32),
        })),
      };
    else if (path === "engine-providers")
      result = { engines: [], nodes: [], kinds: [], inventory_available: true };
    else if (path === "activation") result = { schema_version: 1, targets: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    await route.fulfill({ json: result });
  });
  return writes;
}
const list = "/admin?view=infrastructure&section=nodes";
const row = (page: Page, name: string) => page.getByRole("row", { name: new RegExp(name) });

test("the list keeps connection, service and traffic apart and offers one next step", async ({
  page,
}) => {
  const writes = await mock(page);
  await page.goto(list);
  const counts = page.getByRole("region", { name: "Machines" }).getByRole("status");
  await expect(counts).toContainText("5 machines");
  await expect(counts).toContainText("Ready to start: 1");
  await expect(counts).toContainText("Needs attention: 2");

  await expect(row(page, "watch-only")).toContainText("Monitor only");
  await expect(
    row(page, "watch-only").getByRole("link", { name: "Open watch-only" }),
  ).toBeVisible();
  await expect(row(page, "gpu-lab").getByRole("link", { name: /Start model/ })).toBeVisible();
  await expect(row(page, "spark-ext")).toContainText("External engine");
  await expect(row(page, "spark-ext")).toContainText("Direct provider");
  // Old readings stay, with their age, instead of turning into zero or disappearing.
  await expect(row(page, "old-reading")).toContainText("Stale · last seen 1 min ago");
  await expect(row(page, "gone-dark")).toContainText("Stale · last seen 12 min ago");
  await expect(row(page, "gone-dark")).toContainText("GPU 0 · 3 / 24 GiB");
  await expect(row(page, "gone-dark").getByRole("link", { name: /Diagnose/ })).toBeVisible();
  // Start appears only where the controller allows it.
  await expect(page.getByRole("link", { name: /Start model/ })).toHaveCount(1);
  expect(writes).toEqual([]);
});

test("a monitor-only machine explains what is missing and gives the operator a request", async ({
  page,
}) => {
  const writes = await mock(page);
  await page.goto(`${list}&node=watch-only`);
  const machine = page.getByRole("region", { name: "Machine", exact: true });
  await expect(machine).toContainText("no approved service is assigned to it");
  await expect(page.getByRole("link", { name: /^Start|^Stop/ })).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Checks" })).toContainText("Not checked");
  await machine.getByRole("button", { name: "View requirements" }).click();
  const dialog = page.getByRole("dialog", { name: "Let Queen manage services on watch-only" });
  await expect(dialog).toContainText("never gives Queen permission to run anything");
  // The port that was tested is the port the operator is asked to configure.
  await expect(dialog.getByLabel("Controller configuration request")).toContainText(
    '"ssh_port": 2222',
  );
  await expect(dialog.getByLabel("Controller configuration request")).toContainText(uuid);
  await expect(dialog).toContainText("Remove watch-only from this page first");
  expect(writes).toEqual([]);
});

test("a managed machine shows each service with its own reasons and never starts one itself", async ({
  page,
}) => {
  const writes = await mock(page);
  await page.goto(`${list}&node=gpu-lab`);
  const services = page.getByRole("region", { name: "Services" });
  await expect(services.getByRole("row", { name: /vision-large/ })).toContainText(
    "Already running",
  );
  await expect(services.getByRole("row", { name: /vision-large/ })).toContainText(
    "cannot confirm that the engine is idle",
  );
  await expect(services).toContainText("Placement unverified");
  await services.getByRole("link", { name: "Start coding-small" }).click();
  await expect(page).toHaveURL(/section=placement/);
  await expect(page).toHaveURL(/tab=activate/);
  expect(writes).toEqual([]);

  await page.goto(`${list}&node=gpu-lab&tab=gpus`);
  await expect(page.locator(`code[title="${uuid}"]`)).toBeVisible();
  await expect(page.getByRole("button", { name: "Copy the full UUID of GPU 0" })).toBeVisible();
});

const changedIdentity = [
  {
    ...node("gone-dark", "monitor", [], every(missing)),
    checks: [
      {
        id: "ssh",
        status: "failed",
        detail: "SSH host fingerprint mismatch; verify the host before reconnecting",
        next: "review_identity",
      },
    ],
  },
];

test("a changed identity is reviewed and never accepted by itself", async ({ page }) => {
  const writes = await mock(page, { nodes: changedIdentity, source: "registry" });
  await page.goto(`${list}&node=gone-dark`);
  await page.getByRole("button", { name: "Review identity" }).first().click();
  const review = page.getByRole("dialog", { name: "Review the identity of gone-dark" });
  await expect(review).toContainText("SHA256:trusted-until-now");
  await expect(review).toContainText("not over this connection");
  await review.getByRole("button", { name: "Check the new identity" }).click();
  // The existing check asks for the fingerprint again; the old one does not count as confirmed.
  const edit = page.getByRole("dialog", { name: "Edit node" });
  await expect(edit.getByRole("button", { name: "Discover host fingerprint" })).toBeVisible();
  await expect(edit.getByRole("button", { name: "Save node" })).toBeDisabled();
  expect(writes).toEqual([]);
});

test("a machine from the controller configuration sends its identity to the operator", async ({
  page,
}) => {
  await mock(page, { nodes: changedIdentity, source: "config" });
  await page.goto(`${list}&node=gone-dark`);
  await page.getByRole("button", { name: "Review identity" }).first().click();
  const review = page.getByRole("dialog", { name: "Review the identity of gone-dark" });
  await expect(review).toContainText("known_hosts");
  await expect(review.getByRole("button", { name: "Check the new identity" })).toHaveCount(0);
});

test("a direct provider explains the order in which to move it to the pool", async ({ page }) => {
  const actions = { ...every({ allowed: true }), start: directProvider, stop: directProvider };
  const writes = await mock(page, {
    nodes: [node("gpu-lab", "managed", [service("coding-small", { actions })], actions)],
  });
  await page.goto(`${list}&node=gpu-lab`);
  // From the summary at the top, which speaks for the service that refuses.
  await page
    .getByRole("region", { name: "Machine", exact: true })
    .getByRole("button", { name: "Move provider to pool" })
    .click();
  const steps = page.getByRole("dialog", { name: /coding-small through its pool/ });
  await expect(steps).toContainText("provider legacy calls this engine directly");
  await expect(steps).toContainText("Create a provider for pool coding");
  await steps.getByRole("link", { name: "Open models" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Models" })).toBeVisible();
  await page.goBack();
  await expect(page.getByRole("heading", { level: 1, name: "gpu-lab" })).toBeVisible();
  expect(writes).toEqual([]);
});

test("Back returns to the same machine and the same filters", async ({ page }) => {
  await mock(page);
  await page.goto(list);
  await page.getByLabel("State").selectOption("ready");
  await page.getByRole("combobox", { name: "Pool" }).selectOption("vision");
  await page.getByLabel("Search").fill("vision-7b");
  await expect(page.getByRole("row")).toHaveCount(2);
  await page.getByRole("link", { name: "gpu-lab, open machine" }).click();
  await page.getByRole("link", { name: "Start coding-small" }).click();
  await expect(page).toHaveURL(/section=placement/);
  await page.goBack();
  await expect(page.getByRole("heading", { level: 1, name: "gpu-lab" })).toBeVisible();
  await page.goBack();
  await expect(page.getByLabel("State")).toHaveValue("ready");
  await expect(page.getByLabel("Search")).toHaveValue("vision-7b");
  await expect(page.getByRole("row")).toHaveCount(2);
  await page.getByLabel("Search").fill("nothing like this");
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(page.getByRole("row")).toHaveCount(6);
});

test("without an answer from the controller nothing is offered", async ({ page }) => {
  const state = { controllerDown: false };
  await mock(page, state);
  await page.goto(list);
  await expect(page.getByRole("link", { name: /Start model/ })).toHaveCount(1);
  state.controllerDown = true;
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(
    page.getByRole("alert").filter({ hasText: "cannot tell what it may do" }),
  ).toBeVisible();
  await expect(page.getByRole("link", { name: /Start model/ })).toHaveCount(0);
  await expect(row(page, "gpu-lab")).toContainText("Control unknown");
});

test("on a phone each machine is a card with one main button and no sideways scrolling", async ({
  page,
}) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await mock(page);
  await page.goto(list);
  await expect(page.getByRole("link", { name: "Start model on gpu-lab" })).toBeVisible();
  const overflow = () =>
    page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(await overflow()).toBeLessThanOrEqual(0);
  await page.goto(`${list}&node=gpu-lab`);
  await expect(page.getByRole("region", { name: "Services" })).toBeVisible();
  expect(await overflow()).toBeLessThanOrEqual(0);
});
