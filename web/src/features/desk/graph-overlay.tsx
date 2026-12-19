import * as React from "react";
import { AnimatePresence, motion } from "motion/react";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { CausalWavesGraph } from "@/features/desk/causal-waves-graph";
import { HTTPRegistryPanel } from "@/features/desk/http-registry";
import { GraphOverlayCanvas } from "@/features/desk/graph-overlay-canvas";
import {
  GraphAdrCoverageStrip,
  GraphOverlayHeader,
  GraphOverlayLegendFooter,
  type AdrCoverageGapItem,
  type AdrCoverageSummary,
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
  type GraphEdge,
  type GraphLens,
  type GraphNode,
  type RealityGraph,
} from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

export { buildGraphBezier } from "@/features/desk/graph-overlay-canvas";
export type { AdrCoverageGapItem, AdrCoverageSummary } from "@/features/desk/graph-overlay-controls";

const ZOOM_MIN = 0.5;
const ZOOM_MAX = 1.25;
const ZOOM_STEP = 0.1;

function clampZoom(v: number): number {
  return Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, Math.round(v * 100) / 100));
}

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
  const c4Nodes = Array.from(graph.nodesById.values())
    .filter((n) => n.kind === "c4_component")
    .sort((a, b) => a.id.localeCompare(b.id));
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
    id: `orphan:${c4Id}`,
    kind: "orphan_c4",
    nodeId: c4Id,
    nodeLabel: shortNodeLabel(graph, c4Id),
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
      nodeId: edge.from,
      nodeLabel: shortNodeLabel(graph, edge.from),
      targetNodeId: edge.to,
      targetLabel: shortNodeLabel(graph, edge.to),
      edgeId: edge.id,
    });
  }
  for (const f of graph.adrMediation?.findings ?? []) {
    if (f.kind === "spec_orphan" || seenPairs.has(`${f.from}->${f.to}`)) continue;
    if (graph.nodesById.has(f.from)) gapNodeSet.add(f.from);
    if (graph.nodesById.has(f.to)) gapNodeSet.add(f.to);
    gaps.push({
      id: `finding:${f.kind}:${f.from}:${f.to}`,
      kind: f.kind,
      nodeId: f.from,
      nodeLabel: shortNodeLabel(graph, f.from),
      targetNodeId: f.to,
      targetLabel: shortNodeLabel(graph, f.to),
    });
  }

  const m = graph.adrMediation;
  const unmediatedEdges = m?.unmediatedEdges ?? bypassEdges.length;
  const c4ProposedOnly = proposedOnlyC4Ids.length;
  return {
    c4Total: c4Nodes.length,
    c4Governed,
    c4ProposedOnly,
    c4Covered: c4Governed + c4ProposedOnly,
    orphanC4Ids,
    proposedOnlyC4Ids,
    specsTotal: m?.specsTotal ?? specsCount,
    specsGoverned: m?.specsGoverned ?? governedSpecs.size,
    c4LinksTotal: m?.c4LinksTotal ?? 0,
    c4LinksMediated: m?.c4LinksMediated ?? 0,
    unmediatedEdges,
    unmediatedEdgeIds: bypassEdges.map((e) => e.id),
    gapNodeIds: Array.from(gapNodeSet),
    gaps,
    gapsCount: orphanC4Ids.length + unmediatedEdges,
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
      if (next) {
        const first = coverage.gaps[0] ?? null;
        setFocusedNodeId(first?.nodeId ?? null);
        setFocusedEdgeId(first?.edgeId ?? null);
        if (first && viewMode !== "layers") setViewMode("layers");
      } else {
        setFocusedNodeId(null);
        setFocusedEdgeId(null);
      }
      return next;
    });
  }, [coverage.gaps, viewMode, setViewMode]);

  const dismiss = React.useCallback(() => {
    setOpen(false);
    setFocusedNodeId(null);
    setFocusedEdgeId(null);
  }, []);

  const focusGap = React.useCallback(
    (gap: AdrCoverageGapItem) => {
      setFocusedNodeId(gap.nodeId);
      setFocusedEdgeId(gap.edgeId ?? null);
      if (viewMode === "waves" || viewMode === "http") setViewMode("layers");
    },
    [viewMode, setViewMode],
  );

  return { coverage, open, focusedNodeId, focusedEdgeId, toggle, dismiss, focusGap };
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
      if (t?.tagName === "INPUT" || t?.tagName === "TEXTAREA" || t?.isContentEditable || e.metaKey || e.ctrlKey || e.altKey) {
        return;
      }
      const key = normalizeShortcutKey(e);
      if (key === "v") {
        e.preventDefault();
        setViewMode((m) =>
          m === "horizon" ? (hasWavesData ? "waves" : "layers") : m === "waves" ? "layers" : m === "layers" ? "http" : "horizon",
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
  spotlight: AdrSpotlightState,
) {
  const focusedSheet =
    sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const baseAnchorId = React.useMemo(
    () => sheetToGraphNodeId(focusedSheet, graph),
    [focusedSheet, graph],
  );
  const anchorNodeId =
    spotlight.open && spotlight.focusedNodeId && graph.nodesById.has(spotlight.focusedNodeId)
      ? spotlight.focusedNodeId
      : baseAnchorId;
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
  const effectiveHoveredNodeId =
    hoveredNodeId ??
    (hoveredEdgeId ? null : spotlight.open && !spotlight.focusedEdgeId ? spotlight.focusedNodeId : null);
  const effectiveHoveredEdgeId =
    hoveredEdgeId ??
    (hoveredNodeId ? null : spotlight.open ? spotlight.focusedEdgeId : null);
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
    if (spotlight.open && spotlight.coverage.gapNodeIds.length > 0) {
      return new Set<string>(spotlight.coverage.gapNodeIds);
    }
    return null;
  }, [hoveredNodeId, hoveredEdge, scene.edges, spotlight.open, spotlight.coverage.gapNodeIds]);

  return {
    effectiveLens,
    scene,
    nodeMap,
    hoveredEdge,
    effectiveHoveredNodeId,
    effectiveHoveredEdgeId,
    connectedSet,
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
  /** Default click stacks/focuses on desk & closes; shiftKey keeps graph open while stacking! */
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntity?: (code: string) => void;
  /** When true, renders directly inside DeskOverlayStage (no duplicate fixed backdrop or G/Esc listener). */
  embedded?: boolean;
}

