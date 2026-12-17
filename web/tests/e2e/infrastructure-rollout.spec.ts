import { expect, test } from "@playwright/test";

for (const owner of [true, false]) {
  test(
    "canary rollout " +
      (owner ? "requires acknowledgement and gates progress" : "is read-only for admins"),
    async ({ page }) => {
      const id = "A".repeat(26);
      const plan = {
        min_samples: 5,
        min_stage_seconds: 30,
        max_error_percent: 5,
        max_latency_ratio: 1.5,
        window_minutes: 30,
      };
      let state = owner ? "none" : "running";
      let qualified = false;
      let passed = false;
      let index = 0;
      const actions: string[] = [];
      const stage = () => ({
        percent: qualified ? [5, 10, 25, 50][index] : 0,
        started_at: new Date().toISOString(),
        elapsed_seconds: passed ? 31 : 1,
        baseline: {
          admitted: 95,
          success: 95,
          errors: 0,
          caller_cancelled: 0,
          error_percent: 0,
          mean_header_ms: 25,
          outcomes_per_second: 3,
        },
        canary: {
          admitted: 5,
          success: 5,
          errors: 0,
          caller_cancelled: 0,
          error_percent: 0,
          mean_header_ms: 30,
          outcomes_per_second: 0.16,
        },
      });
      const target = () => ({
        id: "coding-gpu",
        node: "gpu",
        pool: "coding",
        engine: "vllm",
        model: "qwen/coder",
        replica_state: state === "running" && qualified ? "active" : "drained",
        in_flight: 0,
        can_start: state === "none",
        run:
          state === "none"
            ? undefined
            : {
                id,
                model: "qwen/coder",
                state,
                message: state === "rolled_back" ? "Candidate safely drained" : "Canary active",
                plan,
                qualification: {
                  replica: "coding-gpu",
                  state: state === "rolled_back" ? "cancelled" : qualified ? "passed" : "pending",
                  requested_at: new Date().toISOString(),
                },
                expires_at: new Date(Date.now() + 1800000).toISOString(),
                stage_index: index,
                stage: stage(),
                history: [],
                can_advance: state === "running" && passed && index < 3,
                can_promote: state === "running" && passed && index === 3,
                gate_reason: passed ? "" : "minimum observation duration not reached",
              },
      });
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
        else if (path === "rollouts") result = { schema_version: 1, targets: [target()] };
        else if (path.startsWith("rollouts/coding-gpu/")) {
          expect(owner).toBe(true);
          expect(req.method()).toBe("POST");
          const action = path.split("/").at(-1)!;
          actions.push(action);
          expect(req.postDataJSON()).toEqual(
            action === "start" ? { acknowledge: true, plan } : { acknowledge: true, run_id: id },
          );
          if (action === "start") state = "running";
          else if (action === "advance") {
            expect(passed).toBe(true);
            index++;
          } else if (action === "rollback") state = "rolled_back";
          else throw new Error("Unexpected action " + action);
          result = target();
        } else if (req.method() !== "GET") throw new Error("Unexpected mutation " + path);
        await route.fulfill({ json: result });
      });
      if (!owner)
        await page.route("**/admin/api/me", (route) =>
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
      await page.goto("/admin");
      await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
      await page.getByRole("link", { name: "Canary rollout", exact: true }).click();
      const panel = page.getByRole("region", { name: "Model canary rollout" });
      await panel.getByRole("button", { name: "Open canary rollout" }).click();
      await panel.getByRole("combobox", { name: "Canary profile" }).selectOption("coding-gpu");
      const review = panel.getByRole("region", { name: "Canary review" });
      const start = review.getByRole("button", { name: "Start 5% canary" });
      if (!owner) {
        await expect(panel.getByText(/Admin observation only/)).toBeVisible();
        await expect(start).toHaveCount(0);
        await expect(review.getByText("coding-gpu: pending")).toBeVisible();
        expect(actions).toHaveLength(0);
        return;
      }
      const ack = review.getByRole("checkbox", { name: /I acknowledge/ });
      await expect(start).toBeDisabled();
      await ack.check();
      await start.click();
      const advance = review.getByRole("button", { name: "Advance traffic stage" });
      await expect(review.getByText("coding-gpu: pending")).toBeVisible();
      await expect(review.getByText(/Replica remains drained/)).toBeVisible();
      await expect(advance).toBeDisabled();
      qualified = true;
      await panel.getByRole("button", { name: "Refresh rollout status" }).click();
      await expect(review.getByText("coding-gpu: passed")).toBeVisible();
      await expect(review.getByText("Actual canary admissions: 5.0% / 5% cap")).toBeVisible();
      await ack.check();
      await expect(advance).toBeDisabled();
      passed = true;
      await panel.getByRole("button", { name: "Refresh rollout status" }).click();
      await expect(
        review.getByText("Stage passed; Owner may authorize the next action."),
      ).toBeVisible();
      await ack.check();
      await advance.click();
      await expect(review.getByRole("heading", { name: /Stage 2\/4 · 10% cap/ })).toBeVisible();
      await expect(
        review.getByRole("button", { name: "Promote to normal routing" }),
      ).toBeDisabled();
      await ack.check();
      await review.getByRole("button", { name: "Rollback canary (drain)" }).click();
      await expect(review.getByRole("heading", { name: /rolled_back/ })).toBeVisible();
      expect(actions).toEqual(["start", "advance", "rollback"]);
    },
  );
}
