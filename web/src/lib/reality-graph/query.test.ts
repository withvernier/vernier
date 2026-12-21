import { describe, expect, it } from "bun:test";
import type { C4Node } from "@/data/mock-desk-types";
import {
  ALL_NODE_KINDS,
  KIND_LENS_PRESETS,
  buildC4RelationGraph,
  computeReachability,
  filterByKindLens,
  findShortestRoute,
  selectStratifiedGraph,
  type GraphEdge,
  type GraphNode,
  type NodeKind,
  type RealityGraph,
} from "@/lib/reality-graph";

function makeNode(id: string, kind: NodeKind = "c4_component"): GraphNode {
  return {
    id,
    kind,
    layer: kind === "c4_component" ? "boundary" : kind === "adr" || kind === "openspec" ? "intent" : "work",
    badge: id,
    title: `Node ${id}`,
    subtitle: kind,
    tone: kind === "c4_component" ? "c4" : "l2",
    sheetId: id,
    integrity: "trusted",
    confidentiality: "public",
  };
}

function makeGraph(
  nodes: Array<{ id: string; kind?: NodeKind }>,
  edges: Array<{ from: string; to: string; id?: string }>,
): RealityGraph {
  const nodesById = new Map<string, GraphNode>();
  const edgesById = new Map<string, GraphEdge>();
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();

  for (const n of nodes) {
    nodesById.set(n.id, makeNode(n.id, n.kind ?? "c4_component"));
  }
  edges.forEach((e, idx) => {
    const id = e.id ?? `e${idx}:${e.from}->${e.to}`;
    const edge: GraphEdge = {
      id,
      from: e.from,
      to: e.to,
      kind: "c4_depends_on",
      forwardLabel: "depends on",
      reverseLabel: "used by",
      tier: "declared",
      weight: 1,
      provenance: { source: "architecture.yaml" },
      integrity: "trusted",
      confidentiality: "public",
    };
    edgesById.set(id, edge);
    adjByNodeId.set(e.from, [...(adjByNodeId.get(e.from) ?? []), edge]);
    adjByNodeId.set(e.to, [...(adjByNodeId.get(e.to) ?? []), edge]);
    outDegreeByNodeId.set(e.from, (outDegreeByNodeId.get(e.from) ?? 0) + 1);
    activeDegreeByNodeId.set(e.from, (activeDegreeByNodeId.get(e.from) ?? 0) + 1);
    activeDegreeByNodeId.set(e.to, (activeDegreeByNodeId.get(e.to) ?? 0) + 1);
  });

  return {
    nodesById,
    edgesById,
    adjByNodeId,
    outDegreeByNodeId,
    activeDegreeByNodeId,
    c4Nodes: [],
  };
}

describe("reality-graph/query: computeReachability", () => {
  it("traverses upstream, downstream, and both directions with exact hop distances and counts", () => {
    // A -> B -> C -> D, and X -> B, and isolated Z
    const graph = makeGraph(
      [{ id: "A" }, { id: "B" }, { id: "C" }, { id: "D" }, { id: "X" }, { id: "Z" }],
      [
        { from: "A", to: "B" }, // 0
        { from: "B", to: "C" }, // 1
        { from: "C", to: "D" }, // 2
        { from: "X", to: "B" }, // 3
      ],
    );

    const down = computeReachability(graph, "B", "downstream", 6);
    expect(down.rootId).toBe("B");
    expect(down.direction).toBe("downstream");
    expect([...down.nodeIds].sort()).toEqual(["B", "C", "D"]);
    expect(down.distances.get("B")).toBe(0);
    expect(down.distances.get("C")).toBe(1);
    expect(down.distances.get("D")).toBe(2);
    expect([...down.edgeIndices].sort()).toEqual([1, 2]);
    expect(down.upstreamCount).toBe(2);
    expect(down.downstreamCount).toBe(2);

    const up = computeReachability(graph, "B", "upstream", 6);
    expect([...up.nodeIds].sort()).toEqual(["A", "B", "X"]);
    expect(up.distances.get("A")).toBe(1);
    expect(up.distances.get("X")).toBe(1);
    expect([...up.edgeIndices].sort()).toEqual([0, 3]);
    expect(up.upstreamCount).toBe(2);
    expect(up.downstreamCount).toBe(2);

    const both = computeReachability(graph, "B", "both", 1);
    expect([...both.nodeIds].sort()).toEqual(["A", "B", "C", "X"]);
    expect(both.nodeIds.has("D")).toBe(false);
    expect(both.nodeIds.has("Z")).toBe(false);
  });

  it("terminates safely on directed cycles and handles isolated or missing nodes", () => {
    const graph = makeGraph(
      [{ id: "A" }, { id: "B" }, { id: "C" }, { id: "SOLO" }],
      [
        { from: "A", to: "B" },
        { from: "B", to: "C" },
        { from: "C", to: "A" },
      ],
    );

    const cyclic = computeReachability(graph, "A", "downstream", 6);
    expect([...cyclic.nodeIds].sort()).toEqual(["A", "B", "C"]);
    expect(cyclic.distances.get("A")).toBe(0);
    expect(cyclic.distances.get("B")).toBe(1);
    expect(cyclic.distances.get("C")).toBe(2);
    expect(cyclic.upstreamCount).toBe(2);
    expect(cyclic.downstreamCount).toBe(2);
    expect(cyclic.edgeIndices.size).toBe(3);

    const solo = computeReachability(graph, "SOLO", "both", 6);
    expect([...solo.nodeIds]).toEqual(["SOLO"]);
    expect(solo.edgeIndices.size).toBe(0);
    expect(solo.upstreamCount).toBe(0);
    expect(solo.downstreamCount).toBe(0);

    const missing = computeReachability(graph, "UNKNOWN", "both", 6);
    expect(missing.nodeIds.size).toBe(0);
    expect(missing.distances.size).toBe(0);
  });
});

