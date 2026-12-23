import { selectForwardHorizon } from "./forward-horizon";
import { findBestEdgeBetween, isBetterGraphEdge } from "./rules";
import {
  type GraphEdge,
  type GraphLayoutScene,
  type GraphLens,
  type GraphNode,
  type LayoutEdge,
  type LayoutNode,
  type RealityGraph,
} from "./types";

type EgoColKey = "trail" | "focus" | "hop1" | "hop2";

export const EGO_MIN_ROW_STEP = 76;
export const EGO_MAX_NODES = 20;

function distributeY(count: number, height: number): number[] {
  if (count <= 0) return [];
  if (count === 1) return [height / 2];
  const padTop = 94;
  const padBottom = 64;
  const span = Math.max(120, height - padTop - padBottom);
  const step = span / (count - 1);
  return Array.from({ length: count }, (_, i) => Math.round(padTop + i * step));
}

function buildEgoColumns(
  trailCount: number,
  hop1Count: number,
  hop2Count: number,
  width: number,
) {
  // Dynamically center active columns so an empty "Ваш путь" column never pushes the graph off-center
  const colDefs: Array<{ key: EgoColKey; label: string; count: number }> = [];
  if (trailCount > 0)
    colDefs.push({ key: "trail", label: "Ваш путь", count: trailCount });
  colDefs.push({ key: "focus", label: "Фокус", count: 1 });
  colDefs.push({ key: "hop1", label: "Прямые связи", count: hop1Count });
  if (hop2Count > 0)
    colDefs.push({ key: "hop2", label: "Второй круг", count: hop2Count });

  const colCount = colDefs.length;
  const xByKey: Record<EgoColKey, number> = {
    trail: 148,
    focus: 415,
    hop1: 725,
    hop2: 1005,
  };
  const colIdxByKey: Record<EgoColKey, number> = {
    trail: 0,
    focus: 1,
    hop1: 2,
    hop2: 3,
  };
  const padX = colCount <= 2 ? 310 : colCount === 3 ? 210 : 148;
  const usableW = Math.max(240, width - padX * 2);
  colDefs.forEach((def, idx) => {
    const x =
      colCount === 1
        ? Math.round(width / 2)
        : Math.round(padX + (usableW * idx) / (colCount - 1));
    xByKey[def.key] = x;
    colIdxByKey[def.key] = idx;
  });

  return { colDefs, xByKey, colIdxByKey };
}

function collectHop2Candidates(
  graph: RealityGraph,
  hop1Items: Array<{ node: GraphNode }>,
  usedIds: Set<string>,
  maxHop2: number,
): Array<{ node: GraphNode; parentId: string; edge: GraphEdge }> {
  const hop2Candidates: Array<{
    node: GraphNode;
    parentId: string;
    edge: GraphEdge;
  }> = [];
  for (const item of hop1Items) {
    if (hop2Candidates.length >= maxHop2) break;
    const adj = graph.adjByNodeId.get(item.node.id) ?? [];
    for (const e of adj) {
      if (e.kind === "mentions" || e.integrity === "untrusted") continue;
      const otherId = e.from === item.node.id ? e.to : e.from;
      if (usedIds.has(otherId)) continue;
      const other = graph.nodesById.get(otherId);
      if (!other || other.isArchived) continue;
      usedIds.add(otherId);
      hop2Candidates.push({ node: other, parentId: item.node.id, edge: e });
      if (hop2Candidates.length >= maxHop2) break;
    }
  }
  return hop2Candidates;
}

function findDirectStructuralEdge(
  graph: RealityGraph,
  focusId: string,
  targetId: string,
): GraphEdge | undefined {
  let best: GraphEdge | undefined;
  for (const e of graph.adjByNodeId.get(focusId) ?? []) {
    if (e.kind === "mentions") continue;
    if (
      !(
        (e.from === focusId && e.to === targetId) ||
        (e.from === targetId && e.to === focusId)
      )
    ) {
      continue;
    }
    if (!best || isBetterGraphEdge(e, best)) {
      best = e;
    }
  }
  return best;
}

