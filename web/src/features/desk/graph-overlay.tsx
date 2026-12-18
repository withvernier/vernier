import * as React from "react";
import { AnimatePresence, motion } from "motion/react";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { CausalWavesGraph } from "@/features/desk/causal-waves-graph";
import { HTTPRegistryPanel } from "@/features/desk/http-registry";
import { GraphOverlayCanvas } from "@/features/desk/graph-overlay-canvas";
import {
  GraphOverlayHeader,
  GraphOverlayLegendFooter,
  type GraphViewMode,
} from "@/features/desk/graph-overlay-controls";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { normalizeShortcutKey } from "@/lib/keyboard";
import { OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import {
  defaultLensForNode,
  selectEgoGraph,
  selectStratifiedGraph,
  sheetToGraphNodeId,
  type GraphLens,
  type GraphNode,
  type RealityGraph,
} from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

export { buildGraphBezier } from "@/features/desk/graph-overlay-canvas";

const ZOOM_MIN = 0.5;
const ZOOM_MAX = 1.25;
const ZOOM_STEP = 0.1;

function clampZoom(v: number): number {
  return Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, Math.round(v * 100) / 100));
}

function useGraphOverlayShortcuts(
  open: boolean,
  embedded: boolean,
  hasWavesData: boolean,
  onClose: () => void,
  setViewMode: React.Dispatch<React.SetStateAction<GraphViewMode>>,
) {
  React.useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null;
      if (
        t?.tagName === "INPUT" ||
        t?.tagName === "TEXTAREA" ||
        t?.isContentEditable ||
        e.metaKey ||
        e.ctrlKey ||
        e.altKey
      ) {
        return;
      }
      const key = normalizeShortcutKey(e);
      if (key === "v") {
        e.preventDefault();
        setViewMode((m) =>
          m === "horizon"
            ? hasWavesData
              ? "waves"
              : "layers"
            : m === "waves"
              ? "layers"
              : m === "layers" ? "http" : "horizon",
        );
        return;
      }
      if (!embedded && (key === "escape" || key === "g")) {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, embedded, onClose, hasWavesData, setViewMode]);
}

function useGraphOverlayScene(
  graph: RealityGraph,
  sheets: DeskSheet[],
  focusedSheetId: string,
  lens: GraphLens | undefined,
  viewMode: GraphViewMode,
  hoveredNodeId: string | null,
  hoveredEdgeId: string | null,
) {
  const focusedSheet =
    sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const anchorNodeId = React.useMemo(
    () => sheetToGraphNodeId(focusedSheet, graph),
    [focusedSheet, graph],
  );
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

  const nodeMap = React.useMemo(
    () => new Map(scene.nodes.map((n) => [n.node.id, n])),
    [scene.nodes],
  );
  const hoveredEdge = hoveredEdgeId
    ? (scene.edges.find((e) => e.id === hoveredEdgeId) ?? null)
    : null;
  const connectedSet = React.useMemo(() => {
    if (hoveredEdge) return new Set<string>([hoveredEdge.from, hoveredEdge.to]);
    if (!hoveredNodeId) return null;
    const set = new Set<string>([hoveredNodeId]);
    for (const e of scene.edges) {
      if (e.from === hoveredNodeId) set.add(e.to);
      if (e.to === hoveredNodeId) set.add(e.from);
    }
    return set;
  }, [hoveredNodeId, hoveredEdge, scene.edges]);

  return { effectiveLens, scene, nodeMap, hoveredEdge, connectedSet };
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
  /** Default click stacks/focuses on desk & closes; shiftKey keeps graph open while stacking! */
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntity?: (code: string) => void;
  /** When true, renders directly inside DeskOverlayStage (no duplicate fixed backdrop or G/Esc listener). */
  embedded?: boolean;
}

interface GraphOverlayPanelProps {
  embedded: boolean;
  hasWavesData: boolean;
  viewMode: GraphViewMode;
  effectiveLens: GraphLens;
  zoom: number;
  scene: ReturnType<typeof useGraphOverlayScene>["scene"];
  nodeMap: ReturnType<typeof useGraphOverlayScene>["nodeMap"];
  entities?: StreamEntity[];
  docs?: KnowledgeDoc[];
  canvasScrollRef: React.RefObject<HTMLDivElement | null>;
  hoveredNodeId: string | null;
  hoveredEdgeId: string | null;
  hoveredEdge: ReturnType<typeof useGraphOverlayScene>["hoveredEdge"];
  connectedSet: Set<string> | null;
  onViewModeChange: (next: GraphViewMode) => void;
  onLensChange?: (next: GraphLens) => void;
  onZoomOut: () => void;
  onZoomIn: () => void;
  onResetOrFit: () => void;
  onFit: () => void;
  onHoverNode: (id: string) => void;
  onLeaveNode: (id: string) => void;
  onHoverEdge: (id: string) => void;
  onLeaveEdge: (id: string) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenWaveEntity: (code: string) => void;
  onClose: () => void;
}

