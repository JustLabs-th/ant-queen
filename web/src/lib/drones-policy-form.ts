// The Drones policy (Codex policy v1, `internal/store/codex_policy.go`) as an Owner edits it in a form. Folders and
// command prefixes are edited as text, so a space or a new line can be typed before the next word; they become
// lists only when the draft is saved. The option lists below are kept by hand in step with `validate` there.

export type CommandDecision = "forbidden" | "prompt" | "allow";

export type CodexPolicy = {
  version: number;
  sandbox: string;
  approvals: string;
  writable_roots: string[];
  network: { enabled: boolean };
  commands: {
    enabled: boolean;
    rules: { prefix: string[]; decision: string; justification?: string }[];
  };
  web_search: string;
  instructions: string;
};

export type PolicyForm = {
  version: number;
  sandbox: string;
  approvals: string;
  writableRoots: string;
  network: boolean;
  commands: boolean;
  rules: { prefix: string; decision: string; justification: string }[];
  webSearch: string;
  instructions: string;
};

export const sandboxes = ["workspace-write", "read-only"];
export const approvalPolicies = ["never", "on-request", "untrusted"];
export const webSearchModes = ["disabled", "cached", "indexed", "live"];
export const commandDecisions: CommandDecision[] = ["forbidden", "prompt", "allow"];

export function policyForm(policy: CodexPolicy): PolicyForm {
  return {
    version: policy.version,
    sandbox: policy.sandbox,
    approvals: policy.approvals,
    writableRoots: policy.writable_roots.join("\n"),
    network: policy.network.enabled,
    commands: policy.commands.enabled,
    rules: policy.commands.rules.map((rule) => ({
      prefix: rule.prefix.join(" "),
      decision: rule.decision,
      justification: rule.justification ?? "",
    })),
    webSearch: policy.web_search,
    instructions: policy.instructions,
  };
}

// A read-only sandbox writes nowhere and has no network, so those values are not sent with it.
export function formPolicy(form: PolicyForm): CodexPolicy {
  const readOnly = form.sandbox === "read-only";
  return {
    version: form.version,
    sandbox: form.sandbox,
    approvals: form.approvals,
    writable_roots: readOnly ? [] : lines(form.writableRoots),
    network: { enabled: !readOnly && form.network },
    commands: {
      enabled: form.commands,
      rules: form.rules.map((rule) => {
        const justification = rule.justification.trim();
        return {
          prefix: rule.prefix.split(/\s+/).filter(Boolean),
          decision: rule.decision,
          ...(justification ? { justification } : {}),
        };
      }),
    },
    web_search: form.webSearch,
    instructions: form.instructions,
  };
}

function lines(text: string): string[] {
  return text
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);
}