type EgoColumns = ReturnType<typeof buildEgoColumns>;
type Hop2Candidates = ReturnType<typeof collectHop2Candidates>;
type HorizonItems = ReturnType<typeof selectForwardHorizon>["items"];

function placeEgoNodes(
  { xByKey, colIdxByKey }: EgoColumns,
  height: number,
  focusNode: GraphNode,
  trailNodes: GraphNode[],
  trailIndexMap: Map<string, number>,
  hop1Items: HorizonItems,
  hop2Candidates: Hop2Candidates,
): LayoutNode[] {
  const layoutNodes: LayoutNode[] = [];

  const trailYs = distributeY(trailNodes.length, height);
  trailNodes.forEach((n, i) => {
    layoutNodes.push({
      node: n,
      x: xByKey.trail,
      y: trailYs[i],
      column: colIdxByKey.trail,
      trailNumber: trailIndexMap.get(n.id),
      zone: "trail",
    });
  });

  layoutNodes.push({
    node: focusNode,
    x: xByKey.focus,
    y: height / 2,
    column: colIdxByKey.focus,
    trailNumber: trailIndexMap.get(focusNode.id),
    isFocused: true,
    zone: "focus",
  });

  const hop1Ys = distributeY(hop1Items.length, height);
  hop1Items.forEach((item, i) => {
    layoutNodes.push({
      node: item.node,
      x: xByKey.hop1,
      y: hop1Ys[i],
      column: colIdxByKey.hop1,
      trailNumber: trailIndexMap.get(item.node.id),
      zone: "hop1",
      relationHint: item.viaLabel
        ? `${item.relationLabel} · ${item.viaLabel}`
        : item.relationLabel,
    });
  });

  const hop2Ys = distributeY(hop2Candidates.length, height);
  hop2Candidates.forEach((c, i) => {
    layoutNodes.push({
      node: c.node,
      x: xByKey.hop2,
      y: hop2Ys[i],
      column: colIdxByKey.hop2,
      trailNumber: trailIndexMap.get(c.node.id),
      zone: "hop2",
    });
  });
  return layoutNodes;
}

function addTrailHop1CrossEdges(
  graph: RealityGraph,
  trailNodes: GraphNode[],
  hop1Ids: ReadonlySet<string>,
  pushLayoutEdge: (le: LayoutEdge) => void,
): void {
  for (const t of trailNodes) {
    const bestByOther = new Map<string, GraphEdge>();
    for (const e of graph.adjByNodeId.get(t.id) ?? []) {
      if (e.kind === "mentions") continue;
      const other = e.from === t.id ? e.to : e.from;
      if (!hop1Ids.has(other)) continue;
      const prev = bestByOther.get(other);
      if (!prev || isBetterGraphEdge(e, prev)) {
        bestByOther.set(other, e);
      }
    }
    for (const [other, e] of bestByOther) {
      const isFwd = e.from === t.id;
      pushLayoutEdge({
        id: `x:${t.id}->${other}`,
        from: t.id,
        to: other,
        edge: e,
        forwardLabel: isFwd ? e.forwardLabel : e.reverseLabel,
        reverseLabel: isFwd ? e.reverseLabel : e.forwardLabel,
        tier: e.tier,
      });
    }
  }
}

