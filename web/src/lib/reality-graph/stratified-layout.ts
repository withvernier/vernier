import { graphRowY, orderGraphColumns } from "./graph-engine";
import { isStaleClaimState } from "./rules";
import { buildStratifiedEdges } from "./stratified-edges";
import type {
  GraphLayoutScene,
  GraphNode,
  LayoutNode,
  RealityGraph,
} from "./types";

type GraphColumn = { label: string; items: GraphNode[] };

function selectColumns(
  graph: RealityGraph,
  rawAnchorId: string | null,
  openTrailNodeIds: string[],
) {
  const anchorFallbackTaskId =
    rawAnchorId &&
    (rawAnchorId.startsWith("plan:") || rawAnchorId.startsWith("diff:"))
      ? `task:${rawAnchorId.slice(5)}`
      : null;
  const isAnchorCandidate = (id: string) =>
    id === rawAnchorId ||
    (anchorFallbackTaskId !== null && id === anchorFallbackTaskId);

  const openSet = new Set(openTrailNodeIds);
  const projectedOpenSet = new Set(openTrailNodeIds);
  if (rawAnchorId) projectedOpenSet.add(rawAnchorId);
  for (const id of [...projectedOpenSet]) {
    if (id.startsWith("plan:") || id.startsWith("diff:")) {
      projectedOpenSet.add(`task:${id.slice(5)}`);
    }
  }

  const allNodes = Array.from(graph.nodesById.values());

  const comparePriority = (a: GraphNode, b: GraphNode): number => {
    const anchorDiff =
      Number(isAnchorCandidate(b.id)) - Number(isAnchorCandidate(a.id));
    if (anchorDiff !== 0) return anchorDiff;
    const exactOpenDiff = Number(openSet.has(b.id)) - Number(openSet.has(a.id));
    if (exactOpenDiff !== 0) return exactOpenDiff;
    return (
      Number(projectedOpenSet.has(b.id)) - Number(projectedOpenSet.has(a.id))
    );
  };

  const pickArchitecture = (kind: GraphNode["kind"], cap: number) =>
    allNodes
      .filter((node) => node.kind === kind)
      .sort((a, b) => comparePriority(a, b) || a.badge.localeCompare(b.badge))
      .slice(0, cap);

  const allTasks = allNodes.filter(
    (n) => n.kind === "task" || n.kind === "signal",
  );
  const activeOrOpenTasks = allTasks.filter(
    (n) => !n.isArchived || projectedOpenSet.has(n.id),
  );
  const taskCol = activeOrOpenTasks
    .sort((a, b) => {
      const p = comparePriority(a, b);
      if (p !== 0) return p;
      const pendingDiff =
        Number(Boolean(b.isPending)) - Number(Boolean(a.isPending));
      if (pendingDiff !== 0) return pendingDiff;
      const degDiff =
        (graph.activeDegreeByNodeId.get(b.id) ?? 0) -
        (graph.activeDegreeByNodeId.get(a.id) ?? 0);
      if (degDiff !== 0) return degDiff;
      return a.id.localeCompare(b.id);
    })
    .slice(0, 8);
  const visibleTaskIds = new Set(taskCol.map((n) => n.id));
  const archivedTaskCount = allTasks.filter(
    (n) => n.isArchived && !visibleTaskIds.has(n.id),
  ).length;

  const evidenceConflictRank = (n: GraphNode): number => {
    if (n.kind === "claim") {
      if (n.status === "contradicted") return 3;
      if (isStaleClaimState(n.status)) return 0;
      if (n.status === "verified") return 2;
      return 1;
    }
    const edges = graph.adjByNodeId.get(n.id) ?? [];
    const hasLiveConflict = edges.some(
      (e) => e.tier === "conflict" && !e.provenance.stale,
    );
    return hasLiveConflict ? 3 : 2;
  };

  const evidenceCol = allNodes
    .filter(
      (n) =>
        n.kind === "claim" ||
        (n.kind === "diff" && (!n.isArchived || projectedOpenSet.has(n.id))),
    )
    .sort((a, b) => {
      const p = comparePriority(a, b);
      if (p !== 0) return p;
      const heatDiff = evidenceConflictRank(b) - evidenceConflictRank(a);
      if (heatDiff !== 0) return heatDiff;
      const dangerDiff =
        Number(b.tone === "danger") - Number(a.tone === "danger");
      if (dangerDiff !== 0) return dangerDiff;
      return a.id.localeCompare(b.id);
    })
    .slice(0, 7);

  const c4Cap = Math.max(36, allNodes.length);
  const rawCols = [
    { label: "OpenSpec", items: pickArchitecture("openspec", 10) },
    {
      label: "ADR",
      items: pickArchitecture("adr", Math.max(32, allNodes.length)),
    },
    { label: "C4 Компоненты", items: pickArchitecture("c4_component", c4Cap) },
    { label: "Активные задачи", items: taskCol },
    { label: "Дифф и ≠", items: evidenceCol },
  ].filter((c) => c.items.length > 0);

  return { rawCols, archivedTaskCount };
}

const MAX_ROWS_PER_SUBCOL = 12;
const SUBCOL_OFFSET_X = 102;
export const STRATIFIED_ROW_STEP = 76;

