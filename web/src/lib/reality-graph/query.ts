import type { C4Node } from "@/data/mock-desk-types";
import {
  createQueryGraph,
  indexGraphEdges,
  type ReachDirection,
  traceReachability,
  traceRoute,
} from "./graph-engine";
import type { GraphEdge, GraphNode, NodeKind, RealityGraph } from "./types";

export type { ReachDirection } from "./graph-engine";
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

export const KIND_LENS_PRESETS: Record<KindLensPresetId, readonly NodeKind[]> =
  {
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

export function computeReachability(
  graph: RealityGraph,
  rootId: string,
  direction: ReachDirection = "both",
  maxDepth = 6,
): ReachabilityResult {
  const safeMaxDepth = Math.max(0, Math.floor(maxDepth));
  const indexed = createQueryGraph(graph);
  const upstream = traceReachability(indexed, rootId, "upstream", safeMaxDepth);
  const downstream = traceReachability(
    indexed,
    rootId,
    "downstream",
    safeMaxDepth,
  );
  const reach =
    direction === "upstream"
      ? upstream
      : direction === "downstream"
        ? downstream
        : traceReachability(indexed, rootId, "both", safeMaxDepth);
  return {
    rootId,
    direction,
    ...reach,
    upstreamCount: Math.max(0, upstream.distances.size - 1),
    downstreamCount: Math.max(0, downstream.distances.size - 1),
  };
}

export function findShortestRoute(
  graph: RealityGraph,
  sourceId: string,
  targetId: string,
  maxDepth = 12,
): RouteProbeResult {
  if (graph.nodesById.has(sourceId) && graph.nodesById.has(targetId)) {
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

    const safeMaxDepth = Math.max(0, Math.floor(maxDepth));
    const indexed = createQueryGraph(graph);
    for (const direction of ["downstream", "both"] as const) {
      const route = traceRoute(
        indexed,
        sourceId,
        targetId,
        direction,
        safeMaxDepth,
      );
      if (route) {
        return {
          found: true,
          directed: direction === "downstream",
          ...route,
          hops: route.nodePath.length - 1,
        };
      }
    }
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
  const edges: GraphEdge[] = [];
  const edgeIndices = new Set<number>();

  let idx = 0;
  for (const edge of graph.edgesById.values()) {
    const edgeIndex = idx++;
    if (!nodeIds.has(edge.from) || !nodeIds.has(edge.to)) continue;
    edgesById.set(edge.id, edge);
    edges.push(edge);
    edgeIndices.add(edgeIndex);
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
      ...indexGraphEdges(nodesById, edges),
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

  const pushEdge = (
    from: string,
    to: string,
    label: string,
    kind: "c4_depends_on" | "c4_divergence",
  ) => {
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
      provenance: {
        source:
          kind === "c4_divergence" ? "reflexion_ast" : "architecture.yaml",
      },
      integrity: "trusted",
      confidentiality: "public",
    };
    edgesById.set(id, edge);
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
    ...indexGraphEdges(nodesById, edgesById.values()),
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
      map.set(
        norm(id),
        idx === 0 ? "A" : idx === path.length - 1 ? "B" : `${idx}`,
      ),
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
  const ids = stripC4Prefix
    ? nodePath.map((id) => id.replace(/^c4:/, ""))
    : nodePath;
  for (let i = 0; i < ids.length - 1; i++) {
    const a = ids[i];
    const b = ids[i + 1];
    for (const edge of edges) {
      if (
        (edge.from === a && edge.to === b) ||
        (edge.from === b && edge.to === a)
      ) {
        matched.add(edge.id);
      }
    }
  }
  return matched;
}
