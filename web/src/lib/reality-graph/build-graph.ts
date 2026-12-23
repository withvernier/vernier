import {
  createAdrMediationTracker,
  finalizeAdrMediationSummary,
  indexEntityLinkedAdrs,
} from "./adr-mediation";
import { addArchitectureEdges } from "./architecture-edges";
import { addClaimEdges } from "./claim-edges";
import { addCollisionEdges } from "./collision-edges";
import { registerGraphNodes } from "./graph-nodes";
import { isBetterGraphEdge } from "./rules";
import {
  type AdrMediationSummary,
  type GraphEdge,
  type GraphNode,
  type RealityGraph,
  type RealityGraphInputs,
} from "./types";
import { addWorkEdges } from "./work-edges";

function createEdgeAdder(
  nodesById: ReadonlyMap<string, GraphNode>,
  edgesById: Map<string, GraphEdge>,
): (edge: Omit<GraphEdge, "id">) => void {
  // Deduplicate edges per unordered (from, to) + kind, upgrading to highest tier/weight
  const pairBestEdge = new Map<string, GraphEdge>();
  const pairMentionIds = new Map<string, string[]>();

  return (edge) => {
    if (edge.from === edge.to) return;
    if (!nodesById.has(edge.from) || !nodesById.has(edge.to)) return;
    const id = `${edge.from}--${edge.kind}-->${edge.to}`;
    const unorderedPair =
      edge.from < edge.to
        ? `${edge.from}|${edge.to}`
        : `${edge.to}|${edge.from}`;

    // Suppress weak text mentions if a stronger structural edge already connects the pair
    const prevBest = pairBestEdge.get(unorderedPair);
    if (edge.kind === "mentions" && prevBest && prevBest.kind !== "mentions") {
      return;
    }

    const existing = edgesById.get(id);
    if (existing) {
      if (isBetterGraphEdge(edge, existing)) {
        edgesById.set(id, { ...edge, id });
      }
      return;
    }

    const fullEdge: GraphEdge = { ...edge, id };
    edgesById.set(id, fullEdge);

    if (edge.kind === "mentions") {
      const mentions = pairMentionIds.get(unorderedPair);
      if (mentions) mentions.push(id);
      else pairMentionIds.set(unorderedPair, [id]);
    } else {
      // If a structural edge arrives after mention edges, prune all noisy mentions in both directions
      const mentions = pairMentionIds.get(unorderedPair);
      if (mentions) {
        for (const mentionId of mentions) {
          edgesById.delete(mentionId);
        }
        pairMentionIds.delete(unorderedPair);
      }
    }
    if (
      !prevBest ||
      isBetterGraphEdge(fullEdge, prevBest) ||
      (prevBest.kind === "mentions" && fullEdge.kind !== "mentions")
    ) {
      pairBestEdge.set(unorderedPair, fullEdge);
    }
  };
}

function buildAdjacencyIndices(
  nodesById: ReadonlyMap<string, GraphNode>,
  edgesById: ReadonlyMap<string, GraphEdge>,
) {
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();
  for (const id of nodesById.keys()) {
    adjByNodeId.set(id, []);
    outDegreeByNodeId.set(id, 0);
    activeDegreeByNodeId.set(id, 0);
  }
  for (const edge of edgesById.values()) {
    adjByNodeId.get(edge.from)?.push(edge);
    adjByNodeId.get(edge.to)?.push(edge);
    outDegreeByNodeId.set(
      edge.from,
      (outDegreeByNodeId.get(edge.from) ?? 0) + 1,
    );
    const toNode = nodesById.get(edge.to);
    const fromNode = nodesById.get(edge.from);
    if (fromNode && toNode && !fromNode.isArchived && !toNode.isArchived) {
      activeDegreeByNodeId.set(
        edge.from,
        (activeDegreeByNodeId.get(edge.from) ?? 0) + 1,
      );
      activeDegreeByNodeId.set(
        edge.to,
        (activeDegreeByNodeId.get(edge.to) ?? 0) + 1,
      );
    }
  }
  return { adjByNodeId, outDegreeByNodeId, activeDegreeByNodeId };
}

export function buildRealityGraph(
  inputs: RealityGraphInputs,
): RealityGraph & { adrMediation: AdrMediationSummary } {
  const {
    entities,
    docs,
    reflexion = null,
    checklists = {},
    claims = [],
  } = inputs;
  const nodesById = new Map<string, GraphNode>();
  const edgesById = new Map<string, GraphEdge>();

  const addNode = (node: GraphNode) => {
    if (!nodesById.has(node.id)) {
      nodesById.set(node.id, node);
    }
  };
  const addEdge = createEdgeAdder(nodesById, edgesById);

  const index = registerGraphNodes({
    entities,
    docs,
    claims,
    nodesById,
    addNode,
  });
  const mediation = createAdrMediationTracker(docs, nodesById);
  indexEntityLinkedAdrs(mediation, entities, checklists, index.c4Nodes);
  addArchitectureEdges({
    docs,
    reflexion,
    checklists,
    nodesById,
    addEdge,
    c4Doc: index.c4Doc,
    c4Nodes: index.c4Nodes,
    c4NodeById: index.c4NodeById,
    mediation,
  });
  addWorkEdges({
    entities,
    nodesById,
    addEdge,
    c4Nodes: index.c4Nodes,
    entityById: index.entityById,
    entityByTaskUuid: index.entityByTaskUuid,
    mediation,
  });
  addCollisionEdges({
    entities,
    nodesById,
    addEdge,
    entityById: index.entityById,
    entityByTaskUuid: index.entityByTaskUuid,
  });
  addClaimEdges({
    claims,
    nodesById,
    addEdge,
    resolveClaimTargets: index.resolveClaimTargets,
    resolvedClaimTargetsById: index.resolvedClaimTargetsById,
    mediation,
  });
  const { c4Nodes } = index;
  const adrMediation = finalizeAdrMediationSummary(
    mediation,
    nodesById,
    edgesById,
  );
  const { adjByNodeId, outDegreeByNodeId, activeDegreeByNodeId } =
    buildAdjacencyIndices(nodesById, edgesById);

  return {
    nodesById,
    edgesById,
    adjByNodeId,
    outDegreeByNodeId,
    activeDegreeByNodeId,
    c4Nodes,
    adrMediation,
  };
}
