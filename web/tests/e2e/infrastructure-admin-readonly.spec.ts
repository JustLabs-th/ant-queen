import { expect, test, type Page } from "@playwright/test";

// An admin may look at everything here but command nothing. The server refuses it either way; this
// checks that the console does not offer it. Both allowed requests only calculate.
const calculations = ["placement-plan", "deployment-wizard/preview"];
const now = () => new Date().toISOString();
const uuid = "GPU-aaaa1111-2222-3333-4444-555566667777";
const run = "A".repeat(26);
const allowed = { allowed: true };
const actions = {
  start: allowed,
  stop: allowed,
  restart: allowed,
  drain: allowed,
  resume: allowed,
};
const capabilities = { health: true, discovery: true, metrics: true, idle_metrics: true };
const replica = (id: string, state: string) => ({
  id,
  node: "gpu-lab",
  pool: "coding",
  engine: "vllm",
  state,
  ready: true,
  models: ["qwen"],
  observed_at: now(),
  in_flight: 0,
  can_start: true,
  can_stop: true,
  can_restart: true,
  managed_profile: true,
  benchmark_model: "qwen",
  capabilities,
});

const revision = "a".repeat(64);
const policy = {
  strategy: "adaptive",
  max_in_flight: 8,
  max_waiting_requests: 0,
  max_kv_cache_ratio: 0,
};

