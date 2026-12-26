import { AnimatePresence, motion } from "motion/react";
import { Waves } from "lucide-react";
import * as React from "react";
import { EmptyState } from "@/components/ui/empty-state";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { CausalWavesGraph } from "@/features/desk/causal-waves-graph";
import {
  type AdrSpotlightState,
  type GraphViewMode,
  shortNodeLabel,
  useAdrCoverageSpotlight,
} from "@/features/desk/graph-adr-coverage";
import { GraphFloatingHud } from "@/features/desk/graph-floating-hud";
import { GraphNodeInspector } from "@/features/desk/graph-node-inspector";
import { GraphOverlayCanvas } from "@/features/desk/graph-overlay-canvas";
import {
  GraphAdrCoverageStrip,
  GraphArchifyToolbar,
  GraphOverlayHeader,
} from "@/features/desk/graph-overlay-controls";
import { HTTPRegistryPanel } from "@/features/desk/http-registry";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { type GraphArchifyState, useGraphArchifyTools } from "@/features/desk/use-graph-archify";
import { type GraphSceneState, useGraphOverlayScene } from "@/features/desk/use-graph-scene";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import {
  type GraphLens,
  type GraphNode,
  type RealityGraph,
  sheetToGraphNodeId,
} from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { useDeskHotkeys } from "@/lib/use-desk-hotkeys";

export {
  type AdrCoverageGapItem,
  type AdrCoverageSummary,
  computeAdrCoverageSummary,
  useAdrCoverageSpotlight,
} from "@/features/desk/graph-adr-coverage";
export { buildGraphBezier } from "@/features/desk/graph-geometry";

const ZOOM_MIN = 0.35;
const ZOOM_MAX = 1.8;
const ZOOM_STEP = 0.15;
const clampZoom = (v: number) => Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, Math.round(v * 100) / 100));

function useGraphZoom(
  canvasScrollRef: React.RefObject<HTMLDivElement | null>,
  viewMode: GraphViewMode,
  sceneWidth: number,
  sceneHeight: number,
) {
  const [zoom, setZoom] = React.useState<number>(1);

  const computeFitZoom = React.useCallback((w: number, h: number): number => {
    const el = canvasScrollRef.current;
    if (!el || w <= 0 || h <= 0 || el.clientWidth <= 0 || el.clientHeight <= 0) return 1;
    return clampZoom(Math.min(Math.max(320, el.clientWidth - 32) / w, Math.max(240, el.clientHeight - 32) / h, 1));
  }, [canvasScrollRef]);

  React.useEffect(() => {
    setZoom(viewMode === "layers" ? computeFitZoom(sceneWidth, sceneHeight) : 1);
  }, [viewMode, computeFitZoom, sceneWidth, sceneHeight]);

  const handleZoomChange = React.useCallback((action: "in" | "out" | "resetOrFit" | "fit") => {
    if (action === "in") return setZoom((z) => clampZoom(z + ZOOM_STEP));
    if (action === "out") return setZoom((z) => clampZoom(z - ZOOM_STEP));
    if (action === "resetOrFit" && zoom !== 1) return setZoom(1);
    setZoom(computeFitZoom(sceneWidth, sceneHeight));
  }, [zoom, computeFitZoom, sceneWidth, sceneHeight]);

  const handleWheelZoom = React.useCallback((deltaY: number) => {
    setZoom((z) => clampZoom(z * Math.exp(-deltaY * 0.002)));
  }, []);

  return { zoom, handleZoomChange, handleWheelZoom };
}

function useGraphOverlayShortcuts(
  open: boolean,
  embedded: boolean,
  disableViewShortcut: boolean,
  hasWavesData: boolean,
  viewMode: GraphViewMode,
  searchInputRef: React.RefObject<HTMLInputElement | null>,
  onDismissInternal: () => boolean,
  onClose: () => void,
  setViewMode: React.Dispatch<React.SetStateAction<GraphViewMode>>,
) {
  useDeskHotkeys(
    "v",
    (event) => {
      event.preventDefault();
      setViewMode((m) =>
        m === "horizon" ? (hasWavesData ? "waves" : "layers")
          : m === "waves" ? "layers"
            : m === "layers" ? "http" : "horizon",
      );
    },
    { enabled: open && !disableViewShortcut },
  );

  useDeskHotkeys(
    "g",
    (event) => { event.preventDefault(); onClose(); },
    { enabled: open && !embedded },
  );

  React.useEffect(() => {
    if (!open || typeof window === "undefined") return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.repeat) return;
      if (event.key === "Escape") {
        if (typeof document !== "undefined" && typeof document.querySelector === "function") {
          if (document.querySelector('[data-slot="dialog-content"], [data-popup-open], [role="menu"]')) return;
        }
        event.preventDefault();
        event.stopPropagation();
        if (onDismissInternal()) return;
        onClose();
        return;
      }
      if ((event.key === "/" || event.code === "Slash") && !event.metaKey && !event.ctrlKey && !event.altKey) {
        if (viewMode === "http" || viewMode === "waves") return;
        const target = event.target as HTMLElement | null;
        if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable)) return;
        event.preventDefault();
        searchInputRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [open, viewMode, searchInputRef, onDismissInternal, onClose]);
}

