import { test } from "node:test";
import assert from "node:assert/strict";
import {
  asSentence,
  duration,
  isFinished,
  newRequestKey,
  operationLabel,
  operationTone,
  type ServiceOperation,
} from "../../src/lib/service-operations.ts";

const operation = (patch: Partial<ServiceOperation> = {}): ServiceOperation => ({
  id: "A",
  source: "console",
  action: "start",
  replica: "coding",
  node: "gpu-lab",
  pool: "pool",
  state: "waiting_for_engine",
  created_at: "2026-12-23T10:00:00Z",
  updated_at: "2026-12-23T10:00:05Z",
  ...patch,
});

test("an unknown outcome is still open and is not shown as good or bad", () => {
  assert.equal(isFinished(operation({ state: "unknown" })), false);
  assert.equal(operationTone("unknown"), "running");
  assert.equal(operationLabel("unknown"), "Outcome unknown");
  assert.equal(operationLabel("something new"), "Unknown step");
});

test("time runs until the command ends", () => {
  const now = Date.parse("2026-12-23T10:02:05Z");
  assert.equal(duration(operation(), now), "2 min 5 s");
  assert.equal(duration(operation({ finished_at: "2026-12-23T10:00:07Z" }), now), "7 s");
  assert.equal(duration(operation(), Date.parse("2026-12-23T09:59:00Z")), "0 s");
});

test("a message keeps the names inside it as they are", () => {
  assert.equal(asSentence("model revision r_7 is wrong"), "Model revision r_7 is wrong");
});

test("request keys are new each time and fit what the controller accepts", () => {
  assert.match(newRequestKey(), /^[A-Za-z0-9-]{16,64}$/);
  assert.notEqual(newRequestKey(), newRequestKey());
});