function GraphOverlayPanel({
  embedded,
  hasWavesData,
  viewMode,
  effectiveLens,
  zoom,
  scene,
  nodeMap,
  entities,
  docs,
  canvasScrollRef,
  hoveredNodeId,
  hoveredEdgeId,
  hoveredEdge,
  connectedSet,
  onViewModeChange,
  onLensChange,
  onZoomOut,
  onZoomIn,
  onResetOrFit,
  onFit,
  onHoverNode,
  onLeaveNode,
  onHoverEdge,
  onLeaveEdge,
  onSelectNode,
  onOpenWaveEntity,
  onClose,
}: GraphOverlayPanelProps) {
  const t = useT();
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
      onClick={(e) => {
        if (!embedded) e.stopPropagation();
      }}
      className={cn(
        "flex w-[min(96vw,1380px)] flex-col overflow-hidden",
        embedded
          ? "h-full"
          : "h-[min(86vh,780px)] rounded-3xl border border-border-strong bg-surface shadow-[0_32px_90px_-24px_oklch(0_0_0/30%)] dark:shadow-[0_36px_100px_-20px_oklch(0_0_0/85%)]",
      )}
    >
      <GraphOverlayHeader
        embedded={embedded}
        nodeCount={scene.nodes.length}
        edgeCount={scene.edges.length}
        hiddenArchiveCount={scene.hiddenArchiveCount}
        viewMode={viewMode}
        hasWavesData={hasWavesData}
        effectiveLens={effectiveLens}
        zoom={zoom}
        zoomMin={ZOOM_MIN}
        zoomMax={ZOOM_MAX}
        onViewModeChange={onViewModeChange}
        onLensChange={onLensChange}
        onZoomOut={onZoomOut}
        onZoomIn={onZoomIn}
        onResetOrFit={onResetOrFit}
        onFit={onFit}
        onClose={onClose}
      />

      {viewMode === "http" ? <HTTPRegistryPanel /> : viewMode === "waves" && hasWavesData ? (
        <div
          onClick={(e) => e.stopPropagation()}
          className="relative min-h-0 flex-1 overflow-hidden p-1 sm:p-2"
        >
          <CausalWavesGraph
            entities={entities ?? []}
            docs={docs ?? []}
            onOpenEntity={onOpenWaveEntity}
          />
        </div>
      ) : (
        <GraphOverlayCanvas
          scene={scene}
          nodeMap={nodeMap}
          zoom={zoom}
          embedded={embedded}
          canvasScrollRef={canvasScrollRef}
          hoveredNodeId={hoveredNodeId}
          hoveredEdgeId={hoveredEdgeId}
          hoveredEdge={hoveredEdge}
          connectedSet={connectedSet}
          onHoverNode={onHoverNode}
          onLeaveNode={onLeaveNode}
          onHoverEdge={onHoverEdge}
          onLeaveEdge={onLeaveEdge}
          onSelectNode={onSelectNode}
          onClose={onClose}
        />
      )}

      {viewMode !== "waves" && viewMode !== "http" && (
        <GraphOverlayLegendFooter embedded={embedded} viewMode={viewMode} />
      )}
    </motion.div>
  );
}

export function GraphOverlay({
  open,
  graph,
  sheets,
  focusedSheetId,
  entities,
  docs,
  lens,
  onLensChange,
  onClose,
  onSelectNode,
  onOpenEntity,
  embedded = false,
}: GraphOverlayProps) {
  const hasWavesData = Boolean(entities && entities.length > 0);
  const [viewMode, setViewMode] = React.useState<GraphViewMode>("horizon");
  const [hoveredNodeId, setHoveredNodeId] = React.useState<string | null>(null);
  const [hoveredEdgeId, setHoveredEdgeId] = React.useState<string | null>(null);
  const [zoom, setZoom] = React.useState<number>(1);
  const canvasScrollRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => {
    setZoom(1);
  }, [viewMode]);
  useGraphOverlayShortcuts(open, embedded, hasWavesData, onClose, setViewMode);

  const { effectiveLens, scene, nodeMap, hoveredEdge, connectedSet } =
    useGraphOverlayScene(
      graph,
      sheets,
      focusedSheetId,
      lens,
      viewMode,
      hoveredNodeId,
      hoveredEdgeId,
    );

  const handleFitZoom = React.useCallback(() => {
    const el = canvasScrollRef.current;
    if (!el || scene.width <= 0 || scene.height <= 0) {
      setZoom(1);
      return;
    }
    const availW = Math.max(320, el.clientWidth - 32);
    const availH = Math.max(240, el.clientHeight - 32);
    setZoom(clampZoom(Math.min(availW / scene.width, availH / scene.height, 1)));
  }, [scene.width, scene.height]);

  const handleOpenWaveEntity = (code: string) => {
    if (onOpenEntity) {
      onOpenEntity(code);
      onClose();
      return;
    }
    const node =
      graph.nodesById.get(`task:${code.toUpperCase()}`) ??
      graph.nodesById.get(`task:${code}`);
    if (node) {
      onSelectNode(node, { shiftKey: false });
      onClose();
    }
  };

  const panelContent = (
    <GraphOverlayPanel
      embedded={embedded}
      hasWavesData={hasWavesData}
      viewMode={viewMode}
      effectiveLens={effectiveLens}
      zoom={zoom}
      scene={scene}
      nodeMap={nodeMap}
      entities={entities}
      docs={docs}
      canvasScrollRef={canvasScrollRef}
      hoveredNodeId={hoveredNodeId}
      hoveredEdgeId={hoveredEdgeId}
      hoveredEdge={hoveredEdge}
      connectedSet={connectedSet}
      onViewModeChange={setViewMode}
      onLensChange={onLensChange}
      onZoomOut={() => setZoom((z) => clampZoom(z - ZOOM_STEP))}
      onZoomIn={() => setZoom((z) => clampZoom(z + ZOOM_STEP))}
      onResetOrFit={() => (zoom === 1 ? handleFitZoom() : setZoom(1))}
      onFit={handleFitZoom}
      onHoverNode={setHoveredNodeId}
      onLeaveNode={(id) => setHoveredNodeId((cur) => (cur === id ? null : cur))}
      onHoverEdge={setHoveredEdgeId}
      onLeaveEdge={(id) => setHoveredEdgeId((cur) => (cur === id ? null : cur))}
      onSelectNode={onSelectNode}
      onOpenWaveEntity={handleOpenWaveEntity}
      onClose={onClose}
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