export interface GraphOverlayMetrics {
  nodeCount: number;
  edgeCount: number;
  hiddenArchiveCount: number;
}

export interface GraphOverlayProps {
  open: boolean;
  graph: RealityGraph;
  sheets: DeskSheet[];
  focusedSheetId: string;
  entities?: StreamEntity[];
  docs?: KnowledgeDoc[];
  lens?: GraphLens;
  onClose: () => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntity?: (code: string) => void;
  embedded?: boolean;
  hideHeader?: boolean;
  viewMode?: GraphViewMode;
  onViewModeChange?: (next: GraphViewMode) => void;
  disableViewShortcut?: boolean;
  onSceneMetricsChange?: (metrics: GraphOverlayMetrics) => void;
}

interface GraphOverlayPanelProps {
  embedded: boolean;
  hideHeader: boolean;
  hasWavesData: boolean;
  hasSourceNodes: boolean;
  graph: RealityGraph;
  viewMode: GraphViewMode;
  zoom: number;
  selectedNode: GraphNode | null;
  searchQuery: string;
  kindLensOpen: boolean;
  sceneState: GraphSceneState;
  adrSpotlight: AdrSpotlightState;
  archify: GraphArchifyState;
  entities?: StreamEntity[];
  docs?: KnowledgeDoc[];
  canvasScrollRef: React.RefObject<HTMLDivElement | null>;
  searchInputRef: React.RefObject<HTMLInputElement | null>;
  onViewModeChange: (next: GraphViewMode) => void;
  onZoomChange: (next: "in" | "out" | "resetOrFit" | "fit") => void;
  onWheelZoom: (deltaY: number) => void;
  onSearchQueryChange: (next: string) => void;
  onSubmitSearch: () => void;
  onKindLensOpenChange: (next: boolean) => void;
  onHoverNode: React.Dispatch<React.SetStateAction<string | null>>;
  onHoverEdge: React.Dispatch<React.SetStateAction<string | null>>;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onInspectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenNodeSheet: (node: GraphNode) => void;
  onSelectInspectorNodeId: (nodeId: string | null) => void;
  onOpenWaveEntity: (code: string) => void;
  onClose: () => void;
}

