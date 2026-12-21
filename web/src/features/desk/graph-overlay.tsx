import { AnimatePresence, motion } from "motion/react";
import * as React from "react";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { CausalWavesGraph } from "@/features/desk/causal-waves-graph";
import {
  type AdrSpotlightState,
  type GraphViewMode,
  shortNodeLabel,
  useAdrCoverageSpotlight,
} from "@/features/desk/graph-adr-coverage";
import { GraphOverlayCanvas } from "@/features/desk/graph-overlay-canvas";
import {
  GraphAdrCoverageStrip,
  GraphArchifyToolbar,
  GraphOverlayHeader,
  GraphOverlayLegendFooter,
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

const ZOOM_MIN = 0.5;
const ZOOM_MAX = 1.25;
const ZOOM_STEP = 0.1;
const clampZoom = (v: number) => Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, Math.round(v * 100) / 100));

function useGraphOverlayShortcuts(
  open: boolean,
  embedded: boolean,
  hasWavesData: boolean,
  onDismissInternal: () => boolean,
  onClose: () => void,
  setViewMode: React.Dispatch<React.SetStateAction<GraphViewMode>>,
) {
  useDeskHotkeys(
    "v",
    (event) => {
      event.preventDefault();
      setViewMode((m) =>
        m === "horizon"
          ? hasWavesData
            ? "waves"
            : "layers"
          : m === "waves"
            ? "layers"
            : m === "layers"
              ? "http"
              : "horizon",
      );
    },
    { enabled: open },
  );

  useDeskHotkeys(
    "g",
    (event) => {
      event.preventDefault();
      onClose();
    },
    { enabled: open && !embedded },
  );

  React.useEffect(() => {
    if (!open || typeof window === "undefined") return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.repeat) return;
      if (typeof document !== "undefined" && typeof document.querySelector === "function") {
        if (document.querySelector('[data-slot="dialog-content"], [data-popup-open], [role="menu"]')) return;
      }
      event.preventDefault();
      event.stopPropagation();
      if (onDismissInternal()) return;
      onClose();
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [open, onDismissInternal, onClose]);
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

interface GraphOverlayPanelProps {
  embedded: boolean;
  hasWavesData: boolean;
  hasSourceNodes: boolean;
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
}

function GraphOverlayBody(props: GraphOverlayPanelProps) {
  const { embedded, hasWavesData, hasSourceNodes, viewMode, sceneState, archify, onClose } = props;
  if (viewMode === "http") {
    return (
      <div
        onClick={(e) => e.stopPropagation()}
        className={cn(
          "flex min-h-0 flex-1 flex-col overflow-hidden bg-surface",
          embedded && "rounded-2xl border border-border-subtle shadow-sm",
        )}
      >
        <HTTPRegistryPanel />
      </div>
    );
  }
  if (viewMode === "waves" && hasWavesData) {
    return (
      <div onClick={(e) => e.stopPropagation()} className="relative min-h-0 flex-1 overflow-hidden p-1 sm:p-2">
        <CausalWavesGraph entities={props.entities ?? []} docs={props.docs ?? []} onOpenEntity={props.onOpenWaveEntity} />
      </div>
    );
  }
  return (
    <GraphOverlayCanvas
      scene={sceneState.scene} nodeMap={sceneState.nodeMap} zoom={props.zoom} embedded={embedded}
      canvasScrollRef={props.canvasScrollRef} hoveredNodeId={sceneState.effectiveHoveredNodeId}
      hoveredEdgeId={sceneState.effectiveHoveredEdgeId} hoveredEdge={sceneState.hoveredEdge}
      connectedSet={sceneState.connectedSet} reachDistances={sceneState.reachDistances}
      highlightedEdgeIds={sceneState.highlightedEdgeIds} routeBadgeByNodeId={sceneState.routeBadgeByNodeId}
      routeMode={archify.routeActive} workingSetNoSeeds={archify.workingSetNoSeeds}
      hasSourceNodes={hasSourceNodes} onDisableWorkingSet={archify.disableWorkingSet}
      onResetFilters={archify.resetFilters} onHoverNode={props.onHoverNode}
      onLeaveNode={(id) => props.onHoverNode((cur) => (cur === id ? null : cur))}
      onHoverEdge={props.onHoverEdge}
      onLeaveEdge={(id) => props.onHoverEdge((cur) => (cur === id ? null : cur))}
      onSelectNode={props.onSelectNode} onClose={onClose}
    />
  );
}

function GraphOverlayPanel(props: GraphOverlayPanelProps) {
  const { embedded, hasWavesData, viewMode, sceneState, adrSpotlight, archify, onClose } = props;
  const { scene } = sceneState;
  const t = useT();
  const activeGraph = archify.filteredGraph;
  const content = (
    <>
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
          workingSetOnly={archify.workingSetOnly} workingSetHasSeeds={archify.workingSetHasSeeds}
          workingSetHiddenCount={archify.workingSetHiddenCount} onToggleWorkingSet={archify.toggleWorkingSet}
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
      {viewMode !== "waves" && viewMode !== "http" && (
        <GraphOverlayLegendFooter embedded={embedded} viewMode={viewMode} />
      )}
    </>
  );

  if (embedded) {
    return (
      <div
        role="dialog" aria-modal="true" aria-label={t("graph.title")}
        data-graph-overlay-panel="true" onClick={(e) => e.stopPropagation()}
        className="flex h-full w-full flex-col overflow-hidden"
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

  const focusedSheet = sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const baseAnchorId = React.useMemo(() => sheetToGraphNodeId(focusedSheet, graph), [focusedSheet, graph]);
  const adrSpotlight = useAdrCoverageSpotlight(graph, viewMode, setViewMode);
  const archify = useGraphArchifyTools(graph, baseAnchorId);
  const sceneState = useGraphOverlayScene(
    archify, sheets, focusedSheetId, lens, viewMode, hoveredNodeId, hoveredEdgeId, adrSpotlight,
  );

  const dismissInternalMode = React.useCallback((): boolean => {
    if (archify.routeActive) { archify.clearRouteProbe(); return true; }
    if (adrSpotlight.open) { adrSpotlight.dismiss(); return true; }
    if (archify.reachMode !== "all" || archify.inspectedNodeId !== null) {
      archify.clearInspection();
      return true;
    }
    return false;
  }, [archify, adrSpotlight]);

  useGraphOverlayShortcuts(open, embedded, hasWavesData, dismissInternalMode, onClose, setViewMode);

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
      embedded={embedded} hasWavesData={hasWavesData} hasSourceNodes={graph.nodesById.size > 0}
      viewMode={viewMode} zoom={zoom} sceneState={sceneState} adrSpotlight={adrSpotlight}
      archify={archify} entities={entities} docs={docs} canvasScrollRef={canvasScrollRef}
      onViewModeChange={setViewMode} onLensChange={onLensChange} onZoomChange={handleZoomChange}
      onHoverNode={setHoveredNodeId} onHoverEdge={setHoveredEdgeId}
      onSelectNode={handleSelectNode} onOpenWaveEntity={handleOpenWaveEntity} onClose={onClose}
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
