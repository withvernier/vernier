export { normalizeSpecSlug } from "@/lib/nav-graph";
export type {
  AdrMediationFinding, AdrMediationSummary,
  C4ContractStatus, NodeKind, ContextLayer, EpistemicTier, GraphLens, EdgeKind, SheetTarget,
  GraphNode, GraphEdge, RealityGraph, RealityGraphInputs, HorizonItem, ForwardHorizonResult,
  LayoutNode, LayoutEdge, GraphLayoutScene,
} from "./reality-graph/types";
export {
  nodeLayerForKind, defaultLensForNode, classifyUnobservedC4Relation, sheetToGraphNodeId,
} from "./reality-graph/rules";
export { buildRealityGraph } from "./reality-graph/build-graph";
export { selectForwardHorizon } from "./reality-graph/forward-horizon";
export { selectEgoGraph } from "./reality-graph/ego-layout";
export { selectStratifiedGraph } from "./reality-graph/stratified-layout";
export { extractAffectedPlanContext } from "./reality-graph/affected-plan";
export type {
  AffectedC4Item, AffectedSpecItem, AffectedAdrItem, AffectedPlanContext,
} from "./reality-graph/affected-plan";
export {
  ALL_NODE_KINDS,
  KIND_LENS_PRESETS,
  buildC4RelationGraph,
  buildRouteStepBadges,
  collectRouteEdgeMatches,
  computeReachability,
  filterByKindLens,
  findShortestRoute,
} from "./reality-graph/query";
export type {
  KindLensPresetId,
  KindLensResult,
  ReachDirection,
  ReachabilityResult,
  RouteProbeResult,
} from "./reality-graph/query";
