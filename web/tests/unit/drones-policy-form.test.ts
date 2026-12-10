import { test } from "node:test";
import assert from "node:assert/strict";
import { formPolicy, policyForm, type CodexPolicy } from "../../src/lib/drones-policy-form.ts";

const policy: CodexPolicy = {
  version: 1,
  sandbox: "workspace-write",
  approvals: "on-request",
  writable_roots: ["D:\shared\libs", "/srv/cache"],
  network: { enabled: true },
  commands: {
    enabled: true,
    rules: [
      {
        prefix: ["git", "push"],
        decision: "forbidden",
        justification: "Push through a pull request.",
      },
      { prefix: ["npm", "install"], decision: "prompt" },
    ],
  },
  web_search: "cached",
  instructions: "Use the house style.",
};

test("a policy comes back unchanged through the form", () => {
  assert.deepEqual(formPolicy(policyForm(policy)), policy);
});

test("folders and prefixes typed as text become lists without blanks", () => {
  const form = policyForm(policy);
  form.writableRoots = "  /a \n\n/b\n";
  form.rules = [{ prefix: "  cargo   publish ", decision: "forbidden", justification: "  " }];
  const saved = formPolicy(form);
  assert.deepEqual(saved.writable_roots, ["/a", "/b"]);
  assert.deepEqual(saved.commands.rules, [{ prefix: ["cargo", "publish"], decision: "forbidden" }]);
});

test("a read-only sandbox sends no folders and no network", () => {
  const form = policyForm(policy);
  form.sandbox = "read-only";
  const saved = formPolicy(form);
  assert.deepEqual(saved.writable_roots, []);
  assert.equal(saved.network.enabled, false);
});
