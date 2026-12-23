"use client";
import { MachinesPage } from "./machines";
import { PoolsPage } from "./pools-page";
import { InfrastructureOverview } from "./infrastructure-overview";
import { CapacityManagementPanel } from "./capacity-management";
import { MaintenancePanel } from "./maintenance-management";
import { OperationsPanel } from "./operations-management";
import { RoutingManagementPanel } from "./routing-management";
import { InfrastructureSetupWizard } from "./setup-wizard";
import { ConfigurationManagementPanel } from "./configuration-management";
import { ProductionReadinessPanel } from "./production-readiness";
import { ModelManagementPanel } from "./model-management";
import { PlacementPlannerPanel } from "./placement-planner";
import { ActivationWizardPanel } from "./activation-wizard";
import { RolloutPanel } from "./rollout";
import { AutoscalingPanel } from "./autoscaling";
import { WarmStandbyPanel } from "./warm-standby";
import { WorkloadSchedulingPanel } from "./workload-scheduling";
import { ClusterPanel } from "./cluster-panel";
import { ReplicaPanel } from "./replicas";
import { ServiceOperationsPanel } from "./service-operations";
import { AnalyticsPanel } from "./infrastructure-analytics";

export const infrastructureGroups = [
  { id: "essentials", title: "Essentials" },
  { id: "review", title: "Review and plan" },
  { id: "pools", title: "Managed pools" },
] as const;

export const infrastructureSections = [
  { id: "setup", label: "Guided setup", group: "essentials", ownerOnly: true },
  { id: "nodes", label: "Machines & engines", group: "essentials" },
  { id: "analytics", label: "History & alerts", group: "essentials" },
  { id: "readiness", label: "Production readiness", group: "review" },
  { id: "models", label: "Model management", group: "review" },
  { id: "replicas", label: "Replicas & routing", group: "pools" },
  { id: "placement", label: "Deploy a model", group: "pools" },
  { id: "autoscaling", label: "Scaling & capacity", group: "pools" },
  { id: "operations", label: "Operations & maintenance", group: "pools" },
] as const;

type InfrastructureSection = (typeof infrastructureSections)[number]["id"];

/** Pages that now live inside another page (and which tab of it), so older links still land on their content. */
const mergedSections: Record<string, { section: InfrastructureSection; tab?: string }> = {
  engines: { section: "nodes" },
  routing: { section: "replicas", tab: "routing" },
  activation: { section: "placement", tab: "activate" },
  rollout: { section: "placement", tab: "rollout" },
  scheduling: { section: "autoscaling", tab: "scheduling" },
  capacity: { section: "autoscaling", tab: "capacity" },
  topology: { section: "operations", tab: "cluster" },
  maintenance: { section: "operations", tab: "maintenance" },
  configuration: { section: "operations", tab: "configuration" },
};
export const resolveInfrastructureSection = (id?: string) =>
  (id && mergedSections[id]?.section) || id;
/** The tab an older link meant, when the link does not name one. */
export const legacyInfrastructureTab = (id?: string) => (id ? mergedSections[id]?.tab : undefined);

export function InfrastructurePanel({
  section,
  node,
  tab,
  generation,
  owner,
  onCatalogChange,
  onNavigate,
  onOpenNode,
  onTab,
}: {
  section?: InfrastructureSection;
  node?: string;
  tab?: string;
  generation: number;
  owner: boolean;
  onCatalogChange: () => void;
  onNavigate: (section?: InfrastructureSection) => void;
  onOpenNode: (id?: string) => void;
  onTab: (id: string) => void;
}) {
  const props = { generation, owner };
  switch (section) {
    case "nodes":
      return (
        <MachinesPage
          {...props}
          node={node}
          tab={tab}
          onTab={onTab}
          onOpenNode={onOpenNode}
          onCatalogChange={onCatalogChange}
        />
      );
    case "readiness":
      return <ProductionReadinessPanel generation={generation} />;
    case "models":
      return <ModelManagementPanel {...props} onCatalogChange={onCatalogChange} />;
    case "replicas":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "replicas",
              label: "Replicas",
              hint: "The copies of a model that Queen starts, drains and sends requests to.",
              content: <ReplicaPanel {...props} onCatalogChange={onCatalogChange} />,
            },
            {
              id: "routing",
              label: "Routing",
              hint: "How requests are shared between replicas, and a preview before you change it.",
              content: <RoutingManagementPanel {...props} />,
            },
          ]}
        />
      );
    case "placement":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "plan",
              label: "1 Plan placement",
              hint: "Estimate how much memory a model needs and which machine fits it. Nothing is loaded.",
              content: <PlacementPlannerPanel {...props} />,
            },
            {
              id: "activate",
              label: "2 Activate",
              hint: "Bring a prepared replica into service once Queen has checked that it answers.",
              content: <ActivationWizardPanel {...props} onCatalogChange={onCatalogChange} />,
            },
            {
              id: "rollout",
              label: "3 Canary rollout",
              hint: "Send a small share of requests to a new replica before it takes over.",
              content: <RolloutPanel {...props} />,
            },
          ]}
        />
      );
    case "autoscaling":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "autoscaling",
              label: "Autoscaling",
              hint: "Add or remove standby replicas from routing as load changes.",
              content: <AutoscalingPanel {...props} />,
            },
            {
              id: "standby",
              label: "Warm standby",
              hint: "Which standby replicas are ready, and how much demand is expected next.",
              content: <WarmStandbyPanel />,
            },
            {
              id: "scheduling",
              label: "Scheduling",
              hint: "How requests are queued and prioritised when an engine is busy.",
              content: <WorkloadSchedulingPanel {...props} />,
            },
            {
              id: "capacity",
              label: "Capacity tests",
              hint: "Short synthetic tests that estimate how much load a replica can take.",
              content: <CapacityManagementPanel {...props} />,
            },
          ]}
        />
      );
    case "operations":
      return (
        <PoolsPage
          tab={tab}
          onTab={onTab}
          tabs={[
            {
              id: "operations",
              label: "Operations",
              hint: "Commands sent to machines, incidents and routing health. Nothing restarts or drains by itself.",
              content: (
                <>
                  <ServiceOperationsPanel {...props} />
                  <OperationsPanel {...props} />
                </>
              ),
            },
            {
              id: "maintenance",
              label: "Maintenance",
              hint: "Restart replicas one at a time, each step confirmed by an owner.",
              content: <MaintenancePanel {...props} />,
            },
            {
              id: "cluster",
              label: "Cluster",
              hint: "Which machines serve which pools, and draining one before servicing it.",
              content: <ClusterPanel {...props} />,
            },
            {
              id: "configuration",
              label: "Configuration",
              hint: "Version the live admission settings and roll back to an earlier version.",
              content: <ConfigurationManagementPanel {...props} onChange={onCatalogChange} />,
            },
          ]}
        />
      );
    case "analytics":
      return <AnalyticsPanel generation={generation} />;
    case "setup":
      if (owner)
        return (
          <InfrastructureSetupWizard
            generation={generation}
            onCatalogChange={onCatalogChange}
            onClose={() => onNavigate()}
          />
        );
      return (
        <InfrastructureOverview
          generation={generation}
          owner={owner}
          onNavigate={(next) => onNavigate(next as InfrastructureSection | undefined)}
          onOpenNode={onOpenNode}
        />
      );
    default:
      return (
        <InfrastructureOverview
          generation={generation}
          owner={owner}
          onNavigate={(next) => onNavigate(next as InfrastructureSection | undefined)}
          onOpenNode={onOpenNode}
        />
      );
  }
}