function GraphOverlayBody(props: GraphOverlayPanelProps) {
  const t = useT();
  const { embedded, hasWavesData, hasSourceNodes, viewMode, sceneState, archify, selectedNode, onClose } = props;
  if (viewMode === "http") {
    return (
      <div
        onClick={(e) => e.stopPropagation()}
        className="flex min-h-0 flex-1 flex-col overflow-hidden bg-surface"
      >
        <HTTPRegistryPanel />
      </div>
    );
  }
  if (viewMode === "waves") {
    return (
      <div onClick={(e) => e.stopPropagation()} className="relative flex min-h-0 flex-1 flex-col overflow-hidden bg-canvas/30 p-3 sm:p-4">
        {hasWavesData ? (
          <CausalWavesGraph entities={props.entities ?? []} docs={props.docs ?? []} onOpenEntity={props.onOpenWaveEntity} />
        ) : (
          <div data-graph-waves-empty="true" className="flex flex-1 items-center justify-center">
            <EmptyState
              icon={<Waves className="size-5 opacity-60" />}
              title={t("graph.modeWaves")}
              description={t("graph.footerWaves")}
            />
          </div>
        )}
      </div>
    );
  }
  const floatingHud = (
    <GraphFloatingHud
      viewMode={viewMode} zoom={props.zoom} zoomMin={ZOOM_MIN} zoomMax={ZOOM_MAX}
      onZoomOut={() => props.onZoomChange("out")} onZoomIn={() => props.onZoomChange("in")}
      onResetOrFit={() => props.onZoomChange("resetOrFit")} onFit={() => props.onZoomChange("fit")}
    />
  );

  return (
    <div className="flex min-h-0 flex-1 overflow-hidden">
      <GraphOverlayCanvas
        scene={sceneState.scene} nodeMap={sceneState.nodeMap} zoom={props.zoom} embedded={embedded}
        canvasScrollRef={props.canvasScrollRef} hoveredNodeId={sceneState.effectiveHoveredNodeId}
        hoveredEdgeId={sceneState.effectiveHoveredEdgeId} hoveredEdge={sceneState.hoveredEdge}
        selectedNodeId={selectedNode?.id ?? null} connectedSet={sceneState.connectedSet}
        searchMatchedNodeIds={sceneState.searchMatchedNodeIds} reachDistances={sceneState.reachDistances}
        highlightedEdgeIds={sceneState.highlightedEdgeIds} routeBadgeByNodeId={sceneState.routeBadgeByNodeId}
        routeMode={archify.routeActive} workingSetNoSeeds={archify.workingSetNoSeeds}
        hasSourceNodes={hasSourceNodes} floatingHud={floatingHud} onWheelZoom={props.onWheelZoom}
        onDisableWorkingSet={archify.disableWorkingSet} onResetFilters={archify.resetFilters}
        onHoverNode={props.onHoverNode} onLeaveNode={(id) => props.onHoverNode((cur) => (cur === id ? null : cur))}
        onHoverEdge={props.onHoverEdge} onLeaveEdge={(id) => props.onHoverEdge((cur) => (cur === id ? null : cur))}
        onSelectNode={props.onSelectNode} onInspectNode={props.onInspectNode}
        onOpenNode={props.onOpenNodeSheet} onClose={onClose}
      />
      {selectedNode && (
        <GraphNodeInspector
          node={selectedNode}
          graph={archify.filteredGraph.nodesById.has(selectedNode.id) ? archify.filteredGraph : props.graph}
          isBfsCenter={archify.inspectedNodeId === selectedNode.id && archify.reachMode !== "all"}
          reachMode={archify.reachMode}
          upstreamCount={archify.reachResult?.upstreamCount ?? 0}
          downstreamCount={archify.reachResult?.downstreamCount ?? 0}
          isPinnedWorkingSet={archify.pinnedWorkingSetIds.has(selectedNode.id)}
          onClose={() => props.onSelectInspectorNodeId(null)} onOpenSheet={props.onOpenNodeSheet}
          onSetBfsCenter={archify.focusBfsCenter} onReachModeChange={archify.setReachMode}
          onToggleWorkingSetPin={archify.toggleWorkingSetSeed} onStartRouteFrom={archify.startRouteFrom}
          onSelectNeighbor={(id) => props.onSelectInspectorNodeId(id)}
        />
      )}
    </div>
  );
}

