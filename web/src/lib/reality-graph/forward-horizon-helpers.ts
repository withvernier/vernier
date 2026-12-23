import {
  conflictHeatRank,
  isRecentArchive,
  isStaleClaimState,
  isStaleConflict,
  recencyDecay,
  TIER_WEIGHT,
} from "./rules";
import {
  ALL_CONTEXT_LAYERS,
  type ContextLayer,
  type EpistemicTier,
  type GraphEdge,
  type GraphLens,
  type GraphNode,
  type HorizonItem,
  type NodeKind,
  type RealityGraph,
} from "./types";

export type TrailCoverage = ReturnType<typeof collectTrailCoverage>;
export type CandidateScorer = (
  target: GraphNode,
  edge: GraphEdge,
  hops: 1 | 2,
  viaNode?: GraphNode,
) => number;

export function classifyHorizonGroup(
  node: GraphNode,
  tier: EpistemicTier,
): HorizonItem["group"] {
  if (tier === "conflict") return "conflict";
  if (node.kind === "diff" || node.kind === "plan") return "artifact";
  if (
    node.kind === "c4_component" ||
    node.kind === "adr" ||
    node.kind === "openspec"
  ) {
    return "architecture";
  }
  return "work";
}

function computeUrgencyAndFreshness(node: GraphNode, nowMs: number): number {
  if (node.kind === "c4_component" || node.kind === "openspec") return 1.0;
  if (node.kind === "adr") {
    const st = (node.status || "").toLowerCase();
    if (
      st.includes("supersed") ||
      st.includes("deprecat") ||
      st.includes("reject")
    ) {
      return 0.25;
    }
    if (st.includes("propos") || st.includes("предлож")) return 0.92;
    return 1.0;
  }
  if (node.kind === "claim" || node.kind === "signal") {
    if (node.status === "contradicted" || node.tone === "danger") return 1.55;
    if (isStaleClaimState(node.status)) {
      return 0.38 * recencyDecay(node.lastActivityAt, 7, nowMs);
    }
    if (node.status === "verified") return 1.0;
    return 0.55 * recencyDecay(node.lastActivityAt, 7, nowMs);
  }
  if (node.isPending) {
    return node.level === "L3" || node.level === "L4" ? 1.5 : 1.3;
  }
  if (!node.isArchived) {
    return 1.1;
  }
  const st = (node.status || "").toLowerCase();
  if (st === "evidence_complete" || st === "done" || st === "completed") {
    return 0.45 * recencyDecay(node.lastActivityAt, 14, nowMs);
  }
  return 0.15 * recencyDecay(node.lastActivityAt, 7, nowMs);
}

function computeLensFit(
  node: GraphNode,
  lens: GraphLens,
  tier: EpistemicTier,
): number {
  if (tier === "conflict") return 0.25;
  if (lens === "architecture") {
    if (node.kind === "c4_component") return 0.28;
    if (node.kind === "adr" || node.kind === "openspec") return 0.22;
    if (node.kind === "task" && !node.isArchived) return 0.1;
    if (node.isArchived) return -0.35;
    return 0;
  }
  if (node.kind === "diff" || node.kind === "plan") return 0.25;
  if (node.kind === "task" && !node.isArchived) return 0.18;
  if (node.kind === "openspec") return 0.14;
  if (node.kind === "adr") {
    const isProposed = (node.status || "").toLowerCase().includes("propos");
    return isProposed ? 0.04 : 0.14;
  }
  if (node.kind === "c4_component") return 0.12;
  return 0;
}

export function buildPreviewTail(
  graph: RealityGraph,
  nodeId: string,
  excludeIds: Set<string>,
): string[] {
  const edges = graph.adjByNodeId.get(nodeId) ?? [];
  const ranked: Array<{ badge: string; score: number }> = [];
  const seen = new Set<string>();
  for (const e of edges) {
    if (e.kind === "mentions" || e.integrity === "untrusted") continue;
    const otherId = e.from === nodeId ? e.to : e.from;
    if (excludeIds.has(otherId) || seen.has(otherId)) continue;
    const other = graph.nodesById.get(otherId);
    if (!other || other.isArchived) continue;
    seen.add(otherId);
    ranked.push({
      badge: other.badge.replace(/^C4 · /, ""),
      score:
        TIER_WEIGHT[e.tier] * e.weight +
        (other.kind === "c4_component" ? 0.2 : 0),
    });
  }
  ranked.sort((a, b) => b.score - a.score);
  return ranked.slice(0, 3).map((r) => r.badge);
}

export function collectTrailCoverage(
  graph: RealityGraph,
  openTrailNodeIds: string[],
  anchorNode: GraphNode | null,
) {
  const openTrailIndex = new Map<string, number>();
  const coveredLayerSet = new Set<ContextLayer>();
  const coveredKinds = new Set<NodeKind>();
  openTrailNodeIds.forEach((id, idx) => {
    openTrailIndex.set(id, idx);
    const n = graph.nodesById.get(id);
    if (n) {
      coveredLayerSet.add(n.layer);
      coveredKinds.add(n.kind);
    }
  });
  if (anchorNode) {
    coveredLayerSet.add(anchorNode.layer);
    coveredKinds.add(anchorNode.kind);
  }

  const coveredLayers = Array.from(coveredLayerSet);
  const missingLayers = ALL_CONTEXT_LAYERS.filter(
    (l) => !coveredLayerSet.has(l),
  );
  return {
    openTrailIndex,
    coveredLayerSet,
    coveredKinds,
    coveredLayers,
    missingLayers,
  };
}

