import { test } from "node:test";
import assert from "node:assert/strict";
import { aliasesFor, needsAttention, statusLabels } from "../../src/lib/model-inventory.ts";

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
