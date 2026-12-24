import { graphlib, layout } from "@dagrejs/dagre";
import { mean } from "es-toolkit";
import { MultiDirectedGraph } from "graphology";
import type { GraphEdge, GraphNode, RealityGraph } from "./types";

export type ReachDirection = "upstream" | "downstream" | "both";

type EdgeRef = { edgeIndex: number; edgeId: string };
type GraphStep = EdgeRef & { nextId: string };
type QueryGraph = MultiDirectedGraph<object, EdgeRef>;

export function createQueryGraph(graph: RealityGraph): QueryGraph {
  const indexed = new MultiDirectedGraph<object, EdgeRef>();
  for (const id of graph.nodesById.keys()) indexed.addNode(id);
  let index = 0;
  for (const edge of graph.edgesById.values()) {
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

  for (const edge of edges) {
    const { from, to } = edge;
    outDegreeByNodeId.set(from, (outDegreeByNodeId.get(from) ?? 0) + 1);
    const fromNode = nodesById.get(from);
    const toNode = nodesById.get(to);
    const bothActive =
      fromNode && toNode && !fromNode.isArchived && !toNode.isArchived;
    for (const id of [from, to]) {
      const adj = adjByNodeId.get(id);
      if (adj) adj.push(edge);
      else adjByNodeId.set(id, [edge]);
      if (bothActive)
        activeDegreeByNodeId.set(id, (activeDegreeByNodeId.get(id) ?? 0) + 1);
    }
  }
  return { adjByNodeId, outDegreeByNodeId, activeDegreeByNodeId };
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

  const dag = new graphlib.Graph({ multigraph: true });
  dag.setGraph({ rankdir: "LR", ranker: "longest-path" });
  // The sink fixes each rank by its distance from the last semantic column.
  let sink = "layout:sink";
  while (columnById.has(sink)) sink += ":";
  dag.setNode(sink, { width: 1, height: 1 });
  for (const [id, column] of columnById) {
    dag.setNode(id, { width: 1, height: 1 });
    dag.setEdge(id, sink, { minlen: columns.length - column });
  }

  let edgeIndex = 0;
  for (const edge of graph.edgesById.values()) {
    if (edge.kind === "mentions") continue;
    const from = projectId(edge.from);
    const to = projectId(edge.to);
    if (from === null || to === null) continue;
    const fromColumn = columnById.get(from);
    const toColumn = columnById.get(to);
    if (
      fromColumn === undefined ||
      toColumn === undefined ||
      fromColumn === toColumn
    )
      continue;

    const [left, right] = fromColumn < toColumn ? [from, to] : [to, from];
    dag.setEdge(
      left,
      right,
      { minlen: Math.abs(toColumn - fromColumn) },
      String(edgeIndex++),
    );
  }
  if (edgeIndex === 0) return columns;

  // Preserve the scene's two-pass row ordering while Dagre places each rank.
  const ordered = stratifiedRowOrder(
    columns,
    columnById,
    graph,
    projectId,
    height,
  );
  layout(dag, {
    customOrder: (ranked) => {
      const nextOrder = new Map<number, number>();
      for (const items of ordered) {
        items.forEach(({ id }, index) => {
          const node = ranked.node(id);
          node.order = index;
          if (node.rank !== undefined) nextOrder.set(node.rank, index + 1);
        });
      }
      for (const id of ranked.nodes()) {
        const node = ranked.node(id);
        if (node.rank === undefined || node.order !== undefined) continue;
        node.order = nextOrder.get(node.rank) ?? 0;
        nextOrder.set(node.rank, node.order + 1);
      }
    },
  });
  return columns.map((items) =>
    [...items].sort((a, b) => dag.node(a.id).y - dag.node(b.id).y),
  );
}
