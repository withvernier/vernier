import type { GraphEdge, LayoutEdge, RealityGraph } from "./types";
import { TIER_RANK, isBetterGraphEdge, findBestEdgeBetween } from "./rules";

type VisibleProjection = {
  visibleIdSet: Set<string>;
  projectVisibleId: (id: string) => string | null;
  projectedAnchorId: string | null;
  colIndexById: Map<string, number>;
};

function pairKeyOf(a: string, b: string): string {
  return a < b ? `${a}|${b}` : `${b}|${a}`;
}

type CandidateStratifiedEdge = {
  from: string;
  to: string;
  edge: GraphEdge;
  colA: number;
  colB: number;
  colDiff: number;
  touchesTaskOrEvidence: boolean;
  touchesFocus: boolean;
  isMention: boolean;
};

function collectCandidates(
  graph: RealityGraph,
  { projectVisibleId, colIndexById, projectedAnchorId }: VisibleProjection,
): CandidateStratifiedEdge[] {
  const bestCandidateByPair = new Map<string, CandidateStratifiedEdge>();
  for (const e of graph.edgesById.values()) {
    const from = projectVisibleId(e.from);
    const to = projectVisibleId(e.to);
    if (!from || !to || from === to) continue;

    const fromNode = graph.nodesById.get(from);
    const toNode = graph.nodesById.get(to);
    if (!fromNode || !toNode) continue;

    const isMention = e.kind === "mentions";
    const touchesTaskOrEvidence =
      fromNode.kind === "task" ||
      toNode.kind === "task" ||
      fromNode.kind === "signal" ||
      toNode.kind === "signal" ||
      fromNode.kind === "diff" ||
      toNode.kind === "diff" ||
      fromNode.kind === "claim" ||
      toNode.kind === "claim";

    // Only allow trusted mentions that connect an active task/signal to visible docs/C4
    if (isMention && !(touchesTaskOrEvidence && e.integrity === "trusted")) {
      continue;
    }

    const key = pairKeyOf(from, to);
    const colA = colIndexById.get(from) ?? 0;
    const colB = colIndexById.get(to) ?? 0;
    const cand: CandidateStratifiedEdge = {
      from,
      to,
      edge: e,
      colA,
      colB,
      colDiff: Math.abs(colA - colB),
      touchesTaskOrEvidence,
      touchesFocus:
        projectedAnchorId !== null &&
        (from === projectedAnchorId || to === projectedAnchorId),
      isMention,
    };

    const prev = bestCandidateByPair.get(key);
    if (!prev || isBetterGraphEdge(cand.edge, prev.edge)) {
      bestCandidateByPair.set(key, cand);
    }
  }
  return Array.from(bestCandidateByPair.values()).sort((a, b) => {
    if (a.touchesFocus !== b.touchesFocus) return a.touchesFocus ? -1 : 1;
    if (TIER_RANK[b.edge.tier] !== TIER_RANK[a.edge.tier]) {
      return TIER_RANK[b.edge.tier] - TIER_RANK[a.edge.tier];
    }
    const staleDiff =
      Number(Boolean(a.edge.provenance.stale)) -
      Number(Boolean(b.edge.provenance.stale));
    if (staleDiff !== 0) return staleDiff;
    return b.edge.weight - a.edge.weight;
  });
}

