import * as React from "react";
import {
  ALL_NODE_KINDS,
  computeReachability,
  filterByKindLens,
  findShortestRoute,
  KIND_LENS_PRESETS,
  type KindLensPresetId,
  type NodeKind,
  type ReachDirection,
  type RealityGraph,
} from "@/lib/reality-graph";
import {
  computeWorkingSetProjection,
  filterGraphToWorkingSet,
} from "@/lib/reality-graph/working-set";

export type GraphReachMode = "all" | ReachDirection;

function resolveWorkingSetSeedId(
  graph: RealityGraph,
  inspectedNodeId: string | null,
  preferredAnchorId: string | null,
): string | null {
  if (inspectedNodeId && graph.nodesById.has(inspectedNodeId)) return inspectedNodeId;
  if (preferredAnchorId && graph.nodesById.has(preferredAnchorId)) return preferredAnchorId;
  return null;
}

function useGraphRouteProbe(filteredGraph: RealityGraph, reachRootId: string | null) {
  const [routeActive, setRouteActive] = React.useState(false);
  const [routeSourceId, setRouteSourceId] = React.useState<string | null>(null);
  const [routeTargetId, setRouteTargetId] = React.useState<string | null>(null);

  const effectiveRouteSourceId = routeActive
    ? routeSourceId && filteredGraph.nodesById.has(routeSourceId)
      ? routeSourceId
      : reachRootId
    : null;

  const routeResult = React.useMemo(
    () =>
      routeActive && effectiveRouteSourceId && routeTargetId
        ? findShortestRoute(filteredGraph, effectiveRouteSourceId, routeTargetId, 12)
        : null,
    [filteredGraph, routeActive, effectiveRouteSourceId, routeTargetId],
  );

  const toggleRouteProbe = React.useCallback(() => {
    setRouteActive((prev) => {
      const next = !prev;
      setRouteSourceId(next ? reachRootId : null);
      setRouteTargetId(null);
      return next;
    });
  }, [reachRootId]);

  const clearRouteProbe = React.useCallback(() => {
    setRouteActive(false);
    setRouteSourceId(null);
    setRouteTargetId(null);
  }, []);

  const pickRouteNode = React.useCallback(
    (nodeId: string) => {
      if (!effectiveRouteSourceId || routeTargetId) {
        setRouteSourceId(nodeId);
        setRouteTargetId(null);
      } else {
        setRouteTargetId(nodeId);
      }
    },
    [effectiveRouteSourceId, routeTargetId],
  );

  return {
    routeActive,
    effectiveRouteSourceId,
    routeTargetId,
    routeResult,
    toggleRouteProbe,
    clearRouteProbe,
    pickRouteNode,
  };
}

export function useGraphArchifyTools(graph: RealityGraph, preferredAnchorId: string | null) {
  const [workingSetOnly, setWorkingSetOnly] = React.useState(false);
  const [kindPreset, setKindPreset] = React.useState<KindLensPresetId | "custom">("all");
  const [allowedKinds, setAllowedKinds] = React.useState<Set<NodeKind>>(
    () => new Set(ALL_NODE_KINDS),
  );
  const [reachMode, setReachMode] = React.useState<GraphReachMode>("all");
  const [inspectedNodeId, setInspectedNodeId] = React.useState<string | null>(null);

  const availableKinds = React.useMemo(() => {
    const present = new Set<NodeKind>();
    for (const node of graph.nodesById.values()) present.add(node.kind);
    return ALL_NODE_KINDS.filter((k) => present.has(k));
  }, [graph]);

  const workingSetSeedId = resolveWorkingSetSeedId(graph, inspectedNodeId, preferredAnchorId);
  const workingSetProjection = React.useMemo(
    () =>
      workingSetOnly
        ? computeWorkingSetProjection(graph, workingSetSeedId ? [workingSetSeedId] : [], {
            hops: 1,
            includeActiveWork: true,
          })
        : null,
    [graph, workingSetOnly, workingSetSeedId],
  );
  const workingSetHasSeeds = workingSetOnly ? Boolean(workingSetProjection?.hasSeeds) : true;
  const workingSetNoSeeds = Boolean(
    workingSetOnly && workingSetProjection && !workingSetProjection.hasSeeds,
  );
  const workingSetGraph = React.useMemo(
    () =>
      workingSetOnly && workingSetProjection
        ? filterGraphToWorkingSet(graph, workingSetProjection)
        : graph,
    [graph, workingSetOnly, workingSetProjection],
  );
  const filteredGraph = React.useMemo(
    () =>
      kindPreset === "all"
        ? workingSetGraph
        : filterByKindLens(workingSetGraph, allowedKinds).graph,
    [workingSetGraph, kindPreset, allowedKinds],
  );

  const reachRootId = React.useMemo(() => {
    if (inspectedNodeId && filteredGraph.nodesById.has(inspectedNodeId)) return inspectedNodeId;
    if (preferredAnchorId && filteredGraph.nodesById.has(preferredAnchorId)) return preferredAnchorId;
    return filteredGraph.nodesById.keys().next().value ?? null;
  }, [filteredGraph, inspectedNodeId, preferredAnchorId]);

  const reachResult = React.useMemo(
    () =>
      reachRootId
        ? computeReachability(filteredGraph, reachRootId, reachMode === "all" ? "both" : reachMode, 6)
        : null,
    [filteredGraph, reachRootId, reachMode],
  );

  const route = useGraphRouteProbe(filteredGraph, reachRootId);

  const selectKindPreset = React.useCallback((preset: KindLensPresetId) => {
    setKindPreset(preset);
    setAllowedKinds(new Set(KIND_LENS_PRESETS[preset]));
  }, []);

  const toggleKind = React.useCallback((kind: NodeKind) => {
    setKindPreset("custom");
    setAllowedKinds((prev) => {
      const next = new Set(prev);
      if (next.has(kind)) {
        if (next.size > 1) next.delete(kind);
      } else {
        next.add(kind);
      }
      return next;
    });
  }, []);

  const toggleWorkingSet = React.useCallback(() => setWorkingSetOnly((prev) => !prev), []);
  const disableWorkingSet = React.useCallback(() => setWorkingSetOnly(false), []);
  const clearInspection = React.useCallback(() => {
    setInspectedNodeId(null);
    setReachMode("all");
  }, []);
  const resetFilters = React.useCallback(() => {
    setWorkingSetOnly(false);
    setKindPreset("all");
    setAllowedKinds(new Set(ALL_NODE_KINDS));
    setReachMode("all");
  }, []);

  const workingSetHiddenCount =
    workingSetOnly && workingSetProjection?.hasSeeds ? workingSetProjection.hiddenNodeCount : 0;

  return {
    workingSetOnly, workingSetHasSeeds, workingSetNoSeeds, workingSetHiddenCount,
    toggleWorkingSet, disableWorkingSet, availableKinds, kindPreset, allowedKinds,
    filteredGraph, reachMode, setReachMode, reachRootId, reachResult,
    inspectedNodeId, setInspectedNodeId, clearInspection, resetFilters,
    selectKindPreset, toggleKind, ...route,
  };
}

export type GraphArchifyState = ReturnType<typeof useGraphArchifyTools>;
