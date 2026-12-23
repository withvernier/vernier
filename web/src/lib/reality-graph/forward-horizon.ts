import {
  buildPreviewTail,
  type CandidateScorer,
  classifyHorizonGroup,
  collectTrailCoverage,
  isStrongDirectCandidate,
  keepBestCandidate,
  partitionHorizon,
  scoreHorizonCandidate,
} from "./forward-horizon-helpers";
import {
  collectAdrMediatedSpecBridges,
  isBridgeAllowed,
} from "./horizon-bridges";
import { conflictHeatRank, isStaleConflict } from "./rules";
import {
  type ContextLayer,
  type ForwardHorizonResult,
  type GraphEdge,
  type GraphLens,
  type GraphNode,
  type HorizonItem,
  type NodeKind,
  type RealityGraph,
} from "./types";

const MAX_HORIZON_CONFLICTS = 3;
const MAX_HORIZON_PER_KIND = 3;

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
      if (isStrongDirectCandidate(candidatesByTarget.get(targetId))) {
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
    (specId) => isStrongDirectCandidate(candidatesByTarget.get(specId)),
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

function pickHorizonItems(
  primaryPool: HorizonItem[],
  missingLayers: ContextLayer[],
  cap: number,
): HorizonItem[] {
  // Global conflict cap (<= 3) and active-work per-kind quota (<= 3 per NodeKind, ADR-0015) hold across all passes; Pass 4 relaxes per-kind only for non-work.
  const selected: HorizonItem[] = [];
  const selectedIds = new Set<string>();
  const kindCounts = new Map<NodeKind, number>();
  let conflictsPicked = 0;

  const tryPick = (item: HorizonItem, ignoreKindQuota = false): boolean => {
    if (selected.length >= cap || selectedIds.has(item.node.id)) return false;
    if (item.tier === "conflict" && conflictsPicked >= MAX_HORIZON_CONFLICTS) {
      return false;
    }
    const kc = kindCounts.get(item.node.kind) ?? 0;
    if (
      (!ignoreKindQuota || item.group === "work") &&
      kc >= MAX_HORIZON_PER_KIND
    ) {
      return false;
    }
    selected.push(item);
    selectedIds.add(item.node.id);
    kindCounts.set(item.node.kind, kc + 1);
    if (item.tier === "conflict") conflictsPicked += 1;
    return true;
  };

  // Pass 1: Conflicts (live before stale, up to MAX_HORIZON_CONFLICTS total)
  for (const item of primaryPool) {
    if (item.tier === "conflict" && !isStaleConflict(item.node, item.edge)) {
      tryPick(item, true);
    }
  }
  for (const item of primaryPool) {
    if (item.tier === "conflict" && isStaleConflict(item.node, item.edge)) {
      tryPick(item, true);
    }
  }

  // Pass 2: Guarantee at least 1 high-signal representative for an uncovered ContextLayer
  for (const missingLayer of missingLayers) {
    const bestForLayer = primaryPool.find(
      (i) =>
        !selectedIds.has(i.node.id) &&
        i.node.layer === missingLayer &&
        i.tier !== "inferred" &&
        !(i.tier === "conflict" && conflictsPicked >= MAX_HORIZON_CONFLICTS),
    );
    if (bestForLayer) {
      tryPick(bestForLayer);
    }
  }

  // Pass 3: Fill remaining slots by score respecting <=3 per NodeKind and <=3 conflicts
  for (const item of primaryPool) {
    if (selected.length >= cap) break;
    tryPick(item);
  }

  // Pass 4: Fill remaining slots with non-work, non-conflict overflow (e.g. >3 ADRs or C4 nodes)
  if (selected.length < cap) {
    for (const item of primaryPool) {
      if (selected.length >= cap) break;
      if (item.group === "work") continue;
      tryPick(item, true);
    }
  }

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
