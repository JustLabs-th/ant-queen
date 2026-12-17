import { expect, test } from "@playwright/test";

for (const owner of [true, false]) {
  for (const render of [false, true]) {
    test(
      "workload scheduling " +
        (owner ? "requires explicit queue tuning approval" : "is read-only for Admin") +
        (render ? " with render admission" : " with text tokenization"),
      async ({ page }) => {
        let revision = 1;
        let tuning = {
          queue_limit: 4,
          wait_ms: 500,
          interactive_bytes: 512,
          interactive_output_tokens: 32,
        };
        let writes = 0;
        let qualificationWrites = 0;
        await page.route("**/admin/api/infrastructure/**", async (route) => {
          const req = route.request();
          const path = new URL(req.url()).pathname.split("/infrastructure/")[1];
          let result: unknown = [];
          if (path === "nodes" || path === "node-registry") result = { enabled: true, nodes: [] };
          else if (path === "engine-providers")
            result = { inventory_available: true, nodes: [], kinds: [], engines: [] };
          else if (path === "analytics")
            result = { enabled: false, series: [], alerts: [], benchmarks: [] };
          else if (path === "topology")
            result = { enabled: false, min_ready_replicas: 1, nodes: [] };
          else if (path === "deployment-profiles") result = { enabled: false, profiles: [] };
          else if (path === "scheduling")
            result = {
              schema_version: 1,
              pools: [
                {
                  pool: "coding",
                  revision,
                  tuning,
                  max_memory_ratio: 0.9,
                  max_kv_ratio: 0,
                  queued: 0,
                  tokenizing: 0,
                  ...(render
                    ? {
                        qualification_available: true,
                        qualification_cooldown_seconds: qualificationWrites ? 50 : 0,
                        qualification_routing: {
                          require_passed: true,
                          auto_revalidate: true,
                          replicas: [
                            {
                              replica: "gpu",
                              passed: qualificationWrites > 0,
                              ...(qualificationWrites
                                ? { valid_until: new Date(Date.now() + 900000).toISOString() }
                                : { reason: "reference_not_qualified" }),
                            },
                          ],
                        },
                        qualification: {
                          pool: "coding",
                          model: "model",
                          reference_replica: "gpu",
                          method: "render",
                          source: qualificationWrites ? "manual" : "automatic",
                          revision: 1,
                          state: qualificationWrites ? "passed" : "stale",
                          started_at: new Date().toISOString(),
                          finished_at: new Date().toISOString(),
                          cases: ["inline_image"],
                          results: [
                            {
                              replica: "gpu",
                              state: qualificationWrites ? "passed" : "stale",
                              checks: [
                                {
                                  case: "inline_image",
                                  state: "passed",
                                  input_tokens: 50,
                                  reference_tokens: 50,
                                  context_limit: 8192,
                                },
                              ],
                            },
                          ],
                        },
                      }
                    : {}),
                  token_admission: {
                    reference_replica: "gpu",
                    same_tokenizer_and_template: true,
                    timeout_ms: 2000,
                    ...(render
                      ? {
                          render_chat: {
                            same_renderer_and_processor: true,
                            allow_tools: true,
                            allow_inline_images: true,
                          },
                        }
                      : {}),
                  },
                  admitted: 2,
                  rejected: 0,
                  timed_out: 0,
                  cancelled: 0,
                  replicas: [
                    {
                      id: "gpu",
                      node: "node",
                      engine: "vllm",
                      kind: "gb10",
                      state: "active",
                      capability: {
                        model: "model",
                        max_request_bytes: 4096,
                        max_output_tokens: 512,
                        context_tokens: 8192,
                      },
                      memory_ratio: 0.5,
                    },
                  ],
                  trace: [
                    {
                      at: new Date().toISOString(),
                      model: "model",
                      request_bytes: 100,
                      output_tokens: 20,
                      input_tokens: 50,
                      reference_context_limit: 8192,
                      ...(render
                        ? {
                            count_method: "render",
                            tool_definitions: 2,
                            history_tool_calls: 1,
                            inline_images: 1,
                          }
                        : {}),
                      class: "interactive",
                      outcome: "admitted",
                      selected: "gpu",
                      wait_ms: 0,
                      reasons: [],
                    },
                  ],
                },
              ],
            };
          else if (path === "scheduling/coding/qualification") {
            expect(owner && render).toBe(true);
            expect(req.method()).toBe("POST");
            expect(req.postDataJSON()).toEqual({ revision, acknowledge: true });
            qualificationWrites++;
            result = { accepted: true };
          } else if (path === "scheduling/coding") {
            expect(owner).toBe(true);
            expect(req.method()).toBe("PUT");
            const data = req.postDataJSON();
            expect(data.revision).toBe(revision);
            expect(data.acknowledge).toBe(true);
            tuning = data.tuning;
            revision++;
            writes++;
            result = { accepted: true };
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
        await page.getByRole("link", { name: "Workload scheduling", exact: true }).click();
        const panel = page.getByRole("region", { name: "Workload scheduling" });
        await panel.getByRole("button", { name: "Open workload scheduling" }).click();
        await panel
          .getByRole("combobox", { name: "Scheduling pool", exact: true })
          .selectOption("coding");
        await expect(panel.getByText(/interactive · admitted · gpu/)).toBeVisible();
        await expect(panel.getByText(/Token-aware context · reference gpu/)).toBeVisible();
        await expect(panel.getByText(/50 measured input tokens · 70 total/)).toBeVisible();
        if (render) {
          await expect(panel.getByText(/Full-chat render admission; tools enabled/)).toBeVisible();
          await expect(panel.getByText(/inline PNG\/JPEG enabled/)).toBeVisible();
          await expect(
            panel.getByText(/2 tool definitions · 1 history tool calls · 1 inline images/),
          ).toBeVisible();
        } else {
          await expect(panel.getByText(/Plain text only/)).toBeVisible();
        }
        const qualify = panel.getByRole("button", { name: "Run compatibility check" });
        if (render) {
          const section = panel.getByRole("region", { name: "Engine compatibility" });
          await expect(section.getByText(/Qualification: stale/)).toBeVisible();
          await expect(section.getByText(/Routing requires current qualification/)).toBeVisible();
          await expect(section.getByText(/Automatic revalidation: on/)).toBeVisible();
          await expect(section.getByText(/gpu: not qualified/)).toBeVisible();
          if (owner) {
            await expect(qualify).toBeDisabled();
            await section.getByRole("checkbox", { name: /I approve synthetic probes/ }).check();
            await qualify.click();
            await expect(section.getByText(/Qualification: passed/)).toBeVisible();
            await expect(section.getByText(/gpu: qualified/)).toBeVisible();
            await expect(section.getByText(/Cooldown: 50 s/)).toBeVisible();
            await expect(qualify).toBeDisabled();
            expect(qualificationWrites).toBe(1);
          } else {
            await expect(qualify).toHaveCount(0);
            expect(qualificationWrites).toBe(0);
          }
        } else {
          await expect(qualify).toHaveCount(0);
        }
        const apply = panel.getByRole("button", { name: "Apply queue tuning" });
        if (!owner) {
          await expect(panel.getByText(/Admin observation only/)).toBeVisible();
          await expect(apply).toHaveCount(0);
          expect(writes).toBe(0);
          return;
        }
        await expect(apply).toBeDisabled();
        await panel.getByRole("spinbutton", { name: "Queue slots (0 = no waiting)" }).fill("6");
        await expect(apply).toBeDisabled();
        await panel.getByRole("checkbox", { name: /I authorize/ }).check();
        await apply.click();
        await expect(panel.getByRole("status")).toContainText("Queue tuning accepted");
        await expect(panel.getByText(/Current queue: 6 slots/)).toBeVisible();
        expect(writes).toBe(1);
      },
    );
  }
}
