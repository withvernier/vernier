import {
  type NodeKind,
  type ContextLayer,
  type EpistemicTier,
  type GraphLens,
  type GraphNode,
  type GraphEdge,
  type RealityGraph,
  type HorizonItem,
  type ForwardHorizonResult,
} from "./types";
import {
  TIER_WEIGHT,
  isStaleClaimState,
  isStaleConflict,
  conflictHeatRank,
  recencyDecay,
  isRecentArchive,
} from "./rules";
import {
  collectAdrMediatedSpecBridges,
  isBridgeAllowed,
} from "./horizon-bridges";

function classifyHorizonGroup(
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
    )
      return 0.25;
    if (st.includes("propos") || st.includes("предлож")) return 0.92;
    return 1.0;
  }
  if (node.kind === "claim" || node.kind === "signal") {
    if (node.status === "contradicted" || node.tone === "danger") return 1.55;
    if (isStaleClaimState(node.status))
      return 0.38 * recencyDecay(node.lastActivityAt, 7, nowMs);
    if (node.status === "verified") return 1.0;
    return 0.55 * recencyDecay(node.lastActivityAt, 7, nowMs);
  }
  // Task / Plan / Diff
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
  // Work lens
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

function buildPreviewTail(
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

type TrailCoverage = ReturnType<typeof collectTrailCoverage>;
type CandidateScorer = (
  target: GraphNode,
  edge: GraphEdge,
  hops: 1 | 2,
  viaNode?: GraphNode,
) => number;

function collectTrailCoverage(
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

  const allLayers: ContextLayer[] = ["boundary", "intent", "work", "proof"];
  const coveredLayers = Array.from(coveredLayerSet);
  const missingLayers = allLayers.filter((l) => !coveredLayerSet.has(l));
  return {
    openTrailIndex,
    coveredLayerSet,
    coveredKinds,
    coveredLayers,
    missingLayers,
  };
}

function scoreHorizonCandidate(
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
  // Hub suppression for maintenance aggregators (VRN-212, VRN-259, out-degree > 15)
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

function collectDirectCandidates(
  graph: RealityGraph,
  anchorNode: GraphNode,
  directEdges: readonly GraphEdge[],
  lens: GraphLens,
  excludeForTail: Set<string>,
  openTrailIndex: Map<string, number>,
  scoreCandidate: CandidateScorer,
): Map<string, HorizonItem> {
  const candidatesByTarget = new Map<string, HorizonItem>();
  for (const edge of directEdges) {
    const isForward = edge.from === anchorNode.id;
    const targetId = isForward ? edge.to : edge.from;
    if (targetId === anchorNode.id) continue;
    const target = graph.nodesById.get(targetId);
    if (!target) continue;

    // In architecture lens, skip pure text mentions of archived tasks
    if (
      lens === "architecture" &&
      edge.kind === "mentions" &&
      target.isArchived
    ) {
      continue;
    }

    const score = scoreCandidate(target, edge, 1);
    const item: HorizonItem = {
      node: target,
      edge,
      direction: isForward ? "forward" : "reverse",
      relationLabel: isForward ? edge.forwardLabel : edge.reverseLabel,
      hops: 1,
      tier: edge.tier,
      tone: edge.tone,
      reason: edge.reason,
      c4Status: edge.c4Status,
      signals: edge.signals,
      score,
      group: classifyHorizonGroup(target, edge.tier),
      previewTail: buildPreviewTail(graph, target.id, excludeForTail),
      inTrailIndex: openTrailIndex.get(target.id),
    };
    keepBestCandidate(candidatesByTarget, item);
  }
  return candidatesByTarget;
}

function keepBestCandidate(
  candidates: Map<string, HorizonItem>,
  item: HorizonItem,
): void {
  const previous = candidates.get(item.node.id);
  if (!previous || item.score > previous.score)
    candidates.set(item.node.id, item);
}

function collectBridgeCandidates(
  graph: RealityGraph,
  anchorNode: GraphNode,
  directEdges: readonly GraphEdge[],
  candidatesByTarget: Map<string, HorizonItem>,
  excludeForTail: Set<string>,
  openTrailIndex: Map<string, number>,
  scoreCandidate: CandidateScorer,
): void {
  for (const e1 of directEdges) {
    if (e1.integrity !== "trusted" || e1.tier === "inferred") continue;
    const midId = e1.from === anchorNode.id ? e1.to : e1.from;
    const mid = graph.nodesById.get(midId);
    if (!mid || mid.integrity !== "trusted") continue;

    for (const e2 of graph.adjByNodeId.get(mid.id) ?? []) {
      const targetId = e2.from === mid.id ? e2.to : e2.from;
      if (targetId === anchorNode.id || targetId === mid.id) continue;
      if (
        candidatesByTarget.has(targetId) &&
        candidatesByTarget.get(targetId)!.hops === 1
      ) {
        continue;
      }
      const target = graph.nodesById.get(targetId);
      if (!target) continue;
      if (!isBridgeAllowed(anchorNode, e1, mid, e2, target)) continue;

      const isForward = e2.from === mid.id;
      const score = scoreCandidate(target, e2, 2, mid);
      keepBestCandidate(candidatesByTarget, {
        node: target,
        edge: e2,
        direction: isForward ? "forward" : "reverse",
        relationLabel: isForward ? e2.forwardLabel : e2.reverseLabel,
        hops: 2,
        viaNode: mid,
        viaLabel:
          mid.kind === "plan"
            ? "через план"
            : mid.kind === "diff"
              ? "через дифф"
              : `через ${mid.badge.replace(/^C4 · /, "")}`,
        tier: e2.tier === "conflict" ? "conflict" : "declared",
        tone: e2.tone,
        reason: e2.reason,
        c4Status: e2.c4Status,
        signals: e2.signals,
        score,
        group: classifyHorizonGroup(target, e2.tier),
        previewTail: buildPreviewTail(graph, target.id, excludeForTail),
        inTrailIndex: openTrailIndex.get(target.id),
      });
    }
  }
  const discoveredAdrIds = Array.from(candidatesByTarget.values())
    .filter(
      (item) =>
        item.node.kind === "adr" &&
        item.tier !== "inferred" &&
        item.edge.integrity === "trusted",
    )
    .map((item) => item.node.id);
  for (const bridge of collectAdrMediatedSpecBridges(
    graph,
    anchorNode,
    discoveredAdrIds,
    (specId) => candidatesByTarget.get(specId)?.hops === 1,
  )) {
    const { specNode, adrNode, specEdge, isForward } = bridge;
    keepBestCandidate(candidatesByTarget, {
      node: specNode,
      edge: specEdge,
      direction: isForward ? "forward" : "reverse",
      relationLabel: isForward ? specEdge.forwardLabel : specEdge.reverseLabel,
      hops: 2,
      viaNode: adrNode,
      viaLabel: `через ${adrNode.badge}`,
      tier: specEdge.tier === "conflict" ? "conflict" : "declared",
      tone: specEdge.tone,
      reason: specEdge.reason,
      c4Status: specEdge.c4Status,
      signals: specEdge.signals,
      score: scoreCandidate(specNode, specEdge, 2, adrNode),
      group: classifyHorizonGroup(specNode, specEdge.tier),
      previewTail: buildPreviewTail(graph, specNode.id, excludeForTail),
      inTrailIndex: openTrailIndex.get(specNode.id),
    });
  }
}

function partitionHorizon(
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

  // Separate archived tasks into collapsed Archive bucket (keep at most 2 recent <=14d when helpful)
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

function pickHorizonItems(
  primaryPool: HorizonItem[],
  missingLayers: ContextLayer[],
  cap: number,
): HorizonItem[] {
  // Diversity / Quota Pass (cap = 7): conflicts first (<=3), <=3 per NodeKind, guarantee uncovered layer
  const selected: HorizonItem[] = [];
  const selectedIds = new Set<string>();
  const kindCounts = new Map<NodeKind, number>();

  const tryPick = (item: HorizonItem, ignoreKindQuota = false): boolean => {
    if (selected.length >= cap || selectedIds.has(item.node.id)) return false;
    const kc = kindCounts.get(item.node.kind) ?? 0;
    if (!ignoreKindQuota && kc >= 3) return false;
    selected.push(item);
    selectedIds.add(item.node.id);
    kindCounts.set(item.node.kind, kc + 1);
    return true;
  };

  // Pass 1: Conflicts (up to 3 slots unconditionally at top)
  // ADR-0016 conflict cooling: strictly prioritize live conflicts (contradicted / divergence / concurrent_touch)
  // BEFORE stale/cooled conflicts so stale claims never push fresh conflicts out of top-3 slots!
  let conflictsPicked = 0;
  for (const item of primaryPool) {
    if (
      item.tier === "conflict" &&
      !isStaleConflict(item.node, item.edge) &&
      conflictsPicked < 3
    ) {
      if (tryPick(item, true)) conflictsPicked += 1;
    }
  }
  for (const item of primaryPool) {
    if (
      item.tier === "conflict" &&
      isStaleConflict(item.node, item.edge) &&
      conflictsPicked < 3
    ) {
      if (tryPick(item, true)) conflictsPicked += 1;
    }
  }

  // Pass 2: Guarantee at least 1 high-signal representative for an uncovered ContextLayer
  for (const missingLayer of missingLayers) {
    const bestForLayer = primaryPool.find(
      (i) =>
        !selectedIds.has(i.node.id) &&
        i.node.layer === missingLayer &&
        i.tier !== "inferred",
    );
    if (bestForLayer) {
      tryPick(bestForLayer);
    }
  }

  // Pass 3: Fill remaining slots by score respecting <=3 per NodeKind
  for (const item of primaryPool) {
    if (selected.length >= cap) break;
    tryPick(item);
  }

  // Pass 4: If still under cap and primaryPool had more of a single kind (e.g. 5 ADRs), fill cleanly
  if (selected.length < cap) {
    for (const item of primaryPool) {
      if (selected.length >= cap) break;
      tryPick(item, true);
    }
  }

  // Keep conflicts pinned to top, then sort by group readability & score
  const groupRank: Record<HorizonItem["group"], number> = {
    conflict: 0,
    artifact: 1,
    architecture: 2,
    work: 3,
  };
  selected.sort((a, b) => {
    if (a.group !== b.group) return groupRank[a.group] - groupRank[b.group];
    const heatDiff =
      conflictHeatRank(b.node, b.edge) - conflictHeatRank(a.node, a.edge);
    if (heatDiff !== 0) return heatDiff;
    return b.score - a.score;
  });

  return selected;
}

export function selectForwardHorizon(
  graph: RealityGraph,
  opts: {
    anchorNodeId: string | null;
    openTrailNodeIds: string[];
    lens: GraphLens;
    cap?: number;
    nowMs?: number;
  },
): ForwardHorizonResult {
  const {
    anchorNodeId,
    openTrailNodeIds,
    lens,
    cap = 7,
    nowMs = Date.now(),
  } = opts;
  const anchorNode = anchorNodeId
    ? (graph.nodesById.get(anchorNodeId) ?? null)
    : null;
  const coverage = collectTrailCoverage(graph, openTrailNodeIds, anchorNode);
  const { openTrailIndex, coveredLayers, missingLayers } = coverage;

  if (!anchorNode) {
    return {
      anchorNode: null,
      items: [],
      allItems: [],
      archivedTasks: { count: 0, items: [] },
      coveredLayers,
      missingLayers,
    };
  }
  const directEdges = graph.adjByNodeId.get(anchorNode.id) ?? [];
  const excludeForTail = new Set([anchorNode.id, ...openTrailNodeIds]);
  const scoreCandidate: CandidateScorer = (target, edge, hops, viaNode) =>
    scoreHorizonCandidate(
      graph,
      coverage,
      lens,
      nowMs,
      target,
      edge,
      hops,
      viaNode,
    );
  const candidatesByTarget = collectDirectCandidates(
    graph,
    anchorNode,
    directEdges,
    lens,
    excludeForTail,
    openTrailIndex,
    scoreCandidate,
  );
  collectBridgeCandidates(
    graph,
    anchorNode,
    directEdges,
    candidatesByTarget,
    excludeForTail,
    openTrailIndex,
    scoreCandidate,
  );
  const { primaryPool, archivedItems } = partitionHorizon(
    candidatesByTarget.values(),
    lens,
    nowMs,
  );
  return {
    anchorNode,
    items: pickHorizonItems(primaryPool, missingLayers, cap),
    allItems: primaryPool,
    archivedTasks: {
      count: archivedItems.length,
      items: archivedItems,
    },
    coveredLayers,
    missingLayers,
  };
}
