import { test } from "node:test";
import assert from "node:assert/strict";
import { reachableAliases } from "../../src/lib/setup-progress.ts";

const aliases = {
  "qwen4-35b": { provider: "spark-qwen4" },
  "SRT-Think": { provider: "vllm" },
  unlisted: { provider: "spark-qwen4" },
};

test("an alias on a registered engine that a policy lists is reachable", () => {
  const policies = [{ allowed_models: ["qwen4-35b", "SRT-Think"] }];
  assert.deepEqual(reachableAliases(aliases, ["spark-qwen4"], policies), ["qwen4-35b"]);
});

test("an alias no policy lists is not reachable, however many policies exist", () => {
  assert.deepEqual(reachableAliases(aliases, ["spark-qwen4"], [{ allowed_models: [] }]), []);
  assert.deepEqual(reachableAliases(aliases, ["spark-qwen4"], []), []);
});

test("a listed alias on a provider that is not a registered engine does not count", () => {
  assert.deepEqual(
    reachableAliases(aliases, ["spark-qwen4"], [{ allowed_models: ["SRT-Think"] }]),
    [],
  );
});

test("aliases from several policies are each listed once, in order", () => {
  const policies = [
    { allowed_models: ["unlisted"] },
    { allowed_models: ["qwen4-35b", "unlisted"] },
  ];
  assert.deepEqual(reachableAliases(aliases, ["spark-qwen4"], policies), ["qwen4-35b", "unlisted"]);
});