const answers: Record<string, () => unknown> = {
  nodes: () => ({
    enabled: true,
    nodes: [
      {
        id: "gpu-lab",
        kind: "nvidia",
        status: "online",
        observed_at: now(),
        cpu_pct: 1,
        memory_total_mib: 1024,
        memory_used_mib: 512,
        gpus: [{ name: "RTX", uuid, index: 0 }],
      },
    ],
  }),
  "node-registry": () => ({
    enabled: true,
    nodes: [
      {
        id: "gpu-lab",
        kind: "nvidia",
        host: "192.0.2.10",
        user: "queen-infra",
        port: 22,
        source: "registry",
        revision: "r1",
      },
    ],
  }),
  capabilities: () => ({
    enabled: true,
    nodes: [
      {
        node_id: "gpu-lab",
        mode: "managed",
        checked_at: now(),
        observed_at: now(),
        services: [
          {
            id: "coding",
            source: "fleet",
            pool: "coding",
            engine: "vllm",
            profile: true,
            registered: true,
            managed: true,
            status: "stopped",
            traffic: "off",
            models: ["qwen"],
            in_flight: 0,
            idle_known: true,
            supervised: false,
            actions,
          },
        ],
        checks: [{ id: "ssh", status: "passed", detail: "Read over SSH" }],
        actions,
      },
    ],
  }),
  replicas: () => [replica("coding", "active"), replica("spare", "drained")],
  "deployment-profiles": () => ({
    enabled: true,
    profiles: [
      {
        id: "spare",
        node: "gpu-lab",
        pool: "coding",
        engine: "vllm",
        origin: "http://192.0.2.10:8000",
        registered: false,
        can_start: true,
        can_stop: true,
        weight: 1,
        max_in_flight: 0,
        state: "available",
        can_remove: true,
      },
    ],
  }),
  "engine-providers": () => ({ inventory_available: true, nodes: [], kinds: [], engines: [] }),
  engines: () => [],
  analytics: () => ({
    enabled: true,
    benchmark_enabled: true,
    persistent: true,
    series: [],
    alerts: [],
    benchmarks: [],
  }),
  topology: () => ({
    enabled: true,
    min_ready_replicas: 1,
    nodes: [
      {
        id: "gpu-lab",
        cluster: "lab",
        state: "available",
        replicas: ["coding"],
        pools: ["coding"],
        in_flight: 0,
        ready: 1,
        available: 1,
        idle_observed: true,
      },
    ],
  }),
  routing: () => ({
    editable: true,
    pools: [
      {
        pool: "coding",
        policy,
        revision,
        models: ["qwen"],
        registered: 2,
        available: 1,
        in_flight: 0,
        admitted: 1,
        rejected: 0,
        capacity_rejected: 0,
      },
    ],
  }),
  rollouts: () => ({
    schema_version: 1,
    targets: [
      {
        id: "spare",
        node: "gpu-lab",
        pool: "coding",
        engine: "vllm",
        model: "qwen",
        replica_state: "drained",
        in_flight: 0,
        can_start: true,
      },
    ],
  }),
  autoscaling: () => ({
    schema_version: 1,
    pools: [
      {
        pool: "coding",
        replicas: 2,
        active: 1,
        run: {
          id: run,
          state: "running",
          message: "Observing load",
          active: 1,
          capacity: 4,
          in_flight: 0,
          waiting: 0,
          utilization_percent: 0,
          expires_at: now(),
          events: [],
        },
      },
    ],
  }),
  scheduling: () => ({
    schema_version: 1,
    pools: [
      {
        pool: "coding",
        revision: 1,
        tuning: {
          queue_limit: 4,
          wait_ms: 500,
          interactive_bytes: 512,
          interactive_output_tokens: 32,
        },
        max_memory_ratio: 0.9,
        max_kv_ratio: 0,
        queued: 0,
        tokenizing: 0,
        admitted: 0,
        rejected: 0,
        timed_out: 0,
        cancelled: 0,
        replicas: [],
        trace: [],
      },
    ],
  }),
  "capacity-benchmarks": () => ({
    enabled: true,
    running: false,
    cooldown_seconds: 0,
    targets: [
      {
        replica: "coding",
        node: "gpu-lab",
        pool: "coding",
        engine: "vllm",
        model: "qwen",
        max_concurrency: 4,
        max_prompt_bytes: 4096,
        max_output_tokens: 128,
        available_slots: 4,
        ready: true,
      },
    ],
    profiles: [],
    runs: [],
    recommendations: [],
  }),
  maintenance: () => ({
    enabled: true,
    locked: false,
    min_ready_replicas: 1,
    candidates: ["coding", "spare"].map((id) => ({
      replica: id,
      node: "gpu-lab",
      pool: "coding",
      engine: "vllm",
      eligible: true,
      model_count: 1,
    })),
    runs: [
      {
        id: run,
        plan: {
          replicas: ["coding"],
          window_minutes: 30,
          drain_timeout_seconds: 120,
          ready_timeout_seconds: 180,
        },
        state: "awaiting_step",
        created_at: now(),
        expires_at: new Date(Date.now() + 1800000).toISOString(),
        current: 0,
        cancel_requested: false,
        steps: [{ replica: "coding", state: "pending", model_count: 1 }],
        message: "confirm first drain",
      },
    ],
  }),
  configuration: () => ({
    editable: true,
    revision,
    configuration: {
      schema_version: 1,
      pools: { coding: policy },
      replicas: { coding: { weight: 1, max_in_flight: 4 } },
    },
    history: [{ revision, created_at: now(), action: "baseline" }],
    replicas: [{ id: "coding", node: "gpu-lab", pool: "coding", engine: "vllm" }],
  }),
  activation: () => ({
    schema_version: 1,
    targets: [
      {
        id: "coding",
        node: "gpu-lab",
        pool: "coding",
        engine: "vllm",
        model: "qwen",
        replica_state: "active",
        ready: true,
        observed_at: now(),
        exact_model_observed: true,
        idle_observed: true,
        in_flight: 0,
        last_in_pool: true,
        can_start: true,
        can_prepare: true,
        can_verify: true,
        can_activate: true,
        can_rollback: true,
        can_cancel: true,
        run: {
          id: run,
          model: "qwen",
          state: "activated",
          message: "on",
          started_at: now(),
          started_by_wizard: true,
          smoke_passed: true,
        },
      },
    ],
  }),
  operations: () => ({
    enabled: true,
    incidents: [],
    pools: [],
    journal_persistent: true,
    service_operations: [
      {
        id: run,
        source: "console",
        action: "start",
        replica: "coding",
        node: "gpu-lab",
        pool: "coding",
        state: "unknown",
        created_at: now(),
        updated_at: now(),
      },
    ],
  }),
  "model-inventory": () => ({
    inventory: {
      schema_version: 1,
      observed_at: now(),
      available: true,
      truncated: false,
      pools: [{ pool: "coding", registered: 2, observed: 2 }],
      models: [
        {
          pool: "coding",
          model: "qwen",
          replicas: ["coding"],
          engines: ["vllm"],
          eligible_replicas: 1,
          eligible_nodes: 1,
        },
      ],
    },
    providers: [
      {
        name: "coding-pool",
        kind: "pool",
        pool: "coding",
        source: "ui",
        configured: true,
        importable: true,
      },
    ],
    aliases: [],
  }),
};