function GraphOverlayPanel(props: GraphOverlayPanelProps) {
  const { embedded, hideHeader, hasWavesData, viewMode, sceneState, adrSpotlight, archify, onClose } = props;
  const { scene } = sceneState;
  const t = useT();
  const activeGraph = archify.filteredGraph;
  const content = (
    <>
      {!hideHeader && (
        <GraphOverlayHeader
          embedded={embedded} nodeCount={scene.nodes.length} edgeCount={scene.edges.length}
          hiddenArchiveCount={scene.hiddenArchiveCount} viewMode={viewMode} hasWavesData={hasWavesData}
          onViewModeChange={props.onViewModeChange} onClose={onClose}
        />
      )}
      {viewMode !== "http" && viewMode !== "waves" && (
        <GraphArchifyToolbar
          embedded={embedded} availableKinds={archify.availableKinds} kindPreset={archify.kindPreset}
          allowedKinds={archify.allowedKinds} onSelectKindPreset={archify.selectKindPreset}
          onToggleKind={archify.toggleKind}
          reachRootLabel={archify.reachRootId ? shortNodeLabel(activeGraph, archify.reachRootId) : null}
          reachMode={archify.reachMode} upstreamCount={archify.reachResult?.upstreamCount ?? 0}
          downstreamCount={archify.reachResult?.downstreamCount ?? 0} onReachModeChange={archify.setReachMode}
          routeActive={archify.routeActive}
          routeSourceLabel={archify.effectiveRouteSourceId ? shortNodeLabel(activeGraph, archify.effectiveRouteSourceId) : null}
          routeTargetLabel={archify.routeTargetId ? shortNodeLabel(activeGraph, archify.routeTargetId) : null}
          routeResult={archify.routeResult}
          routePathLabels={(archify.routeResult?.nodePath ?? []).map((id) => shortNodeLabel(activeGraph, id))}
          onToggleRouteProbe={archify.toggleRouteProbe} onClearRouteProbe={archify.clearRouteProbe}
          workingSetOnly={archify.workingSetOnly} workingSetHasSeeds={archify.workingSetHasSeeds}
          workingSetHiddenCount={archify.workingSetHiddenCount} onToggleWorkingSet={archify.toggleWorkingSet}
          searchQuery={props.searchQuery} searchMatchCount={sceneState.searchMatchedNodeIds?.size}
          searchTotalCount={scene.nodes.length} searchInputRef={props.searchInputRef}
          onSearchQueryChange={props.onSearchQueryChange} onSubmitSearch={props.onSubmitSearch}
          kindLensOpen={props.kindLensOpen} onKindLensOpenChange={props.onKindLensOpenChange}
          adrCoverage={adrSpotlight.coverage} adrSpotlightOpen={adrSpotlight.open}
          onToggleAdrSpotlight={adrSpotlight.toggle}
        />
      )}
      {adrSpotlight.open && viewMode !== "http" && (
        <GraphAdrCoverageStrip
          embedded={embedded} coverage={adrSpotlight.coverage}
          focusedGapNodeId={adrSpotlight.focusedNodeId} focusedGapEdgeId={adrSpotlight.focusedEdgeId}
          onFocusGap={adrSpotlight.focusGap} onDismiss={adrSpotlight.dismiss}
        />
      )}
      <GraphOverlayBody {...props} />
    </>
  );

  if (embedded) {
    return (
      <div
        role={hideHeader ? undefined : "dialog"}
        aria-modal={hideHeader ? undefined : "true"}
        aria-label={t("graph.title")}
        data-graph-overlay-panel="true" onClick={(e) => e.stopPropagation()}
        className="flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden"
      >
        {content}
      </div>
    );
  }
  return (
    <motion.div
      key="graph-overlay-panel" role="dialog" aria-modal="true" aria-label={t("graph.title")}
      data-graph-overlay-panel="true" variants={OVERLAY_PANEL_VARIANTS}
      initial="hidden" animate="visible" exit="exit" onClick={(e) => e.stopPropagation()}
      className="flex h-[min(86vh,780px)] w-[min(96vw,1380px)] flex-col overflow-hidden rounded-3xl border border-border-strong bg-surface shadow-[0_32px_90px_-24px_oklch(0_0_0/30%)] dark:shadow-[0_36px_100px_-20px_oklch(0_0_0/85%)]"
    >
      {content}
    </motion.div>
  );
}

function useControlledViewMode(
  controlled: GraphViewMode | undefined,
  onChange: ((next: GraphViewMode) => void) | undefined,
): [GraphViewMode, React.Dispatch<React.SetStateAction<GraphViewMode>>] {
  const [local, setLocal] = React.useState<GraphViewMode>(controlled ?? "horizon");
  const current = controlled ?? local;
  const setViewMode = React.useCallback<React.Dispatch<React.SetStateAction<GraphViewMode>>>(
    (action) => {
      const next = typeof action === "function" ? action(current) : action;
      if (controlled === undefined) setLocal(next);
      onChange?.(next);
    },
    [controlled, current, onChange],
  );
  return [current, setViewMode];
}