export function scoreHorizonCandidate(
  graph: RealityGraph,
  { openTrailIndex, coveredLayerSet, coveredKinds }: TrailCoverage,
  lens: GraphLens,
  nowMs: number,
  target: GraphNode,
  edge: GraphEdge,
  hops: 1 | 2,
  viaNode?: GraphNode,
): number {
  const epistemic =
    edge.kind === "mentions"
      ? 0.35
      : edge.tier === "conflict" && isStaleConflict(target, edge)
        ? 0.55
        : TIER_WEIGHT[edge.tier];
  const hopFactor = hops === 1 ? 1.0 : 0.62;
  let specificity = Math.max(0.25, Math.min(1, edge.weight));
  if (viaNode) {
    const deg = graph.activeDegreeByNodeId.get(viaNode.id) ?? 1;
    specificity *= 1 / Math.log2(2 + Math.max(1, deg));
  }
  let urgency = computeUrgencyAndFreshness(target, nowMs);
  const targetOutDeg = graph.outDegreeByNodeId.get(target.id) ?? 0;
  if (
    (target.kind === "task" ||
      target.kind === "plan" ||
      target.kind === "diff") &&
    (target.isMaintenanceHub || targetOutDeg > 15)
  ) {
    urgency *= 0.15;
  }
  const layerGain = !coveredLayerSet.has(target.layer)
    ? 0.35
    : !coveredKinds.has(target.kind)
      ? 0.1
      : 0;
  const lensFit = computeLensFit(target, lens, edge.tier);
  const openPenalty = openTrailIndex.has(target.id) ? 0.55 : 1.0;

  return (
    epistemic *
    hopFactor *
    specificity *
    urgency *
    Math.max(0.2, 1 + layerGain + lensFit) *
    openPenalty
  );
}

function isWeakMentionCandidate(candidate: HorizonItem): boolean {
  return candidate.tier === "inferred" || candidate.edge.kind === "mentions";
}

function isTrustedStructuralCandidate(candidate: HorizonItem): boolean {
  return (
    !isWeakMentionCandidate(candidate) && candidate.edge.integrity === "trusted"
  );
}

export function isStrongDirectCandidate(
  candidate: HorizonItem | undefined,
): boolean {
  return Boolean(
    candidate && candidate.hops === 1 && !isWeakMentionCandidate(candidate),
  );
}

export function keepBestCandidate(
  candidates: Map<string, HorizonItem>,
  item: HorizonItem,
): void {
  const previous = candidates.get(item.node.id);
  if (!previous) {
    candidates.set(item.node.id, item);
    return;
  }
  // A trusted structural bridge always supersedes a weak text mention or inferred link.
  if (isWeakMentionCandidate(previous) && isTrustedStructuralCandidate(item)) {
    candidates.set(item.node.id, item);
    return;
  }
  if (isTrustedStructuralCandidate(previous) && isWeakMentionCandidate(item)) {
    return;
  }
  if (item.score > previous.score) {
    candidates.set(item.node.id, item);
  }
}

export function partitionHorizon(
  items: Iterable<HorizonItem>,
  lens: GraphLens,
  nowMs: number,
) {
  const allSorted = Array.from(items).sort((a, b) => {
    const aIsConflictOrStale =
      a.tier === "conflict" || isStaleClaimState(a.node.status);
    const bIsConflictOrStale =
      b.tier === "conflict" || isStaleClaimState(b.node.status);
    if (aIsConflictOrStale && bIsConflictOrStale) {
      const heatDiff =
        conflictHeatRank(b.node, b.edge) - conflictHeatRank(a.node, a.edge);
      if (heatDiff !== 0) return heatDiff;
    }
    return b.score - a.score;
  });

  const primaryPool: HorizonItem[] = [];
  const archivedItems: HorizonItem[] = [];
  let recentArchivedKept = 0;

  for (const item of allSorted) {
    const isArchivedWork =
      item.node.isArchived &&
      (item.node.kind === "task" ||
        item.node.kind === "diff" ||
        item.node.kind === "plan");
    if (
      isArchivedWork &&
      item.tier !== "conflict" &&
      item.inTrailIndex === undefined
    ) {
      const keepRecent =
        lens === "work" &&
        recentArchivedKept < 2 &&
        item.edge.kind !== "mentions" &&
        isRecentArchive(item.node.lastActivityAt, 14, nowMs);
      if (keepRecent) {
        recentArchivedKept += 1;
        primaryPool.push(item);
      } else {
        archivedItems.push(item);
      }
    } else {
      primaryPool.push(item);
    }
  }

  return { primaryPool, archivedItems };
}