describe("reality-graph/query: findShortestRoute", () => {
  it("finds shortest directed route, falls back to undirected when needed, and reports missing routes", () => {
    // A -> B -> D (2 hops), A -> C -> E -> D (3 hops), F -> D (only undirected from A via D), SOLO isolated
    const graph = makeGraph(
      [{ id: "A" }, { id: "B" }, { id: "C" }, { id: "D" }, { id: "E" }, { id: "F" }, { id: "SOLO" }],
      [
        { from: "A", to: "B" }, // 0
        { from: "B", to: "D" }, // 1
        { from: "A", to: "C" }, // 2
        { from: "C", to: "E" }, // 3
        { from: "E", to: "D" }, // 4
        { from: "F", to: "D" }, // 5
      ],
    );

    const directed = findShortestRoute(graph, "A", "D");
    expect(directed.found).toBe(true);
    expect(directed.directed).toBe(true);
    expect(directed.nodePath).toEqual(["A", "B", "D"]);
    expect(directed.edgeIndices).toEqual([0, 1]);
    expect(directed.hops).toBe(2);

    const undirected = findShortestRoute(graph, "A", "F");
    expect(undirected.found).toBe(true);
    expect(undirected.directed).toBe(false);
    expect(undirected.nodePath).toEqual(["A", "B", "D", "F"]);
    expect(undirected.edgeIndices).toEqual([0, 1, 5]);
    expect(undirected.hops).toBe(3);

    const selfRoute = findShortestRoute(graph, "A", "A");
    expect(selfRoute).toEqual({
      found: true,
      directed: true,
      nodePath: ["A"],
      edgeIndices: [],
      edgeIds: [],
      hops: 0,
    });

    const disconnected = findShortestRoute(graph, "A", "SOLO");
    expect(disconnected.found).toBe(false);
    expect(disconnected.nodePath).toEqual([]);
    expect(disconnected.hops).toBe(0);

    const depthLimited = findShortestRoute(graph, "A", "D", 1);
    expect(depthLimited.found).toBe(false);
  });

  it("handles cycles without looping infinitely", () => {
    const graph = makeGraph(
      [{ id: "A" }, { id: "B" }, { id: "C" }, { id: "D" }],
      [
        { from: "A", to: "B" },
        { from: "B", to: "A" },
        { from: "C", to: "D" },
      ],
    );
    const missing = findShortestRoute(graph, "A", "D");
    expect(missing.found).toBe(false);
  });
});

describe("reality-graph/query: filterByKindLens & 24-component C4 layout", () => {
  it("filters nodes and keeps only edges with both endpoints visible across presets", () => {
    const graph = makeGraph(
      [
        { id: "c4:desk", kind: "c4_component" },
        { id: "adr:ADR-0031", kind: "adr" },
        { id: "spec:mail", kind: "openspec" },
        { id: "task:VRN-774", kind: "task" },
        { id: "diff:VRN-774", kind: "diff" },
      ],
      [
        { from: "adr:ADR-0031", to: "c4:desk" }, // 0: arch
        { from: "adr:ADR-0031", to: "spec:mail" }, // 1: arch
        { from: "task:VRN-774", to: "diff:VRN-774" }, // 2: delivery
        { from: "task:VRN-774", to: "c4:desk" }, // 3: cross
        { from: "task:VRN-774", to: "spec:mail" }, // 4: delivery
      ],
    );

    const arch = filterByKindLens(graph, new Set(KIND_LENS_PRESETS.architecture));
    expect([...arch.nodeIds].sort()).toEqual(["adr:ADR-0031", "c4:desk", "spec:mail"]);
    expect([...arch.edgeIndices].sort()).toEqual([0, 1]);
    expect(arch.graph.nodesById.size).toBe(3);
    expect(arch.graph.edgesById.size).toBe(2);

    const delivery = filterByKindLens(graph, new Set(KIND_LENS_PRESETS.delivery));
    expect([...delivery.nodeIds].sort()).toEqual(["diff:VRN-774", "spec:mail", "task:VRN-774"]);
    expect([...delivery.edgeIndices].sort()).toEqual([2, 4]);

    const all = filterByKindLens(graph, new Set(ALL_NODE_KINDS));
    expect(all.nodes.length).toBe(5);
    expect(all.edges.length).toBe(5);
  });

  it("renders all 24 C4 components in selectStratifiedGraph without truncating at 12", () => {
    const c4List: C4Node[] = Array.from({ length: 24 }, (_, idx) => ({
      id: `comp-${String(idx + 1).padStart(2, "0")}`,
      label: `Component ${idx + 1}`,
      tech: "internal/pkg",
      layer: idx < 5 ? "client" : idx < 20 ? "core" : "storage",
    }));
    const relations = c4List.slice(0, -1).map((c, idx) => ({
      from: c.id,
      to: c4List[idx + 1].id,
      label: "calls",
    }));
    const c4Graph = buildC4RelationGraph(c4List, relations);

    const scene = selectStratifiedGraph(c4Graph, {
      anchorNodeId: "c4:comp-01",
      openTrailNodeIds: ["c4:comp-01"],
    });

    const renderedC4 = scene.nodes.filter((n) => n.node.kind === "c4_component");
    expect(renderedC4).toHaveLength(24);
    expect(scene.columns).toHaveLength(1);
    expect(scene.columns[0].count).toBe(24);
    // Split into 2 sub-columns so cards do not stack into a 24-row tower
    const distinctXs = new Set(renderedC4.map((n) => n.x));
    expect(distinctXs.size).toBe(2);
  });
});
