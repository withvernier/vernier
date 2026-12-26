import { mean } from "es-toolkit";
import { MultiDirectedGraph } from "graphology";
import type { GraphEdge, GraphNode, RealityGraph } from "./types";

export type ReachDirection = "upstream" | "downstream" | "both";

export type EdgeRef = { edgeIndex: number; edgeId: string };
type GraphStep = EdgeRef & { nextId: string };
export type QueryGraph = MultiDirectedGraph<object, EdgeRef>;

declare module "./types" {
  interface RealityGraph {
    graphology?: QueryGraph;
  }
}

const fallbackQueryGraphCache = new WeakMap<RealityGraph, QueryGraph>();

function buildQueryGraph(
  nodesById: ReadonlyMap<string, GraphNode>,
  edges: Iterable<GraphEdge>,
): QueryGraph {
  const indexed = new MultiDirectedGraph<object, EdgeRef>();
  for (const id of nodesById.keys()) indexed.addNode(id);
  let index = 0;
  for (const edge of edges) {
    const edgeIndex = index++;
    if (indexed.hasNode(edge.from) && indexed.hasNode(edge.to)) {
      indexed.addDirectedEdgeWithKey(edgeIndex, edge.from, edge.to, {
        edgeIndex,
        edgeId: edge.id,
      });
    }
  }
  return indexed;
}

export function createQueryGraph(graph: RealityGraph): QueryGraph {
  return buildQueryGraph(graph.nodesById, graph.edgesById.values());
}

export function getQueryGraph(graph: RealityGraph): QueryGraph {
  if (graph.graphology) return graph.graphology;
  const cached = fallbackQueryGraphCache.get(graph);
  if (cached) return cached;
  const built = createQueryGraph(graph);
  fallbackQueryGraphCache.set(graph, built);
  return built;
}

function directionalSteps(
  graph: QueryGraph,
  id: string,
  direction: "upstream" | "downstream",
): GraphStep[] {
  const steps: GraphStep[] = [];
  if (direction === "upstream") {
    graph.forEachInEdge(id, (_, ref, from) =>
      steps.push({ ...ref, nextId: from }),
    );
  } else {
    graph.forEachOutEdge(id, (_, ref, _from, to) =>
      steps.push({ ...ref, nextId: to }),
    );
  }
  // Graphology groups parallel edges by neighbor. Restore source order for route ties.
  return steps.sort((a, b) => a.edgeIndex - b.edgeIndex);
}

function walkGraph(
  graph: QueryGraph,
  rootId: string,
  direction: ReachDirection,
  maxDepth: number,
  visit: (
    from: string,
    step: GraphStep,
    previousDepth: number | undefined,
  ) => boolean | void,
): Map<string, number> {
  const distances = new Map<string, number>([[rootId, 0]]);
  const queue = [{ id: rootId, depth: 0 }];
  for (let head = 0; head < queue.length; head++) {
    const { id, depth } = queue[head];
    if (depth >= maxDepth) continue;

    const steps =
      direction === "both"
        ? [
            ...directionalSteps(graph, id, "downstream"),
            ...directionalSteps(graph, id, "upstream"),
          ]
        : directionalSteps(graph, id, direction);
    for (const step of steps) {
      const previousDepth = distances.get(step.nextId);
      if (previousDepth === undefined) {
        distances.set(step.nextId, depth + 1);
        queue.push({ id: step.nextId, depth: depth + 1 });
      }
      if (visit(id, step, previousDepth)) return distances;
    }
  }
  return distances;
}

export function collectUndirectedNeighbors(
  indexed: QueryGraph,
  nodeId: string,
): string[] {
  if (!indexed.hasNode(nodeId)) return [];
  const neighbors: string[] = [];
  indexed.forEachNeighbor(nodeId, (neighborId) => {
    neighbors.push(neighborId);
  });
  return neighbors.sort();
}

