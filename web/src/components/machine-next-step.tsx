"use client";
import type { ParamPatch } from "@/lib/url-state";
import { PageLink } from "./page-link";

/** Steps that need explaining before anyone acts open a dialog on the machine's own page. */
const dialogs = {
  view_profile_requirements: "View requirements",
  review_identity: "Review identity",
  move_provider_to_pool: "Move provider to pool",
} as const;
export type MachineDialog = keyof typeof dialogs;

/** Steps that another page already covers. */
const links: Record<string, { label: string; to: ParamPatch }> = {
  register_profile: { label: "Register profile", to: { section: "replicas", tab: "replicas" } },
  drain_first: { label: "Open replicas", to: { section: "replicas", tab: "replicas" } },
  open_operations: { label: "Open maintenance", to: { section: "operations", tab: "maintenance" } },
  open_deployments: { label: "Open activation", to: { section: "placement", tab: "activate" } },
  open_service_operations: {
    label: "Follow the command",
    to: { section: "operations", tab: "operations" },
  },
  choose_another_profile: {
    label: "Choose another profile",
    to: { section: "replicas", tab: "replicas" },
  },
  review_capacity: { label: "Review capacity", to: { section: "autoscaling", tab: "autoscaling" } },
  check_metrics: { label: "Check metrics", to: { section: "replicas", tab: "replicas" } },
};

const isDialog = (next: string): next is MachineDialog => next in dialogs;

/** The way out of a refusal, or nothing when waiting or reading the message is all there is to do. */
export function MachineNextStep({
  next,
  onDialog,
}: {
  next?: string;
  onDialog: (dialog: MachineDialog) => void;
}) {
  if (!next) return null;
  if (isDialog(next))
    return (
      <button type="button" className="text-link" onClick={() => onDialog(next)}>
        {dialogs[next]}
      </button>
    );
  const link = links[next];
  return link ? (
    <PageLink className="text-link" to={{ ...link.to, node: null }}>
      {link.label}
    </PageLink>
  ) : null;
}
