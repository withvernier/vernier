import type { EdgeKind, GraphEdge, GraphNode, NodeKind, RealityGraph } from "./types";

export interface AdrMediatedSpecBridge {
  specNode: GraphNode;
  adrNode: GraphNode;
  specEdge: GraphEdge;
  isForward: boolean;
}

export function collectAdrMediatedSpecBridges(
  graph: RealityGraph,
  anchorNode: GraphNode,
  discoveredAdrIds: Iterable<string>,
  hasDirectSpec: (specId: string) => boolean,
): AdrMediatedSpecBridge[] {
  if (anchorNode.integrity !== "trusted" || !work.includes(anchorNode.kind)) return [];
  const results: AdrMediatedSpecBridge[] = [];
  for (const adrId of discoveredAdrIds) {
    const adrNode = graph.nodesById.get(adrId);
    if (!adrNode || adrNode.kind !== "adr" || adrNode.integrity !== "trusted") {
      continue;
    }
    for (const edge of graph.adjByNodeId.get(adrId) ?? []) {
      if (
        edge.kind !== "governs_capability" ||
        edge.integrity !== "trusted" ||
        edge.tier === "inferred"
      ) {
        continue;
      }
      const isForward = edge.from === adrId;
      const specId = isForward ? edge.to : edge.from;
      if (specId === anchorNode.id || hasDirectSpec(specId)) continue;
      const specNode = graph.nodesById.get(specId);
      if (!specNode || specNode.kind !== "openspec") continue;
      results.push({ specNode, adrNode, specEdge: edge, isForward });
    }
  }
  return results;
}

// A rule is directional. The lookup key is the middle node, and the two
// edge kinds are listed in traversal order. "*" accepts any trusted edge.
type Rule = readonly [
  from: readonly NodeKind[],
  first: readonly EdgeKind[] | "*",
  second: readonly EdgeKind[] | "*",
  to: readonly NodeKind[],
  when?: (mid: GraphNode, second: GraphEdge, target: GraphNode) => boolean,
];

const artifacts = ["plan", "diff"] as const;
const work: readonly NodeKind[] = ["task", ...artifacts];
const documents = ["adr", "openspec"] as const;
const owns = ["has_plan", "has_diff"] as const;
const traces = ["references_adr", "modifies_capability", "verifies_scenario"] as const;
const claims = ["contradicts", "supports", "applies_to"] as const;
const dependencies = ["concurrent_touch", "unblocks", "consumes_input", "belongs_to_group", "supersedes_task"] as const;
const adrLinks = ["references_adr", "verifies_scenario", "supports", "contradicts"] as const;
const activeTarget = (_mid: GraphNode, _edge: GraphEdge, target: GraphNode) =>
  target.kind !== "task" || !target.isArchived;
const activeMiddle = (mid: GraphNode) => !mid.isArchived;
const conflict: Rule = [
  ["c4_component"], ["touches_component"], "*", ["claim"],
  (_, edge) => edge.tier === "conflict",
];
const viaArtifact: Rule[] = [
  [["task"], owns, traces, documents],
  [documents, traces, owns, ["task"], activeTarget],
];

const bridges: Partial<Record<NodeKind, Rule[]>> = {
  c4_component: [
    [work, ["touches_component"], ["governs_component"], ["adr"]],
    [work, ["touches_component"], ["implements_capability"], ["openspec"]],
    [documents, "*", ["touches_component"], ["task"], activeTarget],
  ],
  plan: viaArtifact,
  diff: [...viaArtifact, conflict],
  task: [
    conflict,
    [artifacts, owns, ["touches_component"], ["c4_component"]],
    [artifacts, owns, owns, artifacts],
    [artifacts, owns, claims, ["claim"]],
    [artifacts, owns, dependencies, ["task"]],
    [artifacts, owns, ["references_adr", "modifies_capability", "contradicts", "supports"], documents],
    [["c4_component"], ["touches_component"], owns, artifacts, activeMiddle],
    [["claim"], claims, owns, artifacts],
    [["task"], dependencies, owns, artifacts, activeMiddle],
  ],
  openspec: [
    [["adr"], ["governs_capability"], ["implements_capability"], ["c4_component"]],
    [["c4_component"], ["implements_capability"], ["governs_capability"], ["adr"]],
  ],
  adr: [
    [["openspec"], ["governs_capability"], ["governs_component"], ["c4_component"]],
    [["c4_component"], ["governs_component"], ["governs_capability"], ["openspec"]],
    [work, adrLinks, ["governs_capability"], ["openspec"]],
    [["openspec"], ["governs_capability"], adrLinks, work, activeTarget],
    [["claim"], claims, ["governs_capability"], ["openspec"]],
    [["openspec"], ["governs_capability"], claims, ["claim"]],
  ],
};

export function isBridgeAllowed(
  u: GraphNode, e1: GraphEdge, m: GraphNode, e2: GraphEdge, v: GraphNode,
): boolean {
  if (m.integrity !== "trusted" || e1.integrity !== "trusted" || e2.integrity !== "trusted") return false;
  if (e1.tier === "inferred" || e2.tier === "inferred") return false;
  const rules = bridges[m.kind];
  if (!Array.isArray(rules)) return false;
  for (const [from, first, second, to, when] of rules) {
    if (!from.includes(u.kind) || !to.includes(v.kind)) continue;
    if (first !== "*" && !first.includes(e1.kind)) continue;
    if (second !== "*" && !second.includes(e2.kind)) continue;
    if (!when || when(m, e2, v)) return true;
  }
  return false;
}