export function traceUndirectedNeighborhood(
  indexed: QueryGraph,
  seedIds: readonly string[],
  maxHops: number,
): Set<string> {
  const distances = new Map<string, number>();
  const visibleNodeIds = new Set<string>();
  const queue: string[] = [];

  for (const seed of seedIds) {
    if (!indexed.hasNode(seed) || distances.has(seed)) continue;
    distances.set(seed, 0);
    visibleNodeIds.add(seed);
    queue.push(seed);
  }

  for (let head = 0; head < queue.length; head++) {
    const current = queue[head];
    const depth = distances.get(current) ?? 0;
    if (depth >= maxHops) continue;

    for (const nextId of collectUndirectedNeighbors(indexed, current)) {
      if (distances.has(nextId)) continue;
      distances.set(nextId, depth + 1);
      visibleNodeIds.add(nextId);
      queue.push(nextId);
    }
  }

  return visibleNodeIds;
}

export function traceReachability(
  indexed: QueryGraph,
  rootId: string,
  direction: ReachDirection,
  maxDepth: number,
) {
  const edgeIndices = new Set<number>();
  const edgeIds = new Set<string>();
  const distances = indexed.hasNode(rootId)
    ? walkGraph(
        indexed,
        rootId,
        direction,
        maxDepth,
        (_, step, previousDepth) => {
          if (previousDepth === undefined || previousDepth <= maxDepth) {
            edgeIndices.add(step.edgeIndex);
            edgeIds.add(step.edgeId);
          }
        },
      )
    : new Map<string, number>();
  return {
    nodeIds: new Set(distances.keys()),
    distances,
    edgeIndices,
    edgeIds,
  };
}

export function traceRoute(
  indexed: QueryGraph,
  sourceId: string,
  targetId: string,
  direction: "downstream" | "both",
  maxDepth: number,
) {
  const parents = new Map<string, EdgeRef & { from: string }>();
  walkGraph(
    indexed,
    sourceId,
    direction,
    maxDepth,
    (from, step, previousDepth) => {
      if (previousDepth !== undefined) return;
      parents.set(step.nextId, {
        from,
        edgeIndex: step.edgeIndex,
        edgeId: step.edgeId,
      });
      return step.nextId === targetId;
    },
  );
  if (!parents.has(targetId)) return null;

  const nodePath = [targetId];
  const edgeIndices: number[] = [];
  const edgeIds: string[] = [];
  for (let link = parents.get(targetId); link; link = parents.get(link.from)) {
    nodePath.push(link.from);
    edgeIndices.push(link.edgeIndex);
    edgeIds.push(link.edgeId);
  }
  return {
    nodePath: nodePath.reverse(),
    edgeIndices: edgeIndices.reverse(),
    edgeIds: edgeIds.reverse(),
  };
}

export function indexGraphEdges(
  nodesById: ReadonlyMap<string, GraphNode>,
  edges: Iterable<GraphEdge>,
) {
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();
  const graphology = new MultiDirectedGraph<object, EdgeRef>();

  for (const id of nodesById.keys()) {
    adjByNodeId.set(id, []);
    outDegreeByNodeId.set(id, 0);
    activeDegreeByNodeId.set(id, 0);
    graphology.addNode(id);
  }

  let index = 0;
  for (const edge of edges) {
    const edgeIndex = index++;
    const { from, to } = edge;
    const fromNode = nodesById.get(from);
    const toNode = nodesById.get(to);
    if (fromNode && toNode) {
      graphology.addDirectedEdgeWithKey(edgeIndex, from, to, {
        edgeIndex,
        edgeId: edge.id,
      });
    }
    outDegreeByNodeId.set(from, (outDegreeByNodeId.get(from) ?? 0) + 1);
    const bothActive =
      fromNode && toNode && !fromNode.isArchived && !toNode.isArchived;
    for (const id of [from, to]) {
      const adj = adjByNodeId.get(id);
      if (adj) adj.push(edge);
      else adjByNodeId.set(id, [edge]);
      if (bothActive) {
        activeDegreeByNodeId.set(id, (activeDegreeByNodeId.get(id) ?? 0) + 1);
      }
    }
  }
  return { adjByNodeId, outDegreeByNodeId, activeDegreeByNodeId, graphology };
}

