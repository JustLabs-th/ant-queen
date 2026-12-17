import { expect, test, type Page } from "@playwright/test";

async function mockActivation(page: Page, owner: boolean) {
  const models = ["qwen/coder"];
  const id = "A".repeat(26);
  let state = "not_started";
  let verifies = 0;
  const actions: string[] = [];
  function target() {
    const run =
      state === "not_started"
        ? undefined
        : {
            id,
            model: models[0],
            state,
            message:
              state === "verification_failed"
                ? "synthetic inference failed"
                : state === "verified"
                  ? "Smoke test passed; confirm routing separately"
                  : state === "activated"
                    ? "Verified routing enabled"
                    : state === "routing_drained"
                      ? "Routing drained; engine remains running"
                      : "Start complete; traffic stays drained",
            started_at: new Date().toISOString(),
            started_by_wizard: true,
            smoke_passed: ["verified", "activated", "routing_drained"].includes(state),
            ...(state === "verified"
              ? { verified_at: new Date().toISOString(), smoke_latency_ms: 25 }
              : {}),
          };
    return {
      id: "coding-gpu",
      node: "gpu",
      pool: "coding",
      engine: "vllm",
      model: models[0],
      replica_state: state === "activated" ? "active" : "drained",
      ready: state !== "not_started",
      observed_at: new Date().toISOString(),
      exact_model_observed: state !== "not_started",
      idle_observed: state !== "not_started",
      in_flight: 0,
      can_start: state === "not_started",
      can_prepare: state === "not_started",
      can_verify: ["awaiting_verification", "verification_failed", "verified"].includes(state),
      can_activate: state === "verified",
      can_rollback: [
        "awaiting_verification",
        "verification_failed",
        "verified",
        "activated",
      ].includes(state),
      can_cancel: ["awaiting_verification", "verification_failed", "verified"].includes(state),
      run,
    };
  }
  await page.route("**/admin/api/infrastructure/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
    let result: unknown = [];
    if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
    else if (path === "engine-providers")
      result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
    else if (path === "analytics")
      result = { enabled: false, series: [], alerts: [], benchmarks: [] };
    else if (path === "topology") result = { enabled: false, min_ready_replicas: 1, nodes: [] };
    else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
    else if (path === "activation") {
      expect(req.method()).toBe("GET");
      result = { schema_version: 1, targets: [target()] };
    } else if (path.startsWith("activation/coding-gpu/")) {
      expect(owner).toBeTruthy();
      expect(req.method()).toBe("POST");
      const action = path.split("/").at(-1)!;
      expect(req.postDataJSON()).toEqual(
        action === "start" ? { acknowledge: true } : { acknowledge: true, run_id: id },
      );
      actions.push(action);
      if (action === "start") state = "awaiting_verification";
      else if (action === "verify") {
        verifies++;
        state = verifies === 1 ? "verification_failed" : "verified";
      } else if (action === "activate") {
        expect(state).toBe("verified");
        state = "activated";
      } else if (action === "rollback") {
        expect(state).toBe("activated");
        state = "routing_drained";
      } else throw new Error("Unexpected action " + action);
      result = target();
    } else if (req.method() !== "GET") throw new Error("Unexpected mutation " + path);
    await route.fulfill({ json: result });
  });
  if (!owner)
    await page.route("**/admin/api/me", async (route) =>
      route.fulfill({
        json: {
          id: "admin",
          role: "admin",
          email: "admin@example.test",
          auth_mode: "disabled",
          can_read_payload: false,
        },
      }),
    );
  return actions;
}

for (const owner of [true, false]) {
  test(
    "activation wizard " +
      (owner
        ? "verifies before routing and drains for rollback"
        : "admin observes without mutations"),
    async ({ page }) => {
      const actions = await mockActivation(page, owner);
      await page.goto("/admin");
      await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
      await page.getByRole("link", { name: "Model activation", exact: true }).click();
      const panel = page.getByRole("region", { name: "Model activation wizard" });
      await panel.getByRole("button", { name: "Open activation wizard" }).click();
      await panel
        .getByRole("combobox", { name: "Activation profile", exact: true })
        .selectOption("coding-gpu");
      const review = panel.getByRole("region", { name: "Activation review" });
      await expect(review.getByText("vllm / qwen/coder", { exact: true })).toBeVisible();
      const enable = review.getByRole("button", { name: "Enable verified routing", exact: true });
      if (!owner) {
        await expect(panel.getByText(/Admin observation only/)).toBeVisible();
        await expect(enable).toHaveCount(0);
        expect(actions).toHaveLength(0);
        return;
      }
      const ack = review.getByRole("checkbox", { name: /I reviewed the current profile/ });
      async function click(label: string) {
        const button = review.getByRole("button", { name: label, exact: true });
        await expect(button).toBeDisabled();
        await ack.check();
        await expect(button).toBeEnabled();
        await button.click();
      }
      await click("Start model (keep drained)");
      await expect(review.getByText("awaiting verification", { exact: true })).toBeVisible();
      await click("Verify health and run smoke test");
      await expect(review.getByText("verification failed", { exact: true })).toBeVisible();
      await expect(enable).toBeDisabled();
      await click("Verify health and run smoke test");
      await expect(review.getByText("verified", { exact: true })).toBeVisible();
      await expect(review.getByText("Passed · 25 ms", { exact: true })).toBeVisible();
      await click("Enable verified routing");
      await expect(review.getByText("activated", { exact: true })).toBeVisible();
      await click("Rollback routing (drain)");
      await expect(review.getByText("routing drained", { exact: true })).toBeVisible();
      expect(actions).toEqual(["start", "verify", "verify", "activate", "rollback"]);
    },
  );
}
