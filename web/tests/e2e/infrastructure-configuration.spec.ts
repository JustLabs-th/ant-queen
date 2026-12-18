import { expect, test, type Page } from "@playwright/test";

type Snapshot = {
  schema_version: number;
  pools: Record<
    string,
    {
      strategy: string;
      max_in_flight: number;
      max_waiting_requests: number;
      max_kv_cache_ratio: number;
    }
  >;
  replicas: Record<string, { weight: number; max_in_flight: number }>;
};

async function mockConfiguration(page: Page) {
  let revision = "a".repeat(64);
  let snapshot: Snapshot = {
    schema_version: 1,
    pools: {
      coding: {
        strategy: "adaptive",
        max_in_flight: 8,
        max_waiting_requests: 0,
        max_kv_cache_ratio: 0,
      },
    },
    replicas: { spark: { weight: 2, max_in_flight: 4 } },
  };
  const baseline = structuredClone(snapshot);
  const versions = new Map([[revision, baseline]]);
  let history = [{ revision, created_at: new Date().toISOString(), action: "baseline" }];
  let writes = 0;
  let reviewed: { revision: string; configuration: Snapshot; review: string } | null = null;
  function commit(next: Snapshot, action: string) {
    writes++;
    snapshot = structuredClone(next);
    revision = String.fromCharCode(97 + writes).repeat(64);
    versions.set(revision, snapshot);
    history = [{ revision, created_at: new Date().toISOString(), action }, ...history];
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
    else if (path === "configuration" && req.method() === "GET")
      result = {
        editable: true,
        revision,
        configuration: snapshot,
        history,
        replicas: [{ id: "spark", node: "gpu", pool: "coding", engine: "vllm" }],
      };
    else if (path.startsWith("configuration/versions/")) {
      expect(req.method()).toBe("GET");
      result = versions.get(path.split("/").at(-1)!);
    } else if (path === "configuration/preview") {
      const d = req.postDataJSON();
      expect(req.method()).toBe("POST");
      expect(d.revision).toBe(revision);
      if (!d.configuration?.replicas?.spark || d.configuration.replicas.spark.weight < 1) {
        await route.fulfill({ status: 400, body: "invalid replica tuning" });
        return;
      }
      const changes = [];
      for (const field of ["weight", "max_in_flight"] as const) {
        const before = snapshot.replicas.spark[field];
        const after = d.configuration.replicas.spark[field];
        if (before !== after)
          changes.push({
            kind: "replica",
            id: "spark",
            field,
            before: String(before),
            after: String(after),
          });
      }
      reviewed = { revision, configuration: d.configuration, review: "f".repeat(64) };
      result = { revision, review: reviewed.review, changes, warnings: ["Future admissions only"] };
    } else if (path === "configuration" && req.method() === "PUT") {
      const d = req.postDataJSON();
      expect(reviewed).not.toBeNull();
      expect(d).toEqual(reviewed);
      commit(d.configuration, "apply");
      reviewed = null;
      result = { accepted: true };
    } else if (path === "configuration/rollback") {
      expect(req.method()).toBe("POST");
      const d = req.postDataJSON();
      expect(d.revision).toBe(revision);
      expect(d.review).toBe(reviewed?.review);
      const next = versions.get(d.target_revision);
      expect(next).toEqual(reviewed?.configuration);
      commit(next!, "rollback");
      reviewed = null;
      result = { accepted: true };
    } else if (req.method() !== "GET") {
      throw new Error("Unexpected write: " + path);
    }
    await route.fulfill({ json: result });
  });
  return { baseline, writes: () => writes };
}

test("configuration editor validates exact changes, exports, imports and rolls back", async ({
  page,
}) => {
  const fixture = await mockConfiguration(page);
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Operations & maintenance", exact: true }).click();
  const panel = page.getByRole("region", { name: "Infrastructure configuration", exact: true });
  await panel.getByRole("button", { name: "Open configuration manager" }).click();
  await expect(panel.getByText(/Versioned configuration/)).toBeVisible();
  const downloading = page.waitForEvent("download");
  await panel.getByRole("button", { name: "Export current JSON" }).click();
  expect((await downloading).suggestedFilename()).toBe("queen-infrastructure-settings.json");
  await panel.getByRole("button", { name: "Edit admission settings" }).click();
  await panel.getByLabel("spark weight", { exact: true }).fill("5");
  await panel.getByRole("button", { name: "Validate and preview diff" }).click();
  await expect(panel.getByRole("heading", { name: "Validated configuration diff" })).toBeVisible();
  expect(fixture.writes()).toBe(0);
  await panel.getByLabel("spark max replica in-flight").fill("3");
  await expect(panel.getByRole("button", { name: "Apply reviewed configuration" })).toHaveCount(0);
  await panel.getByRole("button", { name: "Validate and preview diff" }).click();
  await panel.getByRole("button", { name: "Apply reviewed configuration" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Apply configuration" }).click();
  await expect(panel.getByText("Configuration applied and versioned.")).toBeVisible();
  await expect(panel.getByText("bbbbbbbbbbbb (current)")).toBeVisible();
  expect(fixture.writes()).toBe(1);

  await panel.getByRole("button", { name: "Import settings JSON" }).click();
  // Invalid imported schema is rejected before any write (mock rejects invalid inventory).
  const importEditor = panel.getByRole("textbox", { name: "Configuration JSON", exact: true });
  const invalidJSON = JSON.stringify({
    ...fixture.baseline,
    replicas: { spark: { weight: 0, max_in_flight: 4 } },
  });
  await importEditor.fill(invalidJSON);
  await panel.getByRole("button", { name: "Validate and preview diff" }).click();
  await expect(panel.getByRole("alert")).toContainText("invalid replica tuning");
  await expect(importEditor).toHaveValue(invalidJSON);
  await expect(importEditor).toBeEnabled();
  expect(fixture.writes()).toBe(1);
  const imported = structuredClone(fixture.baseline);
  imported.replicas.spark.weight = 8;
  await importEditor.fill(JSON.stringify(imported));
  await panel.getByRole("button", { name: "Validate and preview diff" }).click();
  await panel.getByRole("button", { name: "Apply reviewed configuration" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Apply configuration" }).click();
  await expect(panel.getByText("cccccccccccc (current)")).toBeVisible();
  await panel.getByRole("button", { name: "Review rollback to aaaaaaaa" }).click();
  await panel.getByRole("button", { name: "Validate and preview diff" }).click();
  await panel.getByRole("button", { name: "Confirm rollback" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Restore revision" }).click();
  await expect(panel.getByText("Rollback saved as a new revision.")).toBeVisible();
  await expect(panel.getByText("dddddddddddd (current)")).toBeVisible();
  expect(fixture.writes()).toBe(3);
});

test("configuration manager keeps non-owner admins read-only", async ({ page }) => {
  const fixture = await mockConfiguration(page);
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
  await page.goto("/admin");
  await page.getByRole("link", { name: "Infrastructure", exact: true }).click();
  await page.getByRole("link", { name: "Operations & maintenance", exact: true }).click();
  const panel = page.getByRole("region", { name: "Infrastructure configuration", exact: true });
  await panel.getByRole("button", { name: "Open configuration manager" }).click();
  await expect(panel.getByRole("table", { name: "Effective replica settings" })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Export current JSON" })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Edit admission settings" })).toHaveCount(0);
  await expect(panel.getByRole("button", { name: "Import settings JSON" })).toHaveCount(0);
  expect(fixture.writes()).toBe(0);
});