function selectBoundedEgoNodes(
  graph: RealityGraph,
  focusNode: GraphNode,
  openTrailNodeIds: string[],
  horizonItems: HorizonItems,
) {
  const allTrailNodes: GraphNode[] = [];
  for (const id of openTrailNodeIds) {
    if (id === focusNode.id) continue;
    const n = graph.nodesById.get(id);
    if (n && !allTrailNodes.some((x) => x.id === n.id)) {
      allTrailNodes.push(n);
    }
  }

  const horizonItemsNoFocus = horizonItems.filter(
    (item) => item.node.id !== focusNode.id,
  );
  const horizonIds = new Set(horizonItemsNoFocus.map((item) => item.node.id));
  const nonHorizonTrailIds = allTrailNodes
    .filter((n) => !horizonIds.has(n.id))
    .map((n) => n.id);
  const maxNonHorizonTrail = Math.max(
    0,
    EGO_MAX_NODES - 1 - horizonItemsNoFocus.length,
  );
  const keptNonHorizonIds = new Set(
    maxNonHorizonTrail === 0
      ? []
      : nonHorizonTrailIds.slice(-maxNonHorizonTrail),
  );
  const trailNodes = allTrailNodes
    .filter((n) => horizonIds.has(n.id) || keptNonHorizonIds.has(n.id))
    .slice(-(EGO_MAX_NODES - 1));
  const trailIdSet = new Set(trailNodes.map((n) => n.id));
  const hop1Items = horizonItemsNoFocus
    .filter((item) => !trailIdSet.has(item.node.id))
    .slice(0, Math.max(0, EGO_MAX_NODES - 1 - trailNodes.length));

  const usedIds = new Set<string>([
    focusNode.id,
    ...trailNodes.map((n) => n.id),
    ...hop1Items.map((i) => i.node.id),
  ]);
  const maxHop2 = Math.max(0, Math.min(6, EGO_MAX_NODES - usedIds.size));
  const hop2Candidates = collectHop2Candidates(
    graph,
    hop1Items,
    usedIds,
    maxHop2,
  );
  return { trailNodes, hop1Items, hop2Candidates, usedIds };
}

function buildEgoEdges(
  graph: RealityGraph,
  focusNode: GraphNode,
  trailNodes: GraphNode[],
  visibleTrailOrder: string[],
  hop1Items: HorizonItems,
  hop2Candidates: Hop2Candidates,
): LayoutEdge[] {
  const hop1Ids = new Set(hop1Items.map((item) => item.node.id));
  const layoutEdges: LayoutEdge[] = [];
  const seenEdge = new Set<string>();
  const pushLayoutEdge = (le: LayoutEdge) => {
    if (layoutEdges.length >= 35) return;
    const key = `${le.from}->${le.to}`;
    if (seenEdge.has(key) || le.from === le.to) return;
    seenEdge.add(key);
    layoutEdges.push(le);
  };

  // Lit Desk Spine edges connecting open trail nodes in order
  for (let i = 0; i < visibleTrailOrder.length - 1; i++) {
    const a = visibleTrailOrder[i];
    const b = visibleTrailOrder[i + 1];
    const realEdge = findBestEdgeBetween(graph, a, b);
    pushLayoutEdge({
      id: `spine:${a}->${b}`,
      from: a,
      to: b,
      edge: realEdge,
      forwardLabel: realEdge
        ? realEdge.from === a
          ? realEdge.forwardLabel
          : realEdge.reverseLabel
        : "открыт далее на столе",
      reverseLabel: realEdge
        ? realEdge.from === a
          ? realEdge.reverseLabel
          : realEdge.forwardLabel
        : "предыдущий лист",
      tier: realEdge?.tier ?? "declared",
      isSpine: true,
    });
  }

  // Focus -> 1-hop edges
  for (const item of hop1Items) {
    pushLayoutEdge({
      id: `h1:${focusNode.id}->${item.node.id}`,
      from: focusNode.id,
      to: item.node.id,
      edge: item.edge,
      forwardLabel: item.viaLabel
        ? `${item.relationLabel} (${item.viaLabel})`
        : item.relationLabel,
      reverseLabel:
        item.direction === "forward"
          ? item.edge.reverseLabel
          : item.edge.forwardLabel,
      tier: item.tier,
    });
  }

  // Direct structural edges between focusNode and any non-adjacent trailNodes
  for (const t of trailNodes) {
    if (
      seenEdge.has(`${focusNode.id}->${t.id}`) ||
      seenEdge.has(`${t.id}->${focusNode.id}`)
    ) {
      continue;
    }
    const best = findDirectStructuralEdge(graph, focusNode.id, t.id);
    if (best) {
      const isFwd = best.from === focusNode.id;
      pushLayoutEdge({
        id: `ft:${focusNode.id}->${t.id}`,
        from: focusNode.id,
        to: t.id,
        edge: best,
        forwardLabel: isFwd ? best.forwardLabel : best.reverseLabel,
        reverseLabel: isFwd ? best.reverseLabel : best.forwardLabel,
        tier: best.tier,
      });
    }
  }

  // 1-hop -> 2-hop edges
  for (const c of hop2Candidates) {
    const isFwd = c.edge.from === c.parentId;
    pushLayoutEdge({
      id: `h2:${c.parentId}->${c.node.id}`,
      from: c.parentId,
      to: c.node.id,
      edge: c.edge,
      forwardLabel: isFwd ? c.edge.forwardLabel : c.edge.reverseLabel,
      reverseLabel: isFwd ? c.edge.reverseLabel : c.edge.forwardLabel,
      tier: c.edge.tier,
    });
  }

  // Cross-edges between visible trail and hop1 if structurally connected (strongest edge per pair)
  addTrailHop1CrossEdges(graph, trailNodes, hop1Ids, pushLayoutEdge);
  return layoutEdges;
}

