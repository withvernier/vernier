import type { C4Node } from "@/data/mock-desk-types";
import type {
  GraphEdge,
  GraphNode,
  NodeKind,
  RealityGraph,
} from "./types";

export type ReachDirection = "upstream" | "downstream" | "both";
export type KindLensPresetId = "all" | "architecture" | "delivery";

export const ALL_NODE_KINDS: readonly NodeKind[] = [
  "c4_component",
  "adr",
  "openspec",
  "task",
  "plan",
  "diff",
  "signal",
  "claim",
];

export const KIND_LENS_PRESETS: Record<KindLensPresetId, readonly NodeKind[]> = {
  all: ALL_NODE_KINDS,
  architecture: ["c4_component", "adr", "openspec"],
  delivery: ["task", "plan", "diff", "openspec", "signal", "claim"],
};

export interface ReachabilityResult {
  rootId: string;
  direction: ReachDirection;
  nodeIds: Set<string>;
  distances: Map<string, number>;
  edgeIndices: Set<number>;
  edgeIds: Set<string>;
  upstreamCount: number;
  downstreamCount: number;
}

export interface RouteProbeResult {
  found: boolean;
  directed: boolean;
  nodePath: string[];
  edgeIndices: number[];
  edgeIds: string[];
  hops: number;
}

export interface KindLensResult {
  nodes: GraphNode[];
  edges: GraphEdge[];
  nodeIds: Set<string>;
  edgeIndices: Set<number>;
  graph: RealityGraph;
}

interface IndexedNeighbor {
  nextId: string;
  edgeIndex: number;
  edgeId: string;
}

interface IndexedGraphAdj {
  outgoing: Map<string, IndexedNeighbor[]>;
  incoming: Map<string, IndexedNeighbor[]>;
}

function indexGraphAdjacency(graph: RealityGraph): IndexedGraphAdj {
  const outgoing = new Map<string, IndexedNeighbor[]>();
  const incoming = new Map<string, IndexedNeighbor[]>();
  let idx = 0;
  for (const edge of graph.edgesById.values()) {
    const edgeIndex = idx++;
    if (!graph.nodesById.has(edge.from) || !graph.nodesById.has(edge.to)) {
      continue;
    }
    let outList = outgoing.get(edge.from);
    if (!outList) {
      outList = [];
      outgoing.set(edge.from, outList);
    }
    outList.push({ nextId: edge.to, edgeIndex, edgeId: edge.id });

    let inList = incoming.get(edge.to);
    if (!inList) {
      inList = [];
      incoming.set(edge.to, inList);
    }
    inList.push({ nextId: edge.from, edgeIndex, edgeId: edge.id });
  }
  return { outgoing, incoming };
}

function bfsTraverse(
  rootId: string,
  maxDepth: number,
  neighborsOf: (nodeId: string) => IndexedNeighbor[],
): {
  nodeIds: Set<string>;
  distances: Map<string, number>;
  edgeIndices: Set<number>;
  edgeIds: Set<string>;
} {
  const distances = new Map<string, number>([[rootId, 0]]);
  const nodeIds = new Set<string>([rootId]);
  const edgeIndices = new Set<number>();
  const edgeIds = new Set<string>();
  const queue: string[] = [rootId];
  let head = 0;

  while (head < queue.length) {
    const current = queue[head++];
    const depth = distances.get(current) ?? 0;
    if (depth >= maxDepth) continue;

    for (const step of neighborsOf(current)) {
      const prevDist = distances.get(step.nextId);
      if (prevDist === undefined) {
        distances.set(step.nextId, depth + 1);
        nodeIds.add(step.nextId);
        queue.push(step.nextId);
      }
      if (prevDist === undefined || prevDist <= maxDepth) {
        edgeIndices.add(step.edgeIndex);
        edgeIds.add(step.edgeId);
      }
    }
  }
  return { nodeIds, distances, edgeIndices, edgeIds };
}

export function computeReachability(
  graph: RealityGraph,
  rootId: string,
  direction: ReachDirection = "both",
  maxDepth = 6,
): ReachabilityResult {
  const safeMaxDepth = Math.max(0, Math.floor(maxDepth));
  if (!graph.nodesById.has(rootId)) {
    return {
      rootId,
      direction,
      nodeIds: new Set<string>(),
      distances: new Map<string, number>(),
      edgeIndices: new Set<number>(),
      edgeIds: new Set<string>(),
      upstreamCount: 0,
      downstreamCount: 0,
    };
  }

  const { outgoing, incoming } = indexGraphAdjacency(graph);
  const upstream = bfsTraverse(rootId, safeMaxDepth, (id) => incoming.get(id) ?? []);
  const downstream = bfsTraverse(rootId, safeMaxDepth, (id) => outgoing.get(id) ?? []);
  const upstreamCount = Math.max(0, upstream.distances.size - 1);
  const downstreamCount = Math.max(0, downstream.distances.size - 1);

  if (direction === "upstream") {
    return {
      rootId,
      direction,
      ...upstream,
      upstreamCount,
      downstreamCount,
    };
  }
  if (direction === "downstream") {
    return {
      rootId,
      direction,
      ...downstream,
      upstreamCount,
      downstreamCount,
    };
  }

  const both = bfsTraverse(rootId, safeMaxDepth, (id) => [
    ...(outgoing.get(id) ?? []),
    ...(incoming.get(id) ?? []),
  ]);
  return {
    rootId,
    direction,
    ...both,
    upstreamCount,
    downstreamCount,
  };
}

