import type {
  Checklist,
  ClaimView,
  ReflexionEdge,
  ReflexionReport,
} from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import { type StreamEntity } from "@/lib/stream-items";

export type C4ContractStatus =
  "verified" | "runtime" | "missing" | "divergence" | "declared";

export type ExtendedReflexionEdge = ReflexionEdge & {
  signals?: string[] | null;
  via?: string;
};

export type ExtendedReflexionReport = ReflexionReport & {
  uninstrumented?: ExtendedReflexionEdge[] | null;
};

export type NodeKind =
  | "c4_component"
  | "adr"
  | "openspec"
  | "task"
  | "plan"
  | "diff"
  | "signal"
  | "claim";

export type ContextLayer = "boundary" | "intent" | "work" | "proof" | "signal";

export const ALL_CONTEXT_LAYERS: readonly ContextLayer[] = [
  "boundary",
  "intent",
  "work",
  "proof",
  "signal",
] as const;

export type EpistemicTier = "conflict" | "verified" | "declared" | "inferred";

export type GraphLens = "work" | "architecture";

export type EdgeKind =
  | "c4_depends_on"
  | "c4_divergence"
  | "c4_absence"
  | "implements_capability"
  | "governs_component"
  | "governs_capability"
  | "adr_relates_to"
  | "belongs_to_group"
  | "supersedes_task"
  | "consumes_input"
  | "unblocks"
  | "has_plan"
  | "has_diff"
  | "touches_component"
  | "tests_component"
  | "modifies_capability"
  | "verifies_scenario"
  | "references_adr"
  | "concurrent_touch"
  | "contradicts"
  | "supports"
  | "applies_to"
  | "mentions";

export type SheetTarget =
  | { kind: "c4"; nodeId: string }
  | { kind: "doc"; docQuery: string }
  | { kind: "entity"; code: string }
  | { kind: "spec"; code: string }
  | { kind: "diff"; code: string };

export interface GraphNode {
  id: string;
  kind: NodeKind;
  layer: ContextLayer;
  badge: string;
  title: string;
  subtitle: string;
  tone: "c4" | "l1" | "l2" | "l3" | "l4" | "danger" | "success" | "neutral";
  sheetId: string;
  sheetTarget?: SheetTarget;
  status?: string;
  isPending?: boolean;
  isArchived?: boolean;
  isMaintenanceHub?: boolean;
  level?: "L1" | "L2" | "L3" | "L4";
  risk?: "low" | "medium" | "high";
  lastActivityAt?: string;
  integrity: "trusted" | "untrusted";
  confidentiality: "public" | "private";
  meta?: {
    c4Node?: C4Node;
    doc?: KnowledgeDoc;
    entity?: StreamEntity;
    claim?: ClaimView;
  };
}

export interface GraphEdge {
  id: string;
  from: string;
  to: string;
  kind: EdgeKind;
  forwardLabel: string;
  reverseLabel: string;
  tier: EpistemicTier;
  tone?: "warning" | "danger" | "info" | "neutral";
  reason?: string;
  c4Status?: C4ContractStatus;
  unmediatedAdrBypass?: boolean;
  typescript?: ReflexionEdge["typescript"];
  signals?: string[];
  weight: number;
  provenance: {
    source:
      | "architecture.yaml"
      | "adr_frontmatter"
      | "openspec_spec"
      | "proposal_frontmatter"
      | "reflexion_ast"
      | "postgres_state"
      | "git_proof"
      | "git_oob_watcher"
      | "scenario_evidence"
      | "claim_evidence"
      | "collision_radar"
      | "text_mention";
    locator?: string;
    stale?: boolean;
  };
  integrity: "trusted" | "untrusted";
  confidentiality: "public" | "private";
}

export interface AdrMediationFinding {
  from: string;
  to: string;
  kind: "c4_unmediated" | "spec_orphan" | "work_unmediated";
}

export interface AdrMediationSummary {
  specsTotal: number;
  specsGoverned: number;
  c4LinksTotal: number;
  c4LinksMediated: number;
  unmediatedEdges: number;
  findings: AdrMediationFinding[];
}

export interface RealityGraph {
  nodesById: Map<string, GraphNode>;
  edgesById: Map<string, GraphEdge>;
  adjByNodeId: Map<string, GraphEdge[]>;
  outDegreeByNodeId: Map<string, number>;
  activeDegreeByNodeId: Map<string, number>;
  c4Nodes: C4Node[];
  adrMediation?: AdrMediationSummary;
}

export interface RealityGraphInputs {
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  reflexion?: ReflexionReport | null;
  checklists?: Record<string, Checklist>;
  claims?: ClaimView[];
}

export interface HorizonItem {
  node: GraphNode;
  edge: GraphEdge;
  direction: "forward" | "reverse";
  relationLabel: string;
  hops: 1 | 2;
  viaNode?: GraphNode;
  viaLabel?: string;
  tier: EpistemicTier;
  tone?: GraphEdge["tone"];
  reason?: string;
  c4Status?: C4ContractStatus;
  signals?: string[];
  score: number;
  group: "conflict" | "artifact" | "architecture" | "work";
  previewTail: string[];
  inTrailIndex?: number;
}

export interface ForwardHorizonResult {
  anchorNode: GraphNode | null;
  items: HorizonItem[];
  allItems: HorizonItem[];
  archivedTasks: {
    count: number;
    items: HorizonItem[];
  };
  coveredLayers: ContextLayer[];
  missingLayers: ContextLayer[];
}

export interface LayoutNode {
  node: GraphNode;
  x: number;
  y: number;
  column: number;
  trailNumber?: number; // 1..N if open on desk
  isFocused?: boolean;
  zone: "trail" | "focus" | "hop1" | "hop2" | "layer";
  relationHint?: string;
}

export interface LayoutEdge {
  id: string;
  from: string;
  to: string;
  edge?: GraphEdge;
  forwardLabel: string;
  reverseLabel: string;
  tier: EpistemicTier;
  isSpine?: boolean;
  /** If false, hidden at rest in dense layer maps and revealed immediately on endpoint hover. */
  idleVisible?: boolean;
}

export interface GraphLayoutScene {
  width: number;
  height: number;
  columns: { label: string; x: number; count: number }[];
  nodes: LayoutNode[];
  edges: LayoutEdge[];
  hiddenArchiveCount: number;
}