async function openAs(page: Page, role: "owner" | "admin") {
  const writes: string[] = [];
  await page.route("**/admin/api/me", (route) =>
    route.fulfill({
      json: {
        id: role,
        role,
        email: `${role}@example.test`,
        auth_mode: "disabled",
        can_read_payload: false,
      },
    }),
  );
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const path = new URL(route.request().url()).pathname.split("/infrastructure/")[1];
    if (route.request().method() !== "GET") {
      if (!calculations.includes(path)) writes.push(`${route.request().method()} ${path}`);
      await route.fulfill({ status: 403, body: "owner permission required" });
      return;
    }
    const answer = answers[path];
    await route.fulfill(answer ? { json: answer() } : { status: 503, body: "unavailable" });
  });
  return writes;
}

/** Every page from which an owner can command or change something. */
const pages = [
  "section=nodes",
  "section=nodes&node=gpu-lab&tab=settings",
  "section=models",
  "section=replicas&tab=replicas",
  "section=replicas&tab=routing",
  "section=placement&tab=activate&profile=coding",
  "section=placement&tab=rollout",
  "section=autoscaling&tab=autoscaling",
  "section=autoscaling&tab=scheduling",
  "section=autoscaling&tab=capacity",
  "section=operations&tab=operations",
  "section=operations&tab=maintenance",
  "section=operations&tab=cluster",
  "section=operations&tab=configuration",
];

const harmless = /^(Refresh|Export|Preview|Check again)/;

async function open(page: Page, query: string) {
  await page.goto(`/admin?view=infrastructure&${query}`);
  const main = page.locator("main");
  await expect(main.locator(".panel, section").first()).toBeVisible();
  await page.waitForLoadState("networkidle");
  // Some pages show their commands only after a pool or profile is chosen.
  for (const choice of await main.getByRole("combobox").all())
    if ((await choice.inputValue()) === "") await choice.selectOption({ index: 1 });
  return main.getByRole("button");
}

for (const role of ["owner", "admin"] as const)
  test(`the infrastructure pages offer commands to an owner only: ${role}`, async ({ page }) => {
    const writes = await openAs(page, role);
    for (const query of pages) {
      const names = async () =>
        (await main.getByRole("button").allTextContents()).map((name) => name.trim());
      const main = page.locator("main");
      await open(page, query);
      if (role === "owner") {
        // Without this the check for an admin would pass on a page that shows nothing at all.
        await expect
          .poll(async () => (await names()).filter((name) => !harmless.test(name)), {
            message: query,
          })
          .not.toEqual([]);
        continue;
      }
      const offered = await names();
      for (let i = 0; i < offered.length; i++) {
        const button = (await open(page, query)).nth(i);
        if (!(await button.isEnabled())) continue;
        await button.click();
        const dialog = page.getByRole("dialog");
        if (await dialog.isVisible()) {
          // Say yes to whatever it asks.
          for (const box of await dialog.getByRole("checkbox").all()) await box.check();
          const confirm = dialog.locator("button.primary, button.danger").last();
          if ((await confirm.count()) && (await confirm.isEnabled())) await confirm.click();
        }
        expect(writes, `"${offered[i]}" on ${query}`).toEqual([]);
      }
    }
    expect(writes).toEqual([]);
  });
