"use client";
import { useState } from "react";
import { lastReading, startableService, type MachineService } from "@/lib/machines";
import { hrefWith } from "@/lib/url-state";
import { DirectProviderSteps } from "./direct-provider-steps";
import { IdentityReview } from "./identity-review";
import { MachineDetail } from "./machine-detail";
import { MachineGoalChoice, type MachineGoal } from "./machine-goal";
import type { MachineDialog } from "./machine-next-step";
import { startLink } from "./machine-services";
import { MachineTable } from "./machine-table";
import { useCapabilities, useMachines } from "./machines-data";
import { NodeEditor, RemoveNodeDialog, type NodeRecord } from "./node-editor";
import { PageActions } from "./page-actions";
import { PageLink } from "./page-link";
import { ProfileRequirements } from "./profile-requirements";
import { Empty, ErrorNote } from "./ui";

/**
 * Machines & engines. The list shows what each machine is doing and the next thing to do with it; a
 * machine opens on its own page. Both only read: starting and stopping stay on the pages that own them.
 */
export function MachinesPage({
  generation,
  owner,
  node,
  tab,
  onTab,
  onOpenNode,
  onCatalogChange,
}: {
  generation: number;
  owner: boolean;
  node?: string;
  tab?: string;
  onTab: (id: string) => void;
  onOpenNode: (id?: string) => void;
  onCatalogChange: () => void;
}) {
  const [revision, setRevision] = useState(0);
  const { machines, samples, records, registry, engines, telemetryError, registryError } =
    useMachines(generation, revision);
  const { byNode: capabilities, error: capabilityError } = useCapabilities(generation, revision);
  const [editing, setEditing] = useState<NodeRecord | "new" | null>(null);
  const [removing, setRemoving] = useState<NodeRecord | null>(null);
  const [goal, setGoal] = useState<MachineGoal>("monitor");
  const [dialog, setDialog] = useState<{ id: MachineDialog; service?: MachineService } | null>(
    null,
  );
  const [notice, setNotice] = useState("");

  const now = Date.now();
  const canManage = owner && !!registry?.enabled;
  const machine = node ? machines.find((m) => m.id === node) : undefined;
  const record = records.find((r) => r.id === node);
  const canEdit = canManage && record?.source === "registry";
  const startable = node ? startableService(capabilities[node]) : undefined;

  function saved(record: NodeRecord) {
    const added = editing === "new";
    setEditing(null);
    setNotice(`${record.id} saved. Live monitoring updates automatically.`);
    setRevision((n) => n + 1);
    if (!added || goal === "monitor") return;
    onOpenNode(record.id);
    if (goal === "manage") setDialog({ id: "view_profile_requirements" });
  }

  const dialogs = (
    <>
      {editing && canManage && (
        <NodeEditor
          node={editing === "new" ? undefined : editing}
          intro={
            editing === "new" ? <MachineGoalChoice value={goal} onChange={setGoal} /> : undefined
          }
          onClose={() => setEditing(null)}
          onSaved={saved}
        />
      )}
      {removing && (
        <RemoveNodeDialog
          node={removing}
          onClose={() => setRemoving(null)}
          onRemoved={(removed) => {
            setRemoving(null);
            setNotice(`${removed.id} removed from monitoring.`);
            setRevision((n) => n + 1);
            onOpenNode(undefined);
          }}
        />
      )}
      {dialog?.id === "view_profile_requirements" && machine && (
        <ProfileRequirements
          machine={machine}
          gpus={
            lastReading(samples.find((s) => s.id === machine.id))?.reading.gpus.flatMap(
              (g) => g.uuid ?? [],
            ) ?? []
          }
          capabilities={capabilities[machine.id]}
          onClose={() => setDialog(null)}
        />
      )}
      {dialog?.id === "review_identity" && machine && (
        <IdentityReview
          machine={machine}
          record={record}
          onClose={() => setDialog(null)}
          onCheck={
            canEdit
              ? () => {
                  setDialog(null);
                  setEditing(record);
                }
              : undefined
          }
        />
      )}
      {dialog?.id === "move_provider_to_pool" && dialog.service && (
        <DirectProviderSteps service={dialog.service} onClose={() => setDialog(null)} />
      )}
    </>
  );
  const errors = (
    <>
      <ErrorNote error={registryError ? `Node inventory unavailable: ${registryError}` : ""} />
      <ErrorNote
        error={
          capabilityError
            ? `Queen cannot tell what it may do on these machines: ${capabilityError}`
            : ""
        }
      />
    </>
  );

  if (node) {
    return (
      <>
        <PageActions>
          <a
            className="button"
            href={hrefWith({ node: null, tab: null })}
            onClick={(e) => {
              e.preventDefault();
              onOpenNode(undefined);
            }}
          >
            All machines
          </a>
          <button type="button" onClick={() => setRevision((n) => n + 1)}>
            Check again
          </button>
          {startable && (
            <PageLink className="button primary" to={startLink(startable)}>
              Start model
            </PageLink>
          )}
        </PageActions>
        {notice && (
          <p role="status" className="notice">
            {notice}
          </p>
        )}
        {errors}
        {machine ? (
          <MachineDetail
            machine={machine}
            sample={samples.find((s) => s.id === machine.id)}
            capabilities={capabilities[machine.id]}
            telemetryError={telemetryError}
            owner={owner}
            generation={generation}
            now={now}
            tab={tab}
            onTab={onTab}
            onCatalogChange={onCatalogChange}
            onDialog={(id, service) => setDialog({ id, service })}
            onEdit={canEdit ? () => setEditing(record) : undefined}
            onRemove={canEdit ? () => setRemoving(record) : undefined}
          />
        ) : registry || registryError ? (
          <section className="panel">
            <Empty title="That machine is not registered">
              It may have been removed. Go back to all machines to pick another one.
            </Empty>
          </section>
        ) : (
          <p role="status">Loading machine…</p>
        )}
        {dialogs}
      </>
    );
  }

  return (
    <>
      {canManage && (
        <PageActions>
          <button
            type="button"
            className="primary"
            disabled={!!registryError}
            onClick={() => {
              setNotice("");
              setGoal("monitor");
              setEditing("new");
            }}
          >
            Add machine
          </button>
        </PageActions>
      )}
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      {errors}
      <ErrorNote error={telemetryError ? `Node telemetry unavailable: ${telemetryError}` : ""} />
      {registry && !registry.enabled && (
        <p className="hint">
          Node registry is disabled. Set the operator-owned node_registry_path and
          node_registry_cidrs to enable UI-managed nodes. Config-owned nodes remain read-only.
        </p>
      )}
      {!registry && !registryError && (
        <p role="status" className="hint">
          Loading machines…
        </p>
      )}
      {machines.length > 0 && (
        <MachineTable
          now={now}
          rows={machines.map((m) => ({
            machine: m,
            sample: samples.find((s) => s.id === m.id),
            capabilities: capabilities[m.id],
            engines: engines[m.id] ?? [],
          }))}
        />
      )}
      {registry && machines.length === 0 && (
        <section className="panel">
          <Empty title="No machines yet">
            {canManage
              ? "Add the first GPU server with Add machine. You can add engines to it afterwards."
              : "Nothing is being monitored. An owner can add a machine here."}
          </Empty>
        </section>
      )}
      {dialogs}
    </>
  );
}
