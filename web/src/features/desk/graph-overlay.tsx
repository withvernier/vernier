import * as React from "react";
import { AnimatePresence, motion } from "motion/react";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { CausalWavesGraph } from "@/features/desk/causal-waves-graph";
import { HTTPRegistryPanel } from "@/features/desk/http-registry";
import { GraphOverlayCanvas } from "@/features/desk/graph-overlay-canvas";
import {
  GraphAdrCoverageStrip, GraphArchifyToolbar, GraphOverlayHeader, GraphOverlayLegendFooter,
  type AdrCoverageGapItem, type AdrCoverageSummary, type GraphReachMode, type GraphViewMode,
} from "@/features/desk/graph-overlay-controls";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { useDeskHotkeys } from "@/lib/use-desk-hotkeys";
import { OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import {
  ALL_NODE_KINDS, KIND_LENS_PRESETS, buildRouteStepBadges, collectRouteEdgeMatches,
  computeReachability, defaultLensForNode, filterByKindLens, findShortestRoute,
  selectEgoGraph, selectStratifiedGraph, sheetToGraphNodeId,
  type GraphEdge, type GraphLens, type GraphNode, type KindLensPresetId,
  type NodeKind, type RealityGraph,
} from "@/lib/reality-graph";
import { computeWorkingSetProjection, filterGraphToWorkingSet } from "@/lib/reality-graph/working-set";
import type { StreamEntity } from "@/lib/stream-items";

export { buildGraphBezier } from "@/features/desk/graph-overlay-canvas";
export type { AdrCoverageGapItem, AdrCoverageSummary } from "@/features/desk/graph-overlay-controls";

const ZOOM_MIN = 0.5;
const ZOOM_MAX = 1.25;
const ZOOM_STEP = 0.1;
const clampZoom = (v: number) => Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, Math.round(v * 100) / 100));

function classifyAdrStatus(status?: string): "accepted" | "proposed" | "inactive" {
  const s = (status ?? "").trim().toLowerCase();
  if (s === "deprecated" || s === "superseded" || s === "rejected" || s === "archived") return "inactive";
  if (s === "proposed" || s === "draft" || s === "предложено") return "proposed";
  return "accepted";
}

function shortNodeLabel(graph: RealityGraph, nodeId: string): string {
  const node = graph.nodesById.get(nodeId);
  if (!node) return nodeId;
  return node.kind === "c4_component" ? node.meta?.c4Node?.id || node.badge : node.badge || node.title || nodeId;
}

function collectCoverageEdges(graph: RealityGraph) {
  const acceptedC4 = new Set<string>();
  const proposedC4 = new Set<string>();
  const governedSpecs = new Set<string>();
  const bypassEdges: GraphEdge[] = [];
  for (const edge of graph.edgesById.values()) {
    const a = graph.nodesById.get(edge.from);
    const b = graph.nodesById.get(edge.to);
    if (edge.kind === "governs_component" && a && b) {
      const adr = a.kind === "adr" ? a : b.kind === "adr" ? b : null;
      const c4 = a.kind === "c4_component" ? a : b.kind === "c4_component" ? b : null;
      if (adr && c4) {
        const cls = classifyAdrStatus(adr.status);
        if (cls === "accepted") acceptedC4.add(c4.id);
        else if (cls === "proposed") proposedC4.add(c4.id);
      }
    }
    if (edge.kind === "governs_capability" && a && b) {
      const adr = a.kind === "adr" ? a : b.kind === "adr" ? b : null;
      const spec = a.kind === "openspec" ? a : b.kind === "openspec" ? b : null;
      if (adr && spec && classifyAdrStatus(adr.status) !== "inactive") governedSpecs.add(spec.id);
    }
    const touchesSpec = a?.kind === "openspec" || b?.kind === "openspec";
    const touchesAdr = a?.kind === "adr" || b?.kind === "adr";
    if (edge.unmediatedAdrBypass || (touchesSpec && !touchesAdr)) bypassEdges.push(edge);
  }
  bypassEdges.sort((x, y) => x.id.localeCompare(y.id));
  return { acceptedC4, proposedC4, governedSpecs, bypassEdges };
}