/**
 * Lens 1: "Горизонт стола" (Ego-Centric Corridor, <= 20 nodes, <= 35 edges)
 * Left = Lit Desk Spine [1..N] -> Center = Active Focus -> Right = 1-hop (=== Связи) -> Far Right = 2-hop
 */
export function selectEgoGraph(
  graph: RealityGraph,
  opts: {
    anchorNodeId: string | null;
    openTrailNodeIds: string[];
    lens: GraphLens;
    width?: number;
    height?: number;
  },
): GraphLayoutScene {
  const W = opts.width ?? 1160;
  const H = opts.height ?? 640;
  const horizon = selectForwardHorizon(graph, {
    anchorNodeId: opts.anchorNodeId,
    openTrailNodeIds: opts.openTrailNodeIds,
    lens: opts.lens,
    cap: 7,
  });

  const focusNode =
    horizon.anchorNode ??
    Array.from(graph.nodesById.values()).find((n) => !n.isArchived) ??
    Array.from(graph.nodesById.values())[0] ??
    null;

  if (!focusNode) {
    return {
      width: W,
      height: H,
      columns: [],
      nodes: [],
      edges: [],
      hiddenArchiveCount: 0,
    };
  }

  const trailIndexMap = new Map<string, number>();
  opts.openTrailNodeIds.forEach((id, idx) => trailIndexMap.set(id, idx + 1));

  const { trailNodes, hop1Items, hop2Candidates, usedIds } =
    selectBoundedEgoNodes(
      graph,
      focusNode,
      opts.openTrailNodeIds,
      horizon.items,
    );

  const columns = buildEgoColumns(
    trailNodes.length,
    hop1Items.length,
    hop2Candidates.length,
    W,
  );

  const maxColItems = Math.max(
    1,
    trailNodes.length,
    hop1Items.length,
    hop2Candidates.length,
  );
  const dynamicH = Math.max(
    H,
    158 + Math.max(0, maxColItems - 1) * EGO_MIN_ROW_STEP,
  );
  const { colDefs, xByKey } = columns;
  const layoutNodes = placeEgoNodes(
    columns,
    dynamicH,
    focusNode,
    trailNodes,
    trailIndexMap,
    hop1Items,
    hop2Candidates,
  );
  const visibleTrailOrder = opts.openTrailNodeIds.filter((id) =>
    usedIds.has(id),
  );
  const layoutEdges = buildEgoEdges(
    graph,
    focusNode,
    trailNodes,
    visibleTrailOrder,
    hop1Items,
    hop2Candidates,
  );
  return {
    width: W,
    height: dynamicH,
    columns: colDefs.map((def) => ({
      label: def.label,
      x: xByKey[def.key],
      count: def.count,
    })),
    nodes: layoutNodes,
    edges: layoutEdges,
    hiddenArchiveCount: horizon.archivedTasks.count,
  };
}