function selectIdleEdges(
  candidates: CandidateStratifiedEdge[],
): Map<string, boolean> {
  const bandIdleCount = new Map<string, number>();
  const nodeIdleDegree = new Map<string, number>();
  const incIdle = (a: string, b: string, bandKey: string) => {
    bandIdleCount.set(bandKey, (bandIdleCount.get(bandKey) ?? 0) + 1);
    nodeIdleDegree.set(a, (nodeIdleDegree.get(a) ?? 0) + 1);
    nodeIdleDegree.set(b, (nodeIdleDegree.get(b) ?? 0) + 1);
  };

  // First pass: guarantee focus edges, live conflicts, and primary task/evidence edges
  const idleDecided = new Map<string, boolean>();
  for (const c of candidates) {
    const key = pairKeyOf(c.from, c.to);
    const bandKey = `${Math.min(c.colA, c.colB)}-${Math.max(c.colA, c.colB)}`;
    if (
      (c.edge.tier === "conflict" && !c.edge.provenance.stale) ||
      c.touchesFocus
    ) {
      idleDecided.set(key, true);
      incIdle(c.from, c.to, bandKey);
    }
  }

  // Second pass: fair coverage across every cross-column band (at least 1 edge per node first, then up to band quota)
  const BAND_QUOTA_ADJACENT = 28;
  const BAND_QUOTA_TASK = 24;
  const MAX_IDLE_PER_TASK = 8;

  for (const pass of ["coverage", "fill"] as const) {
    for (const c of candidates) {
      const key = pairKeyOf(c.from, c.to);
      if (idleDecided.has(key)) continue;
      // Same-column edges (C4<->C4, ADR<->ADR) stay clean at rest and reveal on hover
      if (c.colDiff === 0) {
        idleDecided.set(key, false);
        continue;
      }
      const bandKey = `${Math.min(c.colA, c.colB)}-${Math.max(c.colA, c.colB)}`;
      const curBand = bandIdleCount.get(bandKey) ?? 0;
      const degA = nodeIdleDegree.get(c.from) ?? 0;
      const degB = nodeIdleDegree.get(c.to) ?? 0;

      if (c.touchesTaskOrEvidence) {
        const taskId = c.from.startsWith("task:")
          ? c.from
          : c.to.startsWith("task:")
            ? c.to
            : null;
        const taskDeg = taskId ? (nodeIdleDegree.get(taskId) ?? 0) : 0;
        const allow =
          pass === "coverage"
            ? degA === 0 || degB === 0
            : curBand < BAND_QUOTA_TASK &&
              taskDeg < MAX_IDLE_PER_TASK &&
              (!c.isMention || taskDeg < 4);
        if (allow) {
          idleDecided.set(key, true);
          incIdle(c.from, c.to, bandKey);
        }
        continue;
      }

      // Skip-column edges (e.g. C4 <-> OpenSpec across ADR): show in idle only if an endpoint has 0 edges, else on hover
      if (c.colDiff > 1) {
        if (pass === "coverage" && (degA === 0 || degB === 0)) {
          idleDecided.set(key, true);
          incIdle(c.from, c.to, bandKey);
        }
        continue;
      }

      // Adjacent architectural bands (C4 <-> ADR, ADR <-> OpenSpec)
      const allow =
        pass === "coverage"
          ? degA === 0 || degB === 0
          : curBand < BAND_QUOTA_ADJACENT;
      if (allow) {
        idleDecided.set(key, true);
        incIdle(c.from, c.to, bandKey);
      }
    }
  }

  return idleDecided;
}