export function graphRowY(
  index: number,
  count: number,
  height: number,
  top: number,
  span: number,
) {
  return count <= 1
    ? height / 2
    : Math.round(top + index * (span / (count - 1)));
}

function hasCrossColumnStructuralEdge(
  columnById: ReadonlyMap<string, number>,
  graph: RealityGraph,
  projectId: (id: string) => string | null,
): boolean {
  for (const edge of graph.edgesById.values()) {
    if (edge.kind === "mentions") continue;
    const from = projectId(edge.from);
    const to = projectId(edge.to);
    if (from === null || to === null) continue;
    const fromColumn = columnById.get(from);
    const toColumn = columnById.get(to);
    if (
      fromColumn !== undefined &&
      toColumn !== undefined &&
      fromColumn !== toColumn
    ) {
      return true;
    }
  }
  return false;
}

function stratifiedRowOrder(
  columns: GraphNode[][],
  columnById: ReadonlyMap<string, number>,
  graph: RealityGraph,
  projectId: (id: string) => string | null,
  height: number,
) {
  const ys = new Map<string, number>();
  const span = Math.max(100, height - 130);
  const assignRows = (items: GraphNode[]) => {
    items.forEach((node, row) => {
      ys.set(node.id, graphRowY(row, items.length, height, 78, span));
    });
  };
  const ordered = columns.map((items) => [...items]);
  ordered.forEach(assignRows);

  const neighborYs = (
    id: string,
    includeColumn: (column: number) => boolean,
  ) => {
    const aliases = [id];
    if (id.startsWith("task:")) {
      const code = id.slice(5);
      aliases.push(
        ...[`plan:${code}`, `diff:${code}`].filter(
          (child) => !columnById.has(child),
        ),
      );
    }
    const positions: number[] = [];
    for (const alias of aliases) {
      for (const edge of graph.adjByNodeId.get(alias) ?? []) {
        if (edge.kind === "mentions") continue;
        const other = projectId(edge.from === alias ? edge.to : edge.from);
        if (!other || other === id) continue;
        const column = columnById.get(other);
        const y = ys.get(other);
        if (column !== undefined && includeColumn(column) && y !== undefined)
          positions.push(y);
      }
    }
    return positions;
  };

  const reorder = (
    items: GraphNode[],
    includeColumn: (column: number) => boolean,
  ) => {
    if (items.length < 2) return;
    const scores = new Map(
      items.map(({ id }) => {
        const neighbors = neighborYs(id, includeColumn);
        return [
          id,
          neighbors.length ? mean(neighbors) : (ys.get(id) ?? height / 2),
        ];
      }),
    );
    items.sort((a, b) => {
      const delta =
        (scores.get(a.id) ?? height / 2) - (scores.get(b.id) ?? height / 2);
      return Math.abs(delta) > 0.001 ? delta : 0;
    });
    assignRows(items);
  };
  for (let col = 1; col < ordered.length; col++) {
    reorder(ordered[col], (other) => other < col);
  }
  for (let col = ordered.length - 2; col >= 0; col--) {
    reorder(ordered[col], (other) => other > col);
  }
  return ordered;
}

export function orderGraphColumns(
  columns: GraphNode[][],
  columnById: ReadonlyMap<string, number>,
  graph: RealityGraph,
  projectId: (id: string) => string | null,
  height: number,
): GraphNode[][] {
  if (columns.length < 2) return columns;
  if (!hasCrossColumnStructuralEdge(columnById, graph, projectId)) {
    return columns;
  }
  return stratifiedRowOrder(columns, columnById, graph, projectId, height);
}