function computeColumnGeometry(
  rawCols: GraphColumn[],
  width: number | undefined,
  H: number,
) {
  const colCount = Math.max(1, rawCols.length);
  const W = width ?? (colCount >= 5 ? 1320 : 1160);
  const maxSubCols = colCount === 1 ? 4 : colCount === 2 ? 2 : 1;
  const subColCounts = rawCols.map((c) =>
    maxSubCols > 1 && c.items.length > MAX_ROWS_PER_SUBCOL
      ? Math.min(maxSubCols, Math.ceil(c.items.length / MAX_ROWS_PER_SUBCOL))
      : 1,
  );
  const maxRowsInCol = rawCols.reduce(
    (m, c, idx) => Math.max(m, Math.ceil(c.items.length / subColCounts[idx])),
    1,
  );
  const dynamicH = Math.max(
    H,
    130 + Math.max(0, maxRowsInCol - 1) * STRATIFIED_ROW_STEP,
  );

  const padX = colCount === 2 && subColCounts.some((sc) => sc > 1) ? 260 : 128;
  const colStep = colCount > 1 ? (W - padX * 2) / (colCount - 1) : 0;
  const colXs = rawCols.map((_, i) =>
    colCount === 1 ? Math.round(W / 2) : Math.round(padX + i * colStep),
  );
  return { W, dynamicH, colXs, subColCounts };
}

function placeNodes(
  graph: RealityGraph,
  rawCols: GraphColumn[],
  rawAnchorId: string | null,
  openTrailNodeIds: string[],
  width: number | undefined,
  H: number,
) {
  const { W, dynamicH, colXs, subColCounts } = computeColumnGeometry(
    rawCols,
    width,
    H,
  );

  const colIndexById = new Map<string, number>();
  rawCols.forEach((col, index) => {
    for (const node of col.items) colIndexById.set(node.id, index);
  });
  const visibleIdSet = new Set(colIndexById.keys());

  // Map hidden child artifact nodes (plan:<KEY>, diff:<KEY>) onto their visible parent task:<KEY>
  // so task <-> ADR / OpenSpec / C4 links never vanish when plan/diff isn't in its own column!
  const projectVisibleId = (rawId: string): string | null => {
    if (visibleIdSet.has(rawId)) return rawId;
    if (rawId.startsWith("plan:") || rawId.startsWith("diff:")) {
      const taskId = `task:${rawId.slice(5)}`;
      if (visibleIdSet.has(taskId)) return taskId;
    }
    return null;
  };

  // Compute projected anchor and trail numbers BEFORE placing columns so plan:/diff: anchors highlight task:
  const projectedAnchorId = rawAnchorId ? projectVisibleId(rawAnchorId) : null;
  const projectedTrailIndexMap = new Map<string, number>();
  openTrailNodeIds.forEach((rawId, idx) => {
    const projected = projectVisibleId(rawId);
    if (projected && !projectedTrailIndexMap.has(projected)) {
      projectedTrailIndexMap.set(projected, idx + 1);
    }
  });

  const colItems = orderGraphColumns(
    rawCols.map((col) => col.items),
    colIndexById,
    graph,
    projectVisibleId,
    dynamicH,
  );
  const span = Math.max(100, dynamicH - 130);
  const layoutNodes: LayoutNode[] = colItems.flatMap((items, colIdx) => {
    const subCols = subColCounts[colIdx];
    const rows = Math.ceil(items.length / subCols);
    const startX = colXs[colIdx] - (subCols - 1) * SUBCOL_OFFSET_X;

    return items.map((node, index) => ({
      node,
      x: Math.round(startX + Math.floor(index / rows) * SUBCOL_OFFSET_X * 2),
      y: graphRowY(index % rows, rows, dynamicH, 78, span),
      column: colIdx,
      trailNumber: projectedTrailIndexMap.get(node.id),
      isFocused: node.id === projectedAnchorId,
      zone: "layer",
    }));
  });
  return {
    W,
    dynamicH,
    colXs,
    layoutNodes,
    visibleIdSet,
    projectVisibleId,
    projectedAnchorId,
    colIndexById,
  };
}

/**
 * Lens 2: "Карта слоёв" (Stratified Architectural Columns)
 * [OpenSpec] -> [ADR] -> [C4 Компоненты] -> [Активные задачи] -> [Дифф и ≠]
 */
export function selectStratifiedGraph(
  graph: RealityGraph,
  opts: {
    anchorNodeId: string | null;
    openTrailNodeIds: string[];
    width?: number;
    height?: number;
  },
): GraphLayoutScene {
  const H = opts.height ?? 640;
  const { anchorNodeId, openTrailNodeIds, width } = opts;
  const { rawCols, archivedTaskCount } = selectColumns(
    graph,
    anchorNodeId,
    openTrailNodeIds,
  );
  const {
    W,
    dynamicH,
    colXs,
    layoutNodes,
    visibleIdSet,
    projectVisibleId,
    projectedAnchorId,
    colIndexById,
  } = placeNodes(graph, rawCols, anchorNodeId, openTrailNodeIds, width, H);
  const layoutEdges = buildStratifiedEdges(
    graph,
    { visibleIdSet, projectVisibleId, projectedAnchorId, colIndexById },
    openTrailNodeIds,
  );
  return {
    width: W,
    height: dynamicH,
    columns: rawCols.map((c, i) => ({
      label: c.label,
      x: colXs[i],
      count: c.items.length,
    })),
    nodes: layoutNodes,
    edges: layoutEdges,
    hiddenArchiveCount: archivedTaskCount,
  };
}