function buildTrailSpine(
  graph: RealityGraph,
  { visibleIdSet, projectVisibleId }: VisibleProjection,
  openTrailNodeIds: string[],
): LayoutEdge[] {
  const spine: LayoutEdge[] = [];
  const clusterMembersOf = (visibleId: string): string[] => {
    const out = [visibleId];
    if (visibleId.startsWith("task:")) {
      const code = visibleId.slice(5);
      const planId = `plan:${code}`;
      const diffId = `diff:${code}`;
      if (graph.nodesById.has(planId) && !visibleIdSet.has(planId))
        out.push(planId);
      if (graph.nodesById.has(diffId) && !visibleIdSet.has(diffId))
        out.push(diffId);
    }
    return out;
  };

  const findBestClusterEdgeBetween = (
    visA: string,
    visB: string,
  ): { edge: GraphEdge; fromClusterA: boolean } | undefined => {
    const membersA = clusterMembersOf(visA);
    const membersB = clusterMembersOf(visB);
    let best: { edge: GraphEdge; fromClusterA: boolean } | undefined;
    for (const ma of membersA) {
      for (const mb of membersB) {
        if (ma === mb) continue;
        const e = findBestEdgeBetween(graph, ma, mb);
        if (!e) continue;
        if (!best || isBetterGraphEdge(e, best.edge)) {
          best = { edge: e, fromClusterA: e.from === ma };
        }
      }
    }
    return best;
  };

  // 1. Lit Desk Spine first (always visible!)
  const visibleTrailOrder: string[] = [];
  for (const rawId of openTrailNodeIds) {
    const projected = projectVisibleId(rawId);
    if (projected && !visibleTrailOrder.includes(projected)) {
      visibleTrailOrder.push(projected);
    }
  }
  for (let i = 0; i < visibleTrailOrder.length - 1; i++) {
    const a = visibleTrailOrder[i];
    const b = visibleTrailOrder[i + 1];
    const match = findBestClusterEdgeBetween(a, b);
    const realEdge = match?.edge;
    spine.push({
      id: `spine:${a}->${b}`,
      from: a,
      to: b,
      edge: realEdge,
      forwardLabel: realEdge
        ? match!.fromClusterA
          ? realEdge.forwardLabel
          : realEdge.reverseLabel
        : "открыт далее на столе",
      reverseLabel: realEdge
        ? match!.fromClusterA
          ? realEdge.reverseLabel
          : realEdge.forwardLabel
        : "предыдущий лист",
      tier: realEdge?.tier ?? "declared",
      isSpine: true,
      idleVisible: true,
    });
  }
  return spine;
}

export function buildStratifiedEdges(
  graph: RealityGraph,
  projection: VisibleProjection,
  openTrailNodeIds: string[],
): LayoutEdge[] {
  const layoutEdges: LayoutEdge[] = [];
  const edgeByPair = new Map<string, LayoutEdge>();
  const upsertLayoutEdge = (le: LayoutEdge): LayoutEdge | null => {
    if (le.from === le.to) return null;
    const key = pairKeyOf(le.from, le.to);
    const existing = edgeByPair.get(key);
    if (existing) {
      if (le.isSpine) {
        existing.isSpine = true;
        existing.idleVisible = true;
      }
      if (le.idleVisible) {
        existing.idleVisible = true;
      }
      // Upgrade a synthetic spine edge (or weaker edge) when a real structural edge arrives
      const shouldUpgrade =
        Boolean(le.edge) &&
        (!existing.edge || isBetterGraphEdge(le.edge!, existing.edge));
      if (shouldUpgrade && le.edge) {
        existing.edge = le.edge;
        existing.tier = le.tier;
        if (le.from === existing.from) {
          existing.forwardLabel = le.forwardLabel;
          existing.reverseLabel = le.reverseLabel;
        } else {
          existing.forwardLabel = le.reverseLabel;
          existing.reverseLabel = le.forwardLabel;
        }
      }
      return existing;
    }
    edgeByPair.set(key, le);
    layoutEdges.push(le);
    return le;
  };
  for (const edge of buildTrailSpine(graph, projection, openTrailNodeIds))
    upsertLayoutEdge(edge);
  const candidates = collectCandidates(graph, projection);
  const idleDecided = selectIdleEdges(candidates);
  for (const c of candidates) {
    const key = pairKeyOf(c.from, c.to);
    const idleVisible = idleDecided.get(key) ?? false;
    upsertLayoutEdge({
      id: `strat:${c.edge.id}:${c.from}->${c.to}`,
      from: c.from,
      to: c.to,
      edge: c.edge,
      forwardLabel: c.edge.forwardLabel,
      reverseLabel: c.edge.reverseLabel,
      tier: c.edge.tier,
      idleVisible,
    });
  }
  return layoutEdges;
}