export function computeAdrCoverageSummary(graph: RealityGraph): AdrCoverageSummary {
  const c4Nodes = Array.from(graph.nodesById.values()).filter((n) => n.kind === "c4_component").sort((a, b) => a.id.localeCompare(b.id));
  const specsCount = Array.from(graph.nodesById.values()).filter((n) => n.kind === "openspec").length;
  const { acceptedC4, proposedC4, governedSpecs, bypassEdges } = collectCoverageEdges(graph);

  let c4Governed = 0;
  const proposedOnlyC4Ids: string[] = [];
  const orphanC4Ids: string[] = [];
  for (const node of c4Nodes) {
    if (acceptedC4.has(node.id)) c4Governed += 1;
    else if (proposedC4.has(node.id)) proposedOnlyC4Ids.push(node.id);
    else orphanC4Ids.push(node.id);
  }

  const gapNodeSet = new Set<string>(orphanC4Ids);
  const gaps: AdrCoverageGapItem[] = orphanC4Ids.map((c4Id) => ({
    id: `orphan:${c4Id}`, kind: "orphan_c4", nodeId: c4Id, nodeLabel: shortNodeLabel(graph, c4Id),
  }));
  const seenPairs = new Set<string>();
  for (const edge of bypassEdges) {
    const fromNode = graph.nodesById.get(edge.from);
    if (fromNode) gapNodeSet.add(edge.from);
    if (graph.nodesById.has(edge.to)) gapNodeSet.add(edge.to);
    seenPairs.add(`${edge.from}->${edge.to}`);
    gaps.push({
      id: `edge:${edge.id}`,
      kind: fromNode?.kind === "c4_component" ? "c4_unmediated" : "work_unmediated",
      nodeId: edge.from, nodeLabel: shortNodeLabel(graph, edge.from),
      targetNodeId: edge.to, targetLabel: shortNodeLabel(graph, edge.to), edgeId: edge.id,
    });
  }
  for (const f of graph.adrMediation?.findings ?? []) {
    if (f.kind === "spec_orphan" || seenPairs.has(`${f.from}->${f.to}`)) continue;
    if (graph.nodesById.has(f.from)) gapNodeSet.add(f.from);
    if (graph.nodesById.has(f.to)) gapNodeSet.add(f.to);
    gaps.push({
      id: `finding:${f.kind}:${f.from}:${f.to}`, kind: f.kind,
      nodeId: f.from, nodeLabel: shortNodeLabel(graph, f.from),
      targetNodeId: f.to, targetLabel: shortNodeLabel(graph, f.to),
    });
  }
  const m = graph.adrMediation;
  const unmediatedEdges = m?.unmediatedEdges ?? bypassEdges.length;
  const c4ProposedOnly = proposedOnlyC4Ids.length;
  return {
    c4Total: c4Nodes.length, c4Governed, c4ProposedOnly, c4Covered: c4Governed + c4ProposedOnly,
    orphanC4Ids, proposedOnlyC4Ids,
    specsTotal: m?.specsTotal ?? specsCount, specsGoverned: m?.specsGoverned ?? governedSpecs.size,
    c4LinksTotal: m?.c4LinksTotal ?? 0, c4LinksMediated: m?.c4LinksMediated ?? 0,
    unmediatedEdges, unmediatedEdgeIds: bypassEdges.map((e) => e.id),
    gapNodeIds: Array.from(gapNodeSet), gaps, gapsCount: orphanC4Ids.length + unmediatedEdges,
  };
}

interface AdrSpotlightState {
  coverage: AdrCoverageSummary;
  open: boolean;
  focusedNodeId: string | null;
  focusedEdgeId: string | null;
  toggle: () => void;
  dismiss: () => void;
  focusGap: (gap: AdrCoverageGapItem) => void;
}