function bfsShortestPath(
  sourceId: string,
  targetId: string,
  maxDepth: number,
  neighborsOf: (nodeId: string) => IndexedNeighbor[],
): { nodePath: string[]; edgeIndices: number[]; edgeIds: string[] } | null {
  const depthById = new Map<string, number>([[sourceId, 0]]);
  const parentById = new Map<
    string,
    { prevId: string; edgeIndex: number; edgeId: string }
  >();
  const queue: string[] = [sourceId];
  let head = 0;

  while (head < queue.length) {
    const current = queue[head++];
    const depth = depthById.get(current) ?? 0;
    if (depth >= maxDepth) continue;

    for (const step of neighborsOf(current)) {
      if (depthById.has(step.nextId)) continue;
      depthById.set(step.nextId, depth + 1);
      parentById.set(step.nextId, {
        prevId: current,
        edgeIndex: step.edgeIndex,
        edgeId: step.edgeId,
      });
      if (step.nextId === targetId) {
        const nodePath: string[] = [targetId];
        const edgeIndices: number[] = [];
        const edgeIds: string[] = [];
        let cursor = targetId;
        while (cursor !== sourceId) {
          const link = parentById.get(cursor);
          if (!link) break;
          edgeIndices.push(link.edgeIndex);
          edgeIds.push(link.edgeId);
          nodePath.push(link.prevId);
          cursor = link.prevId;
        }
        nodePath.reverse();
        edgeIndices.reverse();
        edgeIds.reverse();
        return { nodePath, edgeIndices, edgeIds };
      }
      queue.push(step.nextId);
    }
  }
  return null;
}

export function findShortestRoute(
  graph: RealityGraph,
  sourceId: string,
  targetId: string,
  maxDepth = 12,
): RouteProbeResult {
  const safeMaxDepth = Math.max(0, Math.floor(maxDepth));
  if (!graph.nodesById.has(sourceId) || !graph.nodesById.has(targetId)) {
    return {
      found: false,
      directed: false,
      nodePath: [],
      edgeIndices: [],
      edgeIds: [],
      hops: 0,
    };
  }
  if (sourceId === targetId) {
    return {
      found: true,
      directed: true,
      nodePath: [sourceId],
      edgeIndices: [],
      edgeIds: [],
      hops: 0,
    };
  }

  const { outgoing, incoming } = indexGraphAdjacency(graph);
  const directedHit = bfsShortestPath(
    sourceId,
    targetId,
    safeMaxDepth,
    (id) => outgoing.get(id) ?? [],
  );
  if (directedHit) {
    return {
      found: true,
      directed: true,
      nodePath: directedHit.nodePath,
      edgeIndices: directedHit.edgeIndices,
      edgeIds: directedHit.edgeIds,
      hops: directedHit.nodePath.length - 1,
    };
  }

  const undirectedHit = bfsShortestPath(sourceId, targetId, safeMaxDepth, (id) => [
    ...(outgoing.get(id) ?? []),
    ...(incoming.get(id) ?? []),
  ]);
  if (undirectedHit) {
    return {
      found: true,
      directed: false,
      nodePath: undirectedHit.nodePath,
      edgeIndices: undirectedHit.edgeIndices,
      edgeIds: undirectedHit.edgeIds,
      hops: undirectedHit.nodePath.length - 1,
    };
  }

  return {
    found: false,
    directed: false,
    nodePath: [],
    edgeIndices: [],
    edgeIds: [],
    hops: 0,
  };
}

export function filterByKindLens(
  graph: RealityGraph,
  allowedKinds: ReadonlySet<string>,
): KindLensResult {
  const nodesById = new Map<string, GraphNode>();
  const nodes: GraphNode[] = [];
  const nodeIds = new Set<string>();

  for (const node of graph.nodesById.values()) {
    if (!allowedKinds.has(node.kind)) continue;
    nodesById.set(node.id, node);
    nodes.push(node);
    nodeIds.add(node.id);
  }

  const edgesById = new Map<string, GraphEdge>();
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();
  const edges: GraphEdge[] = [];
  const edgeIndices = new Set<number>();

  let idx = 0;
  for (const edge of graph.edgesById.values()) {
    const edgeIndex = idx++;
    if (!nodeIds.has(edge.from) || !nodeIds.has(edge.to)) continue;
    edgesById.set(edge.id, edge);
    edges.push(edge);
    edgeIndices.add(edgeIndex);

    const fromAdj = adjByNodeId.get(edge.from) ?? [];
    fromAdj.push(edge);
    adjByNodeId.set(edge.from, fromAdj);

    const toAdj = adjByNodeId.get(edge.to) ?? [];
    toAdj.push(edge);
    adjByNodeId.set(edge.to, toAdj);

    outDegreeByNodeId.set(edge.from, (outDegreeByNodeId.get(edge.from) ?? 0) + 1);
    const fromNode = nodesById.get(edge.from);
    const toNode = nodesById.get(edge.to);
    if (fromNode && toNode && !fromNode.isArchived && !toNode.isArchived) {
      activeDegreeByNodeId.set(edge.from, (activeDegreeByNodeId.get(edge.from) ?? 0) + 1);
      activeDegreeByNodeId.set(edge.to, (activeDegreeByNodeId.get(edge.to) ?? 0) + 1);
    }
  }

  const c4Nodes = allowedKinds.has("c4_component") ? graph.c4Nodes : [];
  return {
    nodes,
    edges,
    nodeIds,
    edgeIndices,
    graph: {
      nodesById,
      edgesById,
      adjByNodeId,
      outDegreeByNodeId,
      activeDegreeByNodeId,
      c4Nodes,
      adrMediation: graph.adrMediation,
    },
  };
}

