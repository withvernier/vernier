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

function resolveWorkingSetSeedIds(
  graph: RealityGraph,
  pinnedWorkingSetIds: ReadonlySet<string>,
  inspectedNodeId: string | null,
  preferredAnchorId: string | null,
): string[] {
  const pinned: string[] = [];
  for (const id of pinnedWorkingSetIds) {
    if (graph.nodesById.has(id)) pinned.push(id);
  }
  if (pinned.length > 0) return pinned.sort();
  if (inspectedNodeId && graph.nodesById.has(inspectedNodeId)) return [inspectedNodeId];
  if (preferredAnchorId && graph.nodesById.has(preferredAnchorId)) return [preferredAnchorId];
  return [];
}

function useWorkingSetState(
  graph: RealityGraph,
  inspectedNodeId: string | null,
  preferredAnchorId: string | null,
) {
  const [workingSetOnly, setWorkingSetOnly] = React.useState(false);
  const [pinnedWorkingSetIds, setPinnedWorkingSetIds] = React.useState<Set<string>>(() => new Set());

  const seedIds = React.useMemo(
    () => resolveWorkingSetSeedIds(graph, pinnedWorkingSetIds, inspectedNodeId, preferredAnchorId),
    [graph, pinnedWorkingSetIds, inspectedNodeId, preferredAnchorId],
  );
  const projection = React.useMemo(
    () =>
      workingSetOnly
        ? computeWorkingSetProjection(graph, seedIds, { hops: 1, includeActiveWork: true })
        : null,
    [graph, workingSetOnly, seedIds],
  );
  const workingSetGraph = React.useMemo(
    () => (workingSetOnly && projection ? filterGraphToWorkingSet(graph, projection) : graph),
    [graph, workingSetOnly, projection],
  );

  const toggleWorkingSet = React.useCallback(() => setWorkingSetOnly((prev) => !prev), []);
  const disableWorkingSet = React.useCallback(() => setWorkingSetOnly(false), []);
  const toggleWorkingSetSeed = React.useCallback((nodeId: string) => {
    setPinnedWorkingSetIds((prev) => {
      const next = new Set(prev);
      if (next.has(nodeId)) next.delete(nodeId);
      else { next.add(nodeId); setWorkingSetOnly(true); }
      return next;
    });
  }, []);
  const resetWorkingSet = React.useCallback(() => {
    setWorkingSetOnly(false);
    setPinnedWorkingSetIds(new Set());
  }, []);

  return {
    workingSetOnly,
    workingSetHasSeeds: workingSetOnly ? Boolean(projection?.hasSeeds) : true,
    workingSetNoSeeds: Boolean(workingSetOnly && projection && !projection.hasSeeds),
    workingSetHiddenCount: workingSetOnly && projection?.hasSeeds ? projection.hiddenNodeCount : 0,
    pinnedWorkingSetIds,
    workingSetGraph,
    toggleWorkingSet,
    disableWorkingSet,
    toggleWorkingSetSeed,
    resetWorkingSet,
  };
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

  const startRouteFrom = React.useCallback((nodeId: string) => {
    setRouteActive(true);
    setRouteSourceId(nodeId);
    setRouteTargetId(null);
  }, []);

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
    routeActive, effectiveRouteSourceId, routeTargetId, routeResult,
    toggleRouteProbe, startRouteFrom, clearRouteProbe, pickRouteNode,
  };
}

export function useGraphArchifyTools(graph: RealityGraph, preferredAnchorId: string | null) {
  const [kindPreset, setKindPreset] = React.useState<KindLensPresetId | "custom">("all");
  const [allowedKinds, setAllowedKinds] = React.useState<Set<NodeKind>>(() => new Set(ALL_NODE_KINDS));
  const [reachMode, setReachMode] = React.useState<GraphReachMode>("all");
  const [inspectedNodeId, setInspectedNodeId] = React.useState<string | null>(null);

  const ws = useWorkingSetState(graph, inspectedNodeId, preferredAnchorId);

  const availableKinds = React.useMemo(() => {
    const present = new Set<NodeKind>();
    for (const node of graph.nodesById.values()) present.add(node.kind);
    return ALL_NODE_KINDS.filter((k) => present.has(k));
  }, [graph]);

  const filteredGraph = React.useMemo(
    () => (kindPreset === "all" ? ws.workingSetGraph : filterByKindLens(ws.workingSetGraph, allowedKinds).graph),
    [ws.workingSetGraph, kindPreset, allowedKinds],
  );

  const reachRootId = React.useMemo(() => {
    if (inspectedNodeId && filteredGraph.nodesById.has(inspectedNodeId)) return inspectedNodeId;
    if (preferredAnchorId && filteredGraph.nodesById.has(preferredAnchorId)) return preferredAnchorId;
    return filteredGraph.nodesById.keys().next().value ?? null;
  }, [filteredGraph, inspectedNodeId, preferredAnchorId]);

  const reachResult = React.useMemo(
    () => (reachRootId ? computeReachability(filteredGraph, reachRootId, reachMode === "all" ? "both" : reachMode, 6) : null),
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
      if (next.has(kind)) { if (next.size > 1) next.delete(kind); }
      else next.add(kind);
      return next;
    });
  }, []);

  const focusBfsCenter = React.useCallback((nodeId: string) => {
    setInspectedNodeId(nodeId);
    setReachMode((cur) => (cur === "all" ? "both" : cur));
  }, []);

  const clearInspection = React.useCallback(() => {
    setInspectedNodeId(null);
    setReachMode("all");
  }, []);

  const resetFilters = React.useCallback(() => {
    ws.resetWorkingSet();
    setKindPreset("all");
    setAllowedKinds(new Set(ALL_NODE_KINDS));
    setReachMode("all");
  }, [ws.resetWorkingSet]);

  return {
    workingSetOnly: ws.workingSetOnly, workingSetHasSeeds: ws.workingSetHasSeeds,
    workingSetNoSeeds: ws.workingSetNoSeeds, workingSetHiddenCount: ws.workingSetHiddenCount,
    pinnedWorkingSetIds: ws.pinnedWorkingSetIds, toggleWorkingSet: ws.toggleWorkingSet,
    disableWorkingSet: ws.disableWorkingSet, toggleWorkingSetSeed: ws.toggleWorkingSetSeed,
    availableKinds, kindPreset, allowedKinds, filteredGraph, reachMode, setReachMode,
    reachRootId, reachResult, inspectedNodeId, setInspectedNodeId, focusBfsCenter,
    clearInspection, resetFilters, selectKindPreset, toggleKind, ...route,
  };
}

export type GraphArchifyState = ReturnType<typeof useGraphArchifyTools>;