export function useAdrCoverageSpotlight(
  graph: RealityGraph,
  viewMode: GraphViewMode,
  setViewMode: React.Dispatch<React.SetStateAction<GraphViewMode>>,
): AdrSpotlightState {
  const coverage = React.useMemo(() => computeAdrCoverageSummary(graph), [graph]);
  const [open, setOpen] = React.useState(false);
  const [focusedNodeId, setFocusedNodeId] = React.useState<string | null>(null);
  const [focusedEdgeId, setFocusedEdgeId] = React.useState<string | null>(null);

  const toggle = React.useCallback(() => {
    setOpen((prev) => {
      const next = !prev;
      const first = next ? (coverage.gaps[0] ?? null) : null;
      setFocusedNodeId(first?.nodeId ?? null);
      setFocusedEdgeId(first?.edgeId ?? null);
      if (first && viewMode !== "layers") setViewMode("layers");
      return next;
    });
  }, [coverage.gaps, viewMode, setViewMode]);

  const dismiss = React.useCallback(() => {
    setOpen(false);
    setFocusedNodeId(null);
    setFocusedEdgeId(null);
  }, []);

  const focusGap = React.useCallback((gap: AdrCoverageGapItem) => {
    setFocusedNodeId(gap.nodeId);
    setFocusedEdgeId(gap.edgeId ?? null);
    if (viewMode === "waves" || viewMode === "http") setViewMode("layers");
  }, [viewMode, setViewMode]);

  return { coverage, open, focusedNodeId, focusedEdgeId, toggle, dismiss, focusGap };
}