type GraphSceneState = ReturnType<typeof useGraphOverlayScene>;

interface GraphOverlayPanelProps {
  embedded: boolean;
  hasWavesData: boolean;
  viewMode: GraphViewMode;
  zoom: number;
  sceneState: GraphSceneState;
  adrSpotlight: AdrSpotlightState;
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

function GraphOverlayPanel(props: GraphOverlayPanelProps) {
  const { embedded, hasWavesData, viewMode, sceneState, adrSpotlight, onClose } = props;
  const { scene } = sceneState;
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
        effectiveLens={sceneState.effectiveLens}
        zoom={props.zoom}
        zoomMin={ZOOM_MIN}
        zoomMax={ZOOM_MAX}
        adrCoverage={adrSpotlight.coverage}
        adrSpotlightOpen={adrSpotlight.open}
        onToggleAdrSpotlight={adrSpotlight.toggle}
        onViewModeChange={props.onViewModeChange}
        onLensChange={props.onLensChange}
        onZoomOut={() => props.onZoomChange("out")}
        onZoomIn={() => props.onZoomChange("in")}
        onResetOrFit={() => props.onZoomChange("resetOrFit")}
        onFit={() => props.onZoomChange("fit")}
        onClose={onClose}
      />

      {adrSpotlight.open && viewMode !== "http" && (
        <GraphAdrCoverageStrip
          embedded={embedded}
          coverage={adrSpotlight.coverage}
          focusedGapNodeId={adrSpotlight.focusedNodeId}
          focusedGapEdgeId={adrSpotlight.focusedEdgeId}
          onFocusGap={adrSpotlight.focusGap}
          onDismiss={adrSpotlight.dismiss}
        />
      )}

      {viewMode === "http" ? (
        <HTTPRegistryPanel />
      ) : viewMode === "waves" && hasWavesData ? (
        <div
          onClick={(e) => e.stopPropagation()}
          className="relative min-h-0 flex-1 overflow-hidden p-1 sm:p-2"
        >
          <CausalWavesGraph
            entities={props.entities ?? []}
            docs={props.docs ?? []}
            onOpenEntity={props.onOpenWaveEntity}
          />
        </div>
      ) : (
        <GraphOverlayCanvas
          scene={scene}
          nodeMap={sceneState.nodeMap}
          zoom={props.zoom}
          embedded={embedded}
          canvasScrollRef={props.canvasScrollRef}
          hoveredNodeId={sceneState.effectiveHoveredNodeId}
          hoveredEdgeId={sceneState.effectiveHoveredEdgeId}
          hoveredEdge={sceneState.hoveredEdge}
          connectedSet={sceneState.connectedSet}
          onHoverNode={props.onHoverNode}
          onLeaveNode={(id) => props.onHoverNode((cur) => (cur === id ? null : cur))}
          onHoverEdge={props.onHoverEdge}
          onLeaveEdge={(id) => props.onHoverEdge((cur) => (cur === id ? null : cur))}
          onSelectNode={props.onSelectNode}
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

  const adrSpotlight = useAdrCoverageSpotlight(graph, viewMode, setViewMode);
  const sceneState = useGraphOverlayScene(
    graph,
    sheets,
    focusedSheetId,
    lens,
    viewMode,
    hoveredNodeId,
    hoveredEdgeId,
    adrSpotlight,
  );

  const handleZoomChange = React.useCallback(
    (action: "in" | "out" | "resetOrFit" | "fit") => {
      if (action === "in") return setZoom((z) => clampZoom(z + ZOOM_STEP));
      if (action === "out") return setZoom((z) => clampZoom(z - ZOOM_STEP));
      if (action === "resetOrFit" && zoom !== 1) return setZoom(1);
      const el = canvasScrollRef.current;
      const { width, height } = sceneState.scene;
      if (!el || width <= 0 || height <= 0) return setZoom(1);
      const availW = Math.max(320, el.clientWidth - 32);
      const availH = Math.max(240, el.clientHeight - 32);
      setZoom(clampZoom(Math.min(availW / width, availH / height, 1)));
    },
    [zoom, sceneState.scene],
  );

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
      zoom={zoom}
      sceneState={sceneState}
      adrSpotlight={adrSpotlight}
      entities={entities}
      docs={docs}
      canvasScrollRef={canvasScrollRef}
      onViewModeChange={setViewMode}
      onLensChange={onLensChange}
      onZoomChange={handleZoomChange}
      onHoverNode={setHoveredNodeId}
      onHoverEdge={setHoveredEdgeId}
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
