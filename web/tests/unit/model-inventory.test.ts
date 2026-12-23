import { test } from "node:test";
import assert from "node:assert/strict";
import type { Model } from "../../src/lib/api.ts";
import {
  aliasesFor,
  needsAttention,
  publicationOf,
  statusLabels,
} from "../../src/lib/model-inventory.ts";

test("a broken mapping needs attention but an unchecked or unverified one does not", () => {
  for (const status of ["not_eligible", "not_advertised", "pool_missing", "credential_missing"])
    assert.equal(needsAttention(status), true, status);
  for (const status of ["eligible", "unknown", "unverified", "route_unverified"])
    assert.equal(needsAttention(status), false, status);
});

test("every status the controller can send has a plain label", () => {
  for (const status of ["eligible", "unknown", "pool_missing", "route_unverified"])
    assert.ok(statusLabels[status], status);
});

test("a model that already has an alias is found by provider and exact id", () => {
  const aliases = [
    { name: "qwen4-35b", model: { provider: "spark-qwen4", model: "Qwen4-35B-FP8" } },
    { name: "other", model: { provider: "elsewhere", model: "Qwen4-35B-FP8" } },
    { name: "second", model: { provider: "spark-qwen4", model: "Qwen4-35B-FP8" } },
  ];
  assert.deepEqual(aliasesFor(aliases, "spark-qwen4", "Qwen4-35B-FP8"), ["qwen4-35b", "second"]);
  assert.deepEqual(aliasesFor(aliases, "spark-qwen4", "Other-Model"), []);
});

test("publishing reuses what the gateway already has for the pool", () => {
  const provider = { source: "ui", configured: true };
  const view = {
    providers: [
      { ...provider, name: "broken", kind: "pool" as const, pool: "coding", importable: false },
      { ...provider, name: "good", kind: "pool" as const, pool: "coding", importable: true },
      { ...provider, name: "other", kind: "pool" as const, pool: "vision", importable: true },
      { ...provider, name: "direct", kind: "external" as const, importable: false },
    ],
    aliases: [
      { name: "a", model: { provider: "good", model: "m" } as Model, status: "", pool: "coding" },
      { name: "b", model: { provider: "good", model: "n" } as Model, status: "", pool: "coding" },
      { name: "c", model: { provider: "direct", model: "m" } as Model, status: "" },
    ],
  };
  assert.deepEqual(publicationOf(view, "coding", "m"), {
    providers: ["broken", "good"],
    usable: "good",
    aliases: ["a"],
  });
  assert.equal(publicationOf(view, "empty", "m").usable, undefined);
});
