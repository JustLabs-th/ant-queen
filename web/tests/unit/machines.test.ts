import { test } from "node:test";
import assert from "node:assert/strict";
import {
  age,
  lastReading,
  machineState,
  machineTraffic,
  matchesFilter,
  memoryLines,
  profileRequest,
  seenText,
  shortUUID,
  startableService,
  type MachineCapabilities,
  type MachineSample,
  type MachineService,
} from "../../src/lib/machines.ts";

const now = Date.parse("2026-12-23T10:00:00Z");
const ago = (seconds: number) => new Date(now - seconds * 1000).toISOString();
const reading = (status: string, seconds = 8, kind: "gb10" | "nvidia" = "nvidia") => ({
  kind,
  status,
  observed_at: ago(seconds),
  memory_used_mib: 72 * 1024,
  memory_total_mib: 128 * 1024,
  gpus: [
    { index: 1, memory_used_mib: 3 * 1024, memory_total_mib: 24 * 1024 },
    { memory_used_mib: null, memory_total_mib: null },
  ],
});
const service = (patch: Partial<MachineService> = {}): MachineService => ({
  id: "coding-small",
  source: "fleet",
  pool: "coding",
  engine: "vllm",
  profile: true,
  registered: true,
  managed: true,
  status: "stopped",
  traffic: "off",
  models: ["Qwen-8B"],
  in_flight: 0,
  idle_known: false,
  actions: { start: { allowed: true } },
  ...patch,
});
const can = (...services: MachineService[]): MachineCapabilities => ({
  node_id: "gpu-lab",
  mode: "managed",
  checked_at: ago(1),
  services,
  checks: [],
  actions: {},
});

test("unified memory is one shared amount and discrete memory is listed per card", () => {
  assert.deepEqual(memoryLines(reading("online", 8, "gb10")), ["Shared 72 / 128 GiB"]);
  assert.deepEqual(memoryLines(reading("online")), ["GPU 1 · 3 / 24 GiB", "GPU 1 · Unknown"]);
});

test("a machine that was never read is unknown, not zero", () => {
  assert.deepEqual(memoryLines(undefined), ["Unknown"]);
  assert.deepEqual(memoryLines({ ...reading("pending"), gpus: [] }), ["Unknown"]);
  assert.equal(seenText(reading("offline"), now), "Never read");
});

test("a machine that dropped out keeps its last readings and says how old they are", () => {
  const offline: MachineSample = {
    ...reading("offline", 1),
    gpus: [],
    last: reading("online", 720),
  };
  assert.equal(lastReading(reading("stale"))?.stale, true);
  assert.equal(seenText(offline, now), "Stale · last seen 12 min ago");
  assert.equal(memoryLines(offline)[0], "GPU 1 · 3 / 24 GiB");
  assert.equal(seenText(reading("stale", 60), now), "Stale · last seen 1 min ago");
  assert.equal(seenText(reading("online"), now), "Read 8s ago");
});

test("an age never goes negative when the clocks differ", () => {
  assert.equal(age(ago(-30), now), "0s ago");
  assert.equal(age("not a date", now), "at an unknown time");
});

test("connection problems outrank everything else that is known", () => {
  const serving = can(service({ status: "running", traffic: "serving" }));
  assert.equal(machineState(reading("online"), serving), "serving");
  assert.equal(machineState(reading("offline"), serving), "attention");
  assert.equal(machineState(reading("stale"), serving), "attention");
  assert.equal(machineState(reading("online"), can(service())), "ready");
  assert.equal(
    machineState(reading("online"), can(service({ error: "script failed" }))),
    "attention",
  );
  assert.equal(machineState(reading("online"), can()), "idle");
  assert.equal(machineState(reading("online"), undefined), "idle");
});

test("start is offered only when the controller allows it and the service is not running", () => {
  assert.equal(startableService(can(service()))?.id, "coding-small");
  assert.equal(startableService(can(service({ status: "running" }))), undefined);
  assert.equal(
    startableService(can(service({ actions: { start: { allowed: false } } }))),
    undefined,
  );
  assert.equal(startableService(undefined), undefined);
});

test("traffic is unknown without an answer and off without a service", () => {
  assert.equal(machineTraffic(undefined), "unknown");
  assert.equal(machineTraffic(can()), "off");
  assert.equal(machineTraffic(can(service(), service({ traffic: "draining" }))), "draining");
});

test("filters match the machine, its models, its state and its pool", () => {
  const machine = { id: "gpu-lab", host: "192.0.2.10" };
  const match = (text: string, state = "", pool = "") =>
    matchesFilter(machine, can(service()), "ready", { text, state, pool });
  assert.ok(match("") && match("qwen") && match(" GPU ") && match("192.0.2", "ready", "coding"));
  assert.ok(!match("other") && !match("", "serving") && !match("", "", "vision"));
});

test("the operator request carries the tested port and marks what only the operator knows", () => {
  const machine = { id: "gpu-lab", kind: "nvidia", host: "192.0.2.10", port: 2222, user: "queen" };
  const request = JSON.parse(profileRequest(machine));
  assert.equal(request.nodes[0].ssh_port, 2222);
  assert.equal(request.deployment_profiles[0].node, "gpu-lab");
  assert.match(request.deployment_profiles[0].start_script, /^<.*>$/);
  assert.deepEqual(request.deployment_profiles[0].devices, ["<GPU UUID>"]);
  assert.deepEqual(
    JSON.parse(profileRequest({ ...machine, gpus: ["GPU-a"] })).deployment_profiles[0].devices,
    ["GPU-a"],
  );
  assert.equal(JSON.parse(profileRequest({ ...machine, port: 22 })).nodes[0].ssh_port, undefined);
});

test("a long UUID is shortened", () => {
  assert.equal(shortUUID("GPU-5b7f1c3e-1111-2222-3333-444455556666"), "GPU-5b7f1c3e…");
});