function useGraphArchifyTools(graph: RealityGraph, preferredAnchorId: string | null) {
  const [workingSetOnly, setWorkingSetOnly] = React.useState(false);
  const [kindPreset, setKindPreset] = React.useState<KindLensPresetId | "custom">("all");
  const [allowedKinds, setAllowedKinds] = React.useState<Set<NodeKind>>(() => new Set(ALL_NODE_KINDS));
  const [reachMode, setReachMode] = React.useState<GraphReachMode>("all");
  const [inspectedNodeId, setInspectedNodeId] = React.useState<string | null>(null);
  const [routeActive, setRouteActive] = React.useState(false);
  const [routeSourceId, setRouteSourceId] = React.useState<string | null>(null);
  const [routeTargetId, setRouteTargetId] = React.useState<string | null>(null);

  const availableKinds = React.useMemo(() => {
    const present = new Set<NodeKind>();
    for (const node of graph.nodesById.values()) present.add(node.kind);
    return ALL_NODE_KINDS.filter((k) => present.has(k));
  }, [graph]);

  const workingSetSeedId =
    inspectedNodeId && graph.nodesById.has(inspectedNodeId)
      ? inspectedNodeId
      : preferredAnchorId && graph.nodesById.has(preferredAnchorId)
        ? preferredAnchorId
        : null;

  const workingSetProjection = React.useMemo(
    () => (workingSetOnly ? computeWorkingSetProjection(graph, workingSetSeedId ? [workingSetSeedId] : [], { hops: 1, includeActiveWork: true }) : null),
    [graph, workingSetOnly, workingSetSeedId],
  );

  const workingSetGraph = React.useMemo(
    () => (workingSetOnly && workingSetProjection?.hasSeeds ? filterGraphToWorkingSet(graph, workingSetProjection) : graph),
    [graph, workingSetOnly, workingSetProjection],
  );

  const filteredGraph = React.useMemo(
    () => (kindPreset === "all" ? workingSetGraph : filterByKindLens(workingSetGraph, allowedKinds).graph),
    [workingSetGraph, kindPreset, allowedKinds],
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

  const effectiveRouteSourceId = routeActive
    ? routeSourceId && filteredGraph.nodesById.has(routeSourceId) ? routeSourceId : reachRootId
    : null;

  const routeResult = React.useMemo(
    () => (routeActive && effectiveRouteSourceId && routeTargetId ? findShortestRoute(filteredGraph, effectiveRouteSourceId, routeTargetId, 12) : null),
    [filteredGraph, routeActive, effectiveRouteSourceId, routeTargetId],
  );

  const selectKindPreset = React.useCallback((preset: KindLensPresetId) => {
    setKindPreset(preset);
    setAllowedKinds(new Set(KIND_LENS_PRESETS[preset]));
  }, []);

  const toggleKind = React.useCallback((kind: NodeKind) => {
    setKindPreset("custom");
    setAllowedKinds((prev) => {
      const next = new Set(prev);
      if (next.has(kind)) { if (next.size > 1) next.delete(kind); } else next.add(kind);
      return next;
    });
  }, []);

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

  const pickRouteNode = React.useCallback((nodeId: string) => {
    if (!effectiveRouteSourceId || routeTargetId) {
      setRouteSourceId(nodeId);
      setRouteTargetId(null);
    } else {
      setRouteTargetId(nodeId);
    }
  }, [effectiveRouteSourceId, routeTargetId]);

  const toggleWorkingSet = React.useCallback(() => {
    setWorkingSetOnly((prev) => !prev);
  }, []);

  const workingSetHiddenCount = workingSetOnly && workingSetProjection?.hasSeeds ? workingSetProjection.hiddenNodeCount : 0;

  return {
    workingSetOnly, workingSetHiddenCount, toggleWorkingSet,
    availableKinds, kindPreset, allowedKinds, filteredGraph,
    reachMode, setReachMode, reachRootId, reachResult, setInspectedNodeId,
    routeActive, effectiveRouteSourceId, routeTargetId, routeResult,
    selectKindPreset, toggleKind, toggleRouteProbe, clearRouteProbe, pickRouteNode,
  };
}

type GraphArchifyState = ReturnType<typeof useGraphArchifyTools>;

function useGraphOverlayShortcuts(
  open: boolean, embedded: boolean, hasWavesData: boolean,
  onClose: () => void, setViewMode: React.Dispatch<React.SetStateAction<GraphViewMode>>,
) {
  useDeskHotkeys("v", (event) => {
    event.preventDefault();
    setViewMode((m) => (m === "horizon" ? (hasWavesData ? "waves" : "layers") : m === "waves" ? "layers" : m === "layers" ? "http" : "horizon"));
  }, { enabled: open });
  useDeskHotkeys("g,escape", (event) => { event.preventDefault(); onClose(); }, { enabled: open && !embedded });
}

function useGraphOverlayScene(
  archify: GraphArchifyState, sheets: DeskSheet[], focusedSheetId: string,
  lens: GraphLens | undefined, viewMode: GraphViewMode,
  hoveredNodeId: string | null, hoveredEdgeId: string | null, spotlight: AdrSpotlightState,
) {
  const graph = archify.filteredGraph;
  const focusedSheet = sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const baseAnchorId = React.useMemo(() => sheetToGraphNodeId(focusedSheet, graph), [focusedSheet, graph]);
  const anchorNodeId =
    spotlight.open && spotlight.focusedNodeId && graph.nodesById.has(spotlight.focusedNodeId)
      ? spotlight.focusedNodeId
      : archify.reachRootId ?? baseAnchorId;
  const openTrailNodeIds = React.useMemo(() => {
    const out: string[] = [];
    for (const s of sheets) {
      const id = sheetToGraphNodeId(s, graph);
      if (id && !out.includes(id)) out.push(id);
    }
    return out;
  }, [sheets, graph]);

  const effectiveLens: GraphLens = lens ?? defaultLensForNode(anchorNodeId ? graph.nodesById.get(anchorNodeId) : null);
  const scene = React.useMemo(
    () =>
      viewMode === "layers"
        ? selectStratifiedGraph(graph, { anchorNodeId, openTrailNodeIds, height: 620 })
        : selectEgoGraph(graph, { anchorNodeId, openTrailNodeIds, lens: effectiveLens, width: 1160, height: 620 }),
    [viewMode, graph, anchorNodeId, openTrailNodeIds, effectiveLens],
  );
  const nodeMap = React.useMemo(() => new Map(scene.nodes.map((n) => [n.node.id, n])), [scene.nodes]);
  const hoveredEdge = hoveredEdgeId ? (scene.edges.find((e) => e.id === hoveredEdgeId) ?? null) : null;
  const effectiveHoveredNodeId = hoveredNodeId ?? (hoveredEdgeId ? null : spotlight.open && !spotlight.focusedEdgeId ? spotlight.focusedNodeId : null);
  const effectiveHoveredEdgeId = hoveredEdgeId ?? (hoveredNodeId ? null : spotlight.open ? spotlight.focusedEdgeId : null);

  const routeBadgeByNodeId = React.useMemo(() => {
    const map = buildRouteStepBadges(archify.routeActive, archify.routeResult, archify.effectiveRouteSourceId);
    return map.size > 0 ? map : null;
  }, [archify.routeActive, archify.routeResult, archify.effectiveRouteSourceId]);

  const highlightedEdgeIds = React.useMemo(() => {
    if (archify.routeActive && archify.routeResult?.found) {
      const matched = collectRouteEdgeMatches(archify.routeResult.nodePath, scene.edges);
      for (const id of archify.routeResult.edgeIds) matched.add(id);
      return matched;
    }
    if (archify.reachMode !== "all" && archify.reachResult) {
      const set = new Set<string>(archify.reachResult.edgeIds);
      for (const e of scene.edges) if (e.edge && archify.reachResult.edgeIds.has(e.edge.id)) set.add(e.id);
      return set;
    }
    return null;
  }, [archify.routeActive, archify.routeResult, archify.reachMode, archify.reachResult, scene.edges]);

  const connectedSet = React.useMemo(() => {
    if (hoveredEdge) return new Set<string>([hoveredEdge.from, hoveredEdge.to]);
    if (hoveredNodeId) {
      const set = new Set<string>([hoveredNodeId]);
      for (const e of scene.edges) {
        if (e.from === hoveredNodeId) set.add(e.to);
        if (e.to === hoveredNodeId) set.add(e.from);
      }
      return set;
    }
    if (archify.routeActive && archify.routeResult?.found) return new Set<string>(archify.routeResult.nodePath);
    if (archify.reachMode !== "all" && archify.reachResult) return archify.reachResult.nodeIds;
    if (spotlight.open && spotlight.coverage.gapNodeIds.length > 0) return new Set<string>(spotlight.coverage.gapNodeIds);
    return null;
  }, [hoveredNodeId, hoveredEdge, scene.edges, archify.routeActive, archify.routeResult, archify.reachMode, archify.reachResult, spotlight.open, spotlight.coverage.gapNodeIds]);

  const reachDistances = archify.reachMode !== "all" && archify.reachResult ? archify.reachResult.distances : null;
  return {
    effectiveLens, scene, nodeMap, hoveredEdge, effectiveHoveredNodeId, effectiveHoveredEdgeId,
    connectedSet, reachDistances, highlightedEdgeIds, routeBadgeByNodeId,
  };
}

export interface GraphOverlayProps {
  open: boolean;
  graph: RealityGraph;
  sheets: DeskSheet[];
  focusedSheetId: string;
  entities?: StreamEntity[];
  docs?: KnowledgeDoc[];
  lens?: GraphLens;
  onLensChange?: (next: GraphLens) => void;
  onClose: () => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntity?: (code: string) => void;
  embedded?: boolean;
}

type GraphSceneState = ReturnType<typeof useGraphOverlayScene>;

function GraphOverlayPanel(props: {
  embedded: boolean;
  hasWavesData: boolean;
  viewMode: GraphViewMode;
  zoom: number;
  sceneState: GraphSceneState;
  adrSpotlight: AdrSpotlightState;
  archify: GraphArchifyState;
  entities?: StreamEntity[];
  docs?: KnowledgeDoc[];
  canvasScrollRef: React.RefObject<HTMLDivElement | null>;
  onViewModeChange: (next: GraphViewMode) => void;
  onLensChange?: (next: GraphLens) => void;
  onZoomChange: (next: "in" | "out" | "resetOrFit" | "fit") => void;
  onHoverNode: React.Dispatch<React.SetStateAction<string | null>>;
  onHoverEdge: React.Dispatch<React.SetStateAction<string | null>>;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenWaveEntity: (code: string) => void;
  onClose: () => void;
}) {
  const { embedded, hasWavesData, viewMode, sceneState, adrSpotlight, archify, onClose } = props;
  const { scene } = sceneState;
  const t = useT();
  const activeGraph = archify.filteredGraph;
  return (
    <motion.div
      key="graph-overlay-panel"
      role="dialog"
      aria-modal="true"
      aria-label={t("graph.title")}
      variants={OVERLAY_PANEL_VARIANTS}
      initial="hidden"
      animate="visible"
      exit="exit"
      onClick={(e) => { if (!embedded) e.stopPropagation(); }}
      className={cn(
        "flex w-[min(96vw,1380px)] flex-col overflow-hidden",
        embedded
          ? "h-full"
          : "h-[min(86vh,780px)] rounded-3xl border border-border-strong bg-surface shadow-[0_32px_90px_-24px_oklch(0_0_0/30%)] dark:shadow-[0_36px_100px_-20px_oklch(0_0_0/85%)]",
      )}
    >
      <GraphOverlayHeader
        embedded={embedded} nodeCount={scene.nodes.length} edgeCount={scene.edges.length}
        hiddenArchiveCount={scene.hiddenArchiveCount} viewMode={viewMode} hasWavesData={hasWavesData}
        effectiveLens={sceneState.effectiveLens} zoom={props.zoom} zoomMin={ZOOM_MIN} zoomMax={ZOOM_MAX}
        adrCoverage={adrSpotlight.coverage} adrSpotlightOpen={adrSpotlight.open}
        onToggleAdrSpotlight={adrSpotlight.toggle} onViewModeChange={props.onViewModeChange}
        onLensChange={props.onLensChange} onZoomOut={() => props.onZoomChange("out")}
        onZoomIn={() => props.onZoomChange("in")} onResetOrFit={() => props.onZoomChange("resetOrFit")}
        onFit={() => props.onZoomChange("fit")} onClose={onClose}
      />
      {viewMode !== "http" && viewMode !== "waves" && (
        <GraphArchifyToolbar
          embedded={embedded} availableKinds={archify.availableKinds} kindPreset={archify.kindPreset}
          allowedKinds={archify.allowedKinds} onSelectKindPreset={archify.selectKindPreset}
          onToggleKind={archify.toggleKind}
          reachRootLabel={archify.reachRootId ? shortNodeLabel(activeGraph, archify.reachRootId) : null}
          reachMode={archify.reachMode}
          upstreamCount={archify.reachResult?.upstreamCount ?? 0}
          downstreamCount={archify.reachResult?.downstreamCount ?? 0}
          onReachModeChange={archify.setReachMode} routeActive={archify.routeActive}
          routeSourceLabel={archify.effectiveRouteSourceId ? shortNodeLabel(activeGraph, archify.effectiveRouteSourceId) : null}
          routeTargetLabel={archify.routeTargetId ? shortNodeLabel(activeGraph, archify.routeTargetId) : null}
          routeResult={archify.routeResult}
          routePathLabels={(archify.routeResult?.nodePath ?? []).map((id) => shortNodeLabel(activeGraph, id))}
          onToggleRouteProbe={archify.toggleRouteProbe} onClearRouteProbe={archify.clearRouteProbe}
          workingSetOnly={archify.workingSetOnly} workingSetHiddenCount={archify.workingSetHiddenCount}
          onToggleWorkingSet={archify.toggleWorkingSet}
        />
      )}
      {adrSpotlight.open && viewMode !== "http" && (
        <GraphAdrCoverageStrip
          embedded={embedded} coverage={adrSpotlight.coverage}
          focusedGapNodeId={adrSpotlight.focusedNodeId} focusedGapEdgeId={adrSpotlight.focusedEdgeId}
          onFocusGap={adrSpotlight.focusGap} onDismiss={adrSpotlight.dismiss}
        />
      )}
      {viewMode === "http" ? (
        <div
          onClick={(e) => e.stopPropagation()}
          className={cn(
            "flex min-h-0 flex-1 flex-col overflow-hidden bg-surface",
            embedded && "rounded-2xl border border-border-subtle shadow-sm",
          )}
        >
          <HTTPRegistryPanel />
        </div>
      ) : viewMode === "waves" && hasWavesData ? (
        <div onClick={(e) => e.stopPropagation()} className="relative min-h-0 flex-1 overflow-hidden p-1 sm:p-2">
          <CausalWavesGraph entities={props.entities ?? []} docs={props.docs ?? []} onOpenEntity={props.onOpenWaveEntity} />
        </div>
      ) : (
        <GraphOverlayCanvas
          scene={scene} nodeMap={sceneState.nodeMap} zoom={props.zoom} embedded={embedded}
          canvasScrollRef={props.canvasScrollRef} hoveredNodeId={sceneState.effectiveHoveredNodeId}
          hoveredEdgeId={sceneState.effectiveHoveredEdgeId} hoveredEdge={sceneState.hoveredEdge}
          connectedSet={sceneState.connectedSet} reachDistances={sceneState.reachDistances}
          highlightedEdgeIds={sceneState.highlightedEdgeIds} routeBadgeByNodeId={sceneState.routeBadgeByNodeId}
          routeMode={archify.routeActive} onHoverNode={props.onHoverNode}
          onLeaveNode={(id) => props.onHoverNode((cur) => (cur === id ? null : cur))}
          onHoverEdge={props.onHoverEdge}
          onLeaveEdge={(id) => props.onHoverEdge((cur) => (cur === id ? null : cur))}
          onSelectNode={props.onSelectNode} onClose={onClose}
        />
      )}
      {viewMode !== "waves" && viewMode !== "http" && (
        <GraphOverlayLegendFooter embedded={embedded} viewMode={viewMode} />
      )}
    </motion.div>
  );
}

export function GraphOverlay({
  open, graph, sheets, focusedSheetId, entities, docs, lens, onLensChange,
  onClose, onSelectNode, onOpenEntity, embedded = false,
}: GraphOverlayProps) {
  const hasWavesData = Boolean(entities && entities.length > 0);
  const [viewMode, setViewMode] = React.useState<GraphViewMode>("horizon");
  const [hoveredNodeId, setHoveredNodeId] = React.useState<string | null>(null);
  const [hoveredEdgeId, setHoveredEdgeId] = React.useState<string | null>(null);
  const [zoom, setZoom] = React.useState<number>(1);
  const canvasScrollRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => { setZoom(1); }, [viewMode]);
  useGraphOverlayShortcuts(open, embedded, hasWavesData, onClose, setViewMode);

  const focusedSheet = sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const baseAnchorId = React.useMemo(() => sheetToGraphNodeId(focusedSheet, graph), [focusedSheet, graph]);
  const adrSpotlight = useAdrCoverageSpotlight(graph, viewMode, setViewMode);
  const archify = useGraphArchifyTools(graph, baseAnchorId);
  const sceneState = useGraphOverlayScene(
    archify, sheets, focusedSheetId, lens, viewMode, hoveredNodeId, hoveredEdgeId, adrSpotlight,
  );

  const handleZoomChange = React.useCallback((action: "in" | "out" | "resetOrFit" | "fit") => {
    if (action === "in") return setZoom((z) => clampZoom(z + ZOOM_STEP));
    if (action === "out") return setZoom((z) => clampZoom(z - ZOOM_STEP));
    if (action === "resetOrFit" && zoom !== 1) return setZoom(1);
    const el = canvasScrollRef.current;
    const { width, height } = sceneState.scene;
    if (!el || width <= 0 || height <= 0) return setZoom(1);
    setZoom(clampZoom(Math.min(Math.max(320, el.clientWidth - 32) / width, Math.max(240, el.clientHeight - 32) / height, 1)));
  }, [zoom, sceneState.scene]);

  const handleSelectNode = React.useCallback((node: GraphNode, opts: { shiftKey: boolean }) => {
    if (archify.routeActive) { archify.pickRouteNode(node.id); return; }
    if (opts.shiftKey) archify.setInspectedNodeId(node.id);
    onSelectNode(node, opts);
  }, [archify, onSelectNode]);

  const handleOpenWaveEntity = (code: string) => {
    if (onOpenEntity) { onOpenEntity(code); onClose(); return; }
    const node = graph.nodesById.get(`task:${code.toUpperCase()}`) ?? graph.nodesById.get(`task:${code}`);
    if (node) { onSelectNode(node, { shiftKey: false }); onClose(); }
  };

  const panelContent = (
    <GraphOverlayPanel
      embedded={embedded} hasWavesData={hasWavesData} viewMode={viewMode} zoom={zoom}
      sceneState={sceneState} adrSpotlight={adrSpotlight} archify={archify} entities={entities} docs={docs}
      canvasScrollRef={canvasScrollRef} onViewModeChange={setViewMode} onLensChange={onLensChange}
      onZoomChange={handleZoomChange} onHoverNode={setHoveredNodeId} onHoverEdge={setHoveredEdgeId}
      onSelectNode={handleSelectNode} onOpenWaveEntity={handleOpenWaveEntity} onClose={onClose}
    />
  );

  if (embedded) return open ? panelContent : null;
  return (
    <AnimatePresence>
      {open && (
        <motion.div
          key="graph-overlay-backdrop"
          variants={OVERLAY_BACKDROP_VARIANTS}
          initial="hidden"
          animate="visible"
          exit="exit"
          onClick={onClose}
          className="fixed inset-0 z-50 flex items-center justify-center bg-canvas/85 backdrop-blur-md p-4 sm:p-6"
        >
          {panelContent}
        </motion.div>
      )}
    </AnimatePresence>
  );
}