export function buildC4RelationGraph(
  c4Nodes: C4Node[],
  relations: ReadonlyArray<{ from: string; to: string; label: string }>,
  sourceGraph?: RealityGraph,
): RealityGraph {
  const nodesById = new Map<string, GraphNode>();
  const edgesById = new Map<string, GraphEdge>();
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();

  for (const c4 of c4Nodes) {
    const id = `c4:${c4.id}`;
    nodesById.set(id, {
      id,
      kind: "c4_component",
      layer: "boundary",
      badge: c4.id,
      title: c4.label,
      subtitle: c4.tech,
      tone: "c4",
      sheetId: id,
      sheetTarget: { kind: "c4", nodeId: c4.id },
      integrity: "trusted",
      confidentiality: "public",
      meta: { c4Node: c4 },
    });
  }

  const pushEdge = (from: string, to: string, label: string, kind: "c4_depends_on" | "c4_divergence") => {
    if (!nodesById.has(from) || !nodesById.has(to)) return;
    const id = `${from}--${kind}-->${to}`;
    if (edgesById.has(id)) return;
    const edge: GraphEdge = {
      id,
      from,
      to,
      kind,
      forwardLabel: label,
      reverseLabel: label,
      tier: kind === "c4_divergence" ? "conflict" : "declared",
      weight: 1,
      provenance: { source: kind === "c4_divergence" ? "reflexion_ast" : "architecture.yaml" },
      integrity: "trusted",
      confidentiality: "public",
    };
    edgesById.set(id, edge);
    const fromAdj = adjByNodeId.get(from) ?? [];
    fromAdj.push(edge);
    adjByNodeId.set(from, fromAdj);
    const toAdj = adjByNodeId.get(to) ?? [];
    toAdj.push(edge);
    adjByNodeId.set(to, toAdj);
    outDegreeByNodeId.set(from, (outDegreeByNodeId.get(from) ?? 0) + 1);
    activeDegreeByNodeId.set(from, (activeDegreeByNodeId.get(from) ?? 0) + 1);
    activeDegreeByNodeId.set(to, (activeDegreeByNodeId.get(to) ?? 0) + 1);
  };

  for (const rel of relations) {
    pushEdge(`c4:${rel.from}`, `c4:${rel.to}`, rel.label, "c4_depends_on");
  }
  if (sourceGraph) {
    for (const edge of sourceGraph.edgesById.values()) {
      if (edge.kind === "c4_divergence") {
        pushEdge(edge.from, edge.to, edge.forwardLabel, "c4_divergence");
      }
    }
  }

  return {
    nodesById,
    edgesById,
    adjByNodeId,
    outDegreeByNodeId,
    activeDegreeByNodeId,
    c4Nodes,
  };
}

export function buildRouteStepBadges(
  routeActive: boolean,
  routeResult: RouteProbeResult | null,
  sourceId: string | null,
  stripC4Prefix = false,
): Map<string, string> {
  const map = new Map<string, string>();
  const norm = (id: string) => (stripC4Prefix ? id.replace(/^c4:/, "") : id);
  if (routeActive && routeResult?.found) {
    const path = routeResult.nodePath;
    path.forEach((id, idx) =>
      map.set(norm(id), idx === 0 ? "A" : idx === path.length - 1 ? "B" : `${idx}`),
    );
  } else if (routeActive && sourceId) {
    map.set(norm(sourceId), "A");
  }
  return map;
}

export function collectRouteEdgeMatches(
  nodePath: string[],
  edges: ReadonlyArray<{ id: string; from: string; to: string }>,
  stripC4Prefix = false,
): Set<string> {
  const matched = new Set<string>();
  const ids = stripC4Prefix ? nodePath.map((id) => id.replace(/^c4:/, "")) : nodePath;
  for (let i = 0; i < ids.length - 1; i++) {
    const a = ids[i];
    const b = ids[i + 1];
    for (const edge of edges) {
      if ((edge.from === a && edge.to === b) || (edge.from === b && edge.to === a)) {
        matched.add(edge.id);
      }
    }
  }
  return matched;
}
