import * as React from "react";
import type { AdrSpotlightState, GraphViewMode } from "@/features/desk/graph-adr-coverage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { GraphArchifyState } from "@/features/desk/use-graph-archify";
import {
  buildRouteStepBadges,
  collectRouteEdgeMatches,
  defaultLensForNode,
  type GraphLens,
  type LayoutEdge,
  type LayoutNode,
  selectEgoGraph,
  selectStratifiedGraph,
  sheetToGraphNodeId,
} from "@/lib/reality-graph";

function computeSearchMatches(nodes: readonly LayoutNode[], rawQuery: string): Set<string> | null {
  const q = rawQuery.trim().toLowerCase();
  if (!q) return null;
  const matched = new Set<string>();
  for (const ln of nodes) {
    const n = ln.node;
    if (
      n.badge.toLowerCase().includes(q) ||
      n.title.toLowerCase().includes(q) ||
      n.subtitle.toLowerCase().includes(q) ||
      n.id.toLowerCase().includes(q)
    ) {
      matched.add(n.id);
    }
  }
  return matched;
}

function computeHighlightedEdgeIds(
  archify: GraphArchifyState,
  edges: LayoutEdge[],
): Set<string> | null {
  if (archify.routeActive && archify.routeResult?.found) {
    const matched = collectRouteEdgeMatches(archify.routeResult.nodePath, edges);
    for (const id of archify.routeResult.edgeIds) matched.add(id);
    return matched;
  }
  if (archify.reachMode !== "all" && archify.reachResult) {
    const set = new Set<string>(archify.reachResult.edgeIds);
    for (const e of edges) {
      if (e.edge && archify.reachResult.edgeIds.has(e.edge.id)) set.add(e.id);
    }
    return set;
  }
  return null;
}

function computeConnectedSet(
  hoveredNodeId: string | null,
  hoveredEdge: LayoutEdge | null,
  edges: LayoutEdge[],
  archify: GraphArchifyState,
  spotlight: AdrSpotlightState,
  searchMatchedNodeIds: Set<string> | null,
): Set<string> | null {
  if (hoveredEdge) return new Set<string>([hoveredEdge.from, hoveredEdge.to]);
  if (hoveredNodeId) {
    const set = new Set<string>([hoveredNodeId]);
    for (const e of edges) {
      if (e.from === hoveredNodeId) set.add(e.to);
      if (e.to === hoveredNodeId) set.add(e.from);
    }
    return set;
  }
  if (searchMatchedNodeIds !== null) return searchMatchedNodeIds;
  if (archify.routeActive && archify.routeResult?.found) {
    return new Set<string>(archify.routeResult.nodePath);
  }
  if (archify.reachMode !== "all" && archify.reachResult) return archify.reachResult.nodeIds;
  if (spotlight.open && spotlight.coverage.gapNodeIds.length > 0) {
    return new Set<string>(spotlight.coverage.gapNodeIds);
  }
  return null;
}

export function useGraphOverlayScene(
  archify: GraphArchifyState,
  sheets: DeskSheet[],
  focusedSheetId: string,
  lens: GraphLens | undefined,
  viewMode: GraphViewMode,
  hoveredNodeId: string | null,
  hoveredEdgeId: string | null,
  spotlight: AdrSpotlightState,
  searchQuery = "",
) {
  const graph = archify.filteredGraph;
  const focusedSheet = sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const baseAnchorId = React.useMemo(
    () => sheetToGraphNodeId(focusedSheet, graph),
    [focusedSheet, graph],
  );
  const anchorNodeId =
    spotlight.open && spotlight.focusedNodeId && graph.nodesById.has(spotlight.focusedNodeId)
      ? spotlight.focusedNodeId
      : (archify.reachRootId ?? baseAnchorId);

  const openTrailNodeIds = React.useMemo(() => {
    const out: string[] = [];
    for (const s of sheets) {
      const id = sheetToGraphNodeId(s, graph);
      if (id && !out.includes(id)) out.push(id);
    }
    return out;
  }, [sheets, graph]);

  const effectiveLens: GraphLens =
    lens ?? defaultLensForNode(anchorNodeId ? graph.nodesById.get(anchorNodeId) : null);

  const scene = React.useMemo(
    () =>
      viewMode === "layers"
        ? selectStratifiedGraph(graph, { anchorNodeId, openTrailNodeIds, height: 620 })
        : selectEgoGraph(graph, {
            anchorNodeId,
            openTrailNodeIds,
            lens: effectiveLens,
            width: 1160,
            height: 620,
          }),
    [viewMode, graph, anchorNodeId, openTrailNodeIds, effectiveLens],
  );

  const nodeMap = React.useMemo(() => new Map(scene.nodes.map((n) => [n.node.id, n])), [scene.nodes]);
  const hoveredEdge = hoveredEdgeId
    ? (scene.edges.find((e) => e.id === hoveredEdgeId) ?? null)
    : null;
  const effectiveHoveredNodeId =
    hoveredNodeId ??
    (hoveredEdgeId ? null : spotlight.open && !spotlight.focusedEdgeId ? spotlight.focusedNodeId : null);
  const effectiveHoveredEdgeId =
    hoveredEdgeId ?? (hoveredNodeId ? null : spotlight.open ? spotlight.focusedEdgeId : null);

  const searchMatchedNodeIds = React.useMemo(
    () => computeSearchMatches(scene.nodes, searchQuery),
    [scene.nodes, searchQuery],
  );

  const routeBadgeByNodeId = React.useMemo(() => {
    const map = buildRouteStepBadges(
      archify.routeActive,
      archify.routeResult,
      archify.effectiveRouteSourceId,
    );
    return map.size > 0 ? map : null;
  }, [archify.routeActive, archify.routeResult, archify.effectiveRouteSourceId]);

  const highlightedEdgeIds = React.useMemo(
    () => computeHighlightedEdgeIds(archify, scene.edges),
    [archify, scene.edges],
  );
  const connectedSet = React.useMemo(
    () =>
      computeConnectedSet(
        hoveredNodeId,
        hoveredEdge,
        scene.edges,
        archify,
        spotlight,
        searchMatchedNodeIds,
      ),
    [hoveredNodeId, hoveredEdge, scene.edges, archify, spotlight, searchMatchedNodeIds],
  );
  const reachDistances =
    archify.reachMode !== "all" && archify.reachResult ? archify.reachResult.distances : null;

  return {
    effectiveLens,
    scene,
    nodeMap,
    hoveredEdge,
    effectiveHoveredNodeId,
    effectiveHoveredEdgeId,
    connectedSet,
    searchMatchedNodeIds,
    reachDistances,
    highlightedEdgeIds,
    routeBadgeByNodeId,
  };
}

export type GraphSceneState = ReturnType<typeof useGraphOverlayScene>;
