import { test } from "node:test";
import assert from "node:assert/strict";
import { axisMax, metricValues, summarize, type HistoryPoint } from "../../src/lib/history.ts";

const point = (patch: Partial<HistoryPoint>): HistoryPoint => ({
  at: "2026-12-18T10:00:00Z",
  status: "online",
  cpu_pct: null,
  memory_pct: null,
  gpu_pct: null,
  temperature_c: null,
  running_requests: null,
  waiting_requests: null,
  kv_cache_ratio: null,
  generated_tokens_total: null,
  in_flight: null,
  ...patch,
});

test("the KV cache ratio is shown as a percentage and unknown readings stay unknown", () => {
  const values = metricValues([point({ kv_cache_ratio: 0.08 }), point({})], "kv_cache_ratio");
  assert.deepEqual(values, [8, null]);
});

test("zero is a reading, not a missing one", () => {
  assert.deepEqual(metricValues([point({ gpu_pct: 0 })], "gpu_pct"), [0]);
});

test("the latest reading is the newest one even when it is unknown", () => {
  assert.deepEqual(summarize([10, 40, null]), { latest: null, peak: 40, readings: 2 });
});

test("a series with no readings has no peak", () => {
  assert.deepEqual(summarize([null, null]), { latest: null, peak: null, readings: 0 });
  assert.deepEqual(summarize([]), { latest: null, peak: null, readings: 0 });
});

test("the axis top is a round number at or above the highest reading", () => {
  assert.equal(axisMax(0), 1);
  assert.equal(axisMax(0.4), 1);
  assert.equal(axisMax(7), 10);
  assert.equal(axisMax(62), 100);
  assert.equal(axisMax(100), 100);
  assert.equal(axisMax(120), 200);
  assert.equal(axisMax(2300), 2500);
});