export function GraphOverlay({
  open, graph, sheets, focusedSheetId, entities, docs, lens,
  onClose, onSelectNode, onOpenEntity, embedded = false,
  hideHeader = false, viewMode: controlledViewMode, onViewModeChange,
  disableViewShortcut = false, onSceneMetricsChange,
}: GraphOverlayProps) {
  const hasWavesData = Boolean(entities && entities.length > 0);
  const [viewMode, setViewMode] = useControlledViewMode(controlledViewMode, onViewModeChange);
  const [hoveredNodeId, setHoveredNodeId] = React.useState<string | null>(null);
  const [hoveredEdgeId, setHoveredEdgeId] = React.useState<string | null>(null);
  const [selectedNodeId, setSelectedNodeId] = React.useState<string | null>(null);
  const [searchQuery, setSearchQuery] = React.useState<string>("");
  const [kindLensOpen, setKindLensOpen] = React.useState<boolean>(false);
  const canvasScrollRef = React.useRef<HTMLDivElement | null>(null);
  const searchInputRef = React.useRef<HTMLInputElement | null>(null);

  const focusedSheet = sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const baseAnchorId = React.useMemo(() => sheetToGraphNodeId(focusedSheet, graph), [focusedSheet, graph]);
  const adrSpotlight = useAdrCoverageSpotlight(graph, viewMode, setViewMode);
  const archify = useGraphArchifyTools(graph, baseAnchorId);
  const sceneState = useGraphOverlayScene(
    archify, sheets, focusedSheetId, lens, viewMode, hoveredNodeId, hoveredEdgeId, adrSpotlight, searchQuery,
  );
  const { zoom, handleZoomChange, handleWheelZoom } = useGraphZoom(
    canvasScrollRef, viewMode, sceneState.scene.width, sceneState.scene.height,
  );

  React.useEffect(() => {
    onSceneMetricsChange?.({
      nodeCount: sceneState.scene.nodes.length,
      edgeCount: sceneState.scene.edges.length,
      hiddenArchiveCount: sceneState.scene.hiddenArchiveCount,
    });
  }, [onSceneMetricsChange, sceneState.scene.nodes.length, sceneState.scene.edges.length, sceneState.scene.hiddenArchiveCount]);

  const dismissInternalMode = React.useCallback((): boolean => {
    if (kindLensOpen) { setKindLensOpen(false); return true; }
    if (searchQuery.trim().length > 0) { setSearchQuery(""); searchInputRef.current?.blur(); return true; }
    if (archify.routeActive) { archify.clearRouteProbe(); return true; }
    if (adrSpotlight.open) { adrSpotlight.dismiss(); return true; }
    if (selectedNodeId !== null) { setSelectedNodeId(null); return true; }
    if (archify.reachMode !== "all" || archify.inspectedNodeId !== null) { archify.clearInspection(); return true; }
    return false;
  }, [kindLensOpen, searchQuery, archify, adrSpotlight, selectedNodeId]);

  useGraphOverlayShortcuts(
    open, embedded, disableViewShortcut, hasWavesData, viewMode, searchInputRef, dismissInternalMode, onClose, setViewMode,
  );

  const handleInspectNode = React.useCallback((node: GraphNode, opts: { shiftKey: boolean }) => {
    if (archify.routeActive) { archify.pickRouteNode(node.id); return; }
    setSelectedNodeId(node.id);
    if (opts.shiftKey) { archify.setInspectedNodeId(node.id); onSelectNode(node, opts); }
  }, [archify, onSelectNode]);

  const handleOpenNodeSheet = React.useCallback((node: GraphNode) => {
    onSelectNode(node, { shiftKey: false });
    onClose();
  }, [onSelectNode, onClose]);

  const handleSubmitSearch = React.useCallback(() => {
    const firstId = sceneState.searchMatchedNodeIds?.values().next().value;
    if (firstId) setSelectedNodeId(firstId);
  }, [sceneState.searchMatchedNodeIds]);

  const handleOpenWaveEntity = (code: string) => {
    if (onOpenEntity) { onOpenEntity(code); onClose(); return; }
    const node = graph.nodesById.get(`task:${code.toUpperCase()}`) ?? graph.nodesById.get(`task:${code}`);
    if (node) { onSelectNode(node, { shiftKey: false }); onClose(); }
  };

  const selectedNode = selectedNodeId
    ? (archify.filteredGraph.nodesById.get(selectedNodeId) ?? graph.nodesById.get(selectedNodeId) ?? null)
    : null;

  const panelContent = (
    <GraphOverlayPanel
      embedded={embedded} hideHeader={hideHeader} hasWavesData={hasWavesData} hasSourceNodes={graph.nodesById.size > 0}
      graph={graph} viewMode={viewMode} zoom={zoom} selectedNode={selectedNode}
      searchQuery={searchQuery} kindLensOpen={kindLensOpen} sceneState={sceneState}
      adrSpotlight={adrSpotlight} archify={archify} entities={entities} docs={docs}
      canvasScrollRef={canvasScrollRef} searchInputRef={searchInputRef}
      onViewModeChange={setViewMode}
      onZoomChange={handleZoomChange} onWheelZoom={handleWheelZoom}
      onSearchQueryChange={setSearchQuery} onSubmitSearch={handleSubmitSearch}
      onKindLensOpenChange={setKindLensOpen} onHoverNode={setHoveredNodeId}
      onHoverEdge={setHoveredEdgeId} onSelectNode={onSelectNode} onInspectNode={handleInspectNode}
      onOpenNodeSheet={handleOpenNodeSheet} onSelectInspectorNodeId={setSelectedNodeId}
      onOpenWaveEntity={handleOpenWaveEntity} onClose={onClose}
    />
  );

  if (embedded) return open ? panelContent : null;
  return (
    <AnimatePresence>
      {open && (
        <motion.div
          key="graph-overlay-backdrop" data-graph-overlay-backdrop="true"
          variants={OVERLAY_BACKDROP_VARIANTS} initial="hidden" animate="visible" exit="exit"
          onClick={onClose}
          className="fixed inset-0 z-50 flex items-center justify-center bg-canvas/85 backdrop-blur-md p-4 sm:p-6"
        >
          {panelContent}
        </motion.div>
      )}
    </AnimatePresence>
  );
}
