import type { GraphEdge, GraphNode, RealityGraph } from "./types";

function isWorkToAdrEdge(kind: GraphEdge["kind"]): boolean {
  return (
    kind === "references_adr" ||
    kind === "verifies_scenario" ||
    kind === "supports" ||
    kind === "contradicts"
  );
}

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
  if (
    anchorNode.kind !== "task" &&
    anchorNode.kind !== "plan" &&
    anchorNode.kind !== "diff"
  ) {
    return [];
  }
  if (anchorNode.integrity !== "trusted") return [];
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

// Multi-hop paths require trusted links and a trusted intermediate node.
export function isBridgeAllowed(
  u: GraphNode,
  e1: GraphEdge,
  m: GraphNode,
  e2: GraphEdge,
  v: GraphNode,
): boolean {
  if (e1.integrity !== "trusted" || e2.integrity !== "trusted") return false;
  if (m.integrity !== "trusted") return false;
  if (e1.tier === "inferred" || e2.tier === "inferred") return false;

  // Bridge A: task/diff -> c4_component <- adr
  if (
    (u.kind === "task" || u.kind === "diff" || u.kind === "plan") &&
    m.kind === "c4_component" &&
    v.kind === "adr"
  ) {
    return e1.kind === "touches_component" && e2.kind === "governs_component";
  }
  // Bridge B: task/diff -> c4_component -> openspec
  if (
    (u.kind === "task" || u.kind === "diff" || u.kind === "plan") &&
    m.kind === "c4_component" &&
    v.kind === "openspec"
  ) {
    return (
      e1.kind === "touches_component" && e2.kind === "implements_capability"
    );
  }
  // Bridge C: adr/openspec <-> c4_component <- active task
  if (
    (u.kind === "adr" || u.kind === "openspec") &&
    m.kind === "c4_component" &&
    v.kind === "task" &&
    !v.isArchived
  ) {
    return e2.kind === "touches_component";
  }
  // Bridge D: c4_component <- diff/task <- contradicted claim
  if (
    u.kind === "c4_component" &&
    (m.kind === "diff" || m.kind === "task") &&
    v.kind === "claim" &&
    e2.tier === "conflict"
  ) {
    return e1.kind === "touches_component";
  }
  // Bridge E: task <-> plan/diff <-> adr/openspec (deterministic plan/diff artifacts)
  if (
    u.kind === "task" &&
    (m.kind === "plan" || m.kind === "diff") &&
    (v.kind === "adr" || v.kind === "openspec")
  ) {
    return (
      (e1.kind === "has_plan" || e1.kind === "has_diff") &&
      (e2.kind === "references_adr" ||
        e2.kind === "modifies_capability" ||
        e2.kind === "verifies_scenario")
    );
  }
  if (
    (u.kind === "adr" || u.kind === "openspec") &&
    (m.kind === "plan" || m.kind === "diff") &&
    v.kind === "task" &&
    !v.isArchived
  ) {
    return (
      (e1.kind === "references_adr" ||
        e1.kind === "modifies_capability" ||
        e1.kind === "verifies_scenario") &&
      (e2.kind === "has_plan" || e2.kind === "has_diff")
    );
  }
  return isArtifactOrArchitectureBridge(u, e1, m, e2, v);
}

function isArtifactOrArchitectureBridge(
  u: GraphNode,
  e1: GraphEdge,
  m: GraphNode,
  e2: GraphEdge,
  v: GraphNode,
): boolean {
  // Bridge F: plan/diff <-> task <-> c4_component / plan / diff / claim / unblocks / consumes_input / group
  if (
    (u.kind === "plan" || u.kind === "diff") &&
    m.kind === "task" &&
    (e1.kind === "has_plan" || e1.kind === "has_diff")
  ) {
    if (v.kind === "c4_component") return e2.kind === "touches_component";
    if (v.kind === "plan" || v.kind === "diff") {
      return e2.kind === "has_plan" || e2.kind === "has_diff";
    }
    if (v.kind === "claim") {
      return (
        e2.kind === "contradicts" ||
        e2.kind === "supports" ||
        e2.kind === "applies_to"
      );
    }
    if (v.kind === "task") {
      return (
        e2.kind === "concurrent_touch" ||
        e2.kind === "unblocks" ||
        e2.kind === "consumes_input" ||
        e2.kind === "belongs_to_group" ||
        e2.kind === "supersedes_task"
      );
    }
    if (v.kind === "adr" || v.kind === "openspec") {
      return (
        e2.kind === "references_adr" ||
        e2.kind === "modifies_capability" ||
        e2.kind === "contradicts" ||
        e2.kind === "supports"
      );
    }
  }
  if (
    m.kind === "task" &&
    (v.kind === "plan" || v.kind === "diff") &&
    (e2.kind === "has_plan" || e2.kind === "has_diff")
  ) {
    if (u.kind === "c4_component" && !m.isArchived) {
      return e1.kind === "touches_component";
    }
    if (u.kind === "claim") {
      return (
        e1.kind === "contradicts" ||
        e1.kind === "supports" ||
        e1.kind === "applies_to"
      );
    }
    if (u.kind === "task" && !m.isArchived) {
      return (
        e1.kind === "concurrent_touch" ||
        e1.kind === "unblocks" ||
        e1.kind === "consumes_input" ||
        e1.kind === "belongs_to_group" ||
        e1.kind === "supersedes_task"
      );
    }
  }
  // Bridge G: adr <-> openspec <-> c4_component (and c4_component <-> adr <-> openspec)
  if (u.kind === "adr" && m.kind === "openspec" && v.kind === "c4_component") {
    return (
      e1.kind === "governs_capability" && e2.kind === "implements_capability"
    );
  }
  if (u.kind === "c4_component" && m.kind === "openspec" && v.kind === "adr") {
    return (
      e1.kind === "implements_capability" && e2.kind === "governs_capability"
    );
  }
  if (u.kind === "openspec" && m.kind === "adr" && v.kind === "c4_component") {
    return e1.kind === "governs_capability" && e2.kind === "governs_component";
  }
  if (u.kind === "c4_component" && m.kind === "adr" && v.kind === "openspec") {
    return e1.kind === "governs_component" && e2.kind === "governs_capability";
  }
  // Bridge H: task/plan/diff/claim <-> adr <-> openspec
  if (
    (u.kind === "task" || u.kind === "plan" || u.kind === "diff") &&
    m.kind === "adr" &&
    v.kind === "openspec"
  ) {
    return isWorkToAdrEdge(e1.kind) && e2.kind === "governs_capability";
  }
  if (
    u.kind === "openspec" &&
    m.kind === "adr" &&
    (v.kind === "task" || v.kind === "plan" || v.kind === "diff") &&
    (v.kind !== "task" || !v.isArchived)
  ) {
    return e1.kind === "governs_capability" && isWorkToAdrEdge(e2.kind);
  }
  if (u.kind === "claim" && m.kind === "adr" && v.kind === "openspec") {
    return (
      (e1.kind === "contradicts" ||
        e1.kind === "supports" ||
        e1.kind === "applies_to") &&
      e2.kind === "governs_capability"
    );
  }
  if (u.kind === "openspec" && m.kind === "adr" && v.kind === "claim") {
    return (
      e1.kind === "governs_capability" &&
      (e2.kind === "contradicts" ||
        e2.kind === "supports" ||
        e2.kind === "applies_to")
    );
  }
  return false;
}
