import { FilterX, Focus, Network } from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import {
  buildGraphBezier,
  computeParallelEdgeOffsets,
  EDGE_TONE_COLORS,
  type EdgeToneKey,
  edgeToneColor,
  edgeToneKey,
  NODE_CARD_HALF_W,
} from "@/features/desk/graph-geometry";
import { GraphNodeCard } from "@/features/desk/graph-node-card";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { GraphLayoutScene, GraphNode, LayoutEdge, LayoutNode } from "@/lib/reality-graph";

export { buildGraphBezier } from "@/features/desk/graph-geometry";

const PAN_THRESHOLD_PX = 4;
const EDGE_TONE_ENTRIES = Object.entries(EDGE_TONE_COLORS) as Array<[EdgeToneKey, string]>;

function GraphArrowDefs() {
  return (
    <defs>
      {EDGE_TONE_ENTRIES.map(([key, color]) => (
        <marker
          key={key}
          id={`graph-arrow-${key}`}
          viewBox="0 0 10 10"
          refX="8.5"
          refY="5"
          markerWidth="6"
          markerHeight="6"
          orient="auto-start-reverse"
          markerUnits="strokeWidth"
        >
          <path d="M 1 1.5 L 9 5 L 1 8.5 z" fill={color} />
        </marker>
      ))}
    </defs>
  );
}

function GraphEdgeItem({
  edge, fromNode, toNode, colCount, sceneWidth, curveOffset, hoveredNodeId, hoveredEdgeId,
  highlightedEdgeIds, isRouteHighlight, onHoverEdge, onLeaveEdge,
}: {
  edge: LayoutEdge; fromNode: LayoutNode; toNode: LayoutNode; colCount: number; sceneWidth: number;
  curveOffset: number; hoveredNodeId: string | null; hoveredEdgeId: string | null;
  highlightedEdgeIds?: ReadonlySet<string> | null; isRouteHighlight?: boolean;
  onHoverEdge: (id: string) => void; onLeaveEdge: (id: string) => void;
}) {
  const isEdgeHovered = hoveredEdgeId === edge.id;
  const isIncident =
    isEdgeHovered || (hoveredNodeId !== null && (edge.from === hoveredNodeId || edge.to === hoveredNodeId));
  const isQueryHit = Boolean(
    highlightedEdgeIds &&
      (highlightedEdgeIds.has(edge.id) || (edge.edge && highlightedEdgeIds.has(edge.edge.id))),
  );
  const isActive = isIncident || isQueryHit;
  if (edge.idleVisible === false && !isActive) return null;
  const dimmed = Boolean((hoveredNodeId || hoveredEdgeId || highlightedEdgeIds) && !isActive);
  const { d } = buildGraphBezier(fromNode.x, fromNode.y, toNode.x, toNode.y, {
    colIdx: fromNode.column,
    colCount,
    sceneWidth,
    curveOffset,
    cardHalfW: NODE_CARD_HALF_W,
  });
  const isRoute = Boolean(isRouteHighlight && isQueryHit);
  const toneKey = edgeToneKey(edge, isRoute);
  const stroke = edgeToneColor(edge, isRoute);
  const dashed = !edge.isSpine && edge.tier !== "conflict" && edge.tier !== "verified";

  return (
    <g>
      {(isActive || edge.isSpine) && !dimmed && (
        <path
          d={d} fill="none" stroke={stroke}
          strokeWidth={isQueryHit ? 6.5 : edge.isSpine ? 6 : 5}
          strokeOpacity={isActive ? 0.2 : 0.1} strokeLinecap="round" className="pointer-events-none"
        />
      )}
      <path
        d={d} fill="none" stroke={stroke}
        strokeWidth={isQueryHit ? 2.4 : isIncident ? 2.2 : edge.isSpine ? 2.0 : edge.tier === "conflict" ? 1.7 : 1.25}
        strokeOpacity={dimmed ? 0.08 : isActive ? 0.94 : edge.isSpine ? 0.78 : edge.tier === "conflict" ? 0.72 : 0.34}
        strokeDasharray={!isActive && dashed ? "5 4" : undefined} strokeLinecap="round"
        markerEnd={`url(#graph-arrow-${toneKey})`}
        className="pointer-events-none transition-[stroke-opacity,stroke-width] duration-150"
      />
      <path
        d={d} fill="none" stroke="transparent" strokeWidth={14}
        className="pointer-events-auto cursor-pointer"
        onMouseEnter={() => onHoverEdge(edge.id)} onMouseLeave={() => onLeaveEdge(edge.id)}
      />
    </g>
  );
}

function GraphEdgeHoverCapsule({
  hoveredEdge, nodeMap, scene, edgeOffsets,
}: {
  hoveredEdge: LayoutEdge | null; nodeMap: Map<string, LayoutNode>;
  scene: GraphLayoutScene; edgeOffsets: ReadonlyMap<string, number>;
}) {
  const hoveredEdgeMid = React.useMemo(() => {
    if (!hoveredEdge) return null;
    const a = nodeMap.get(hoveredEdge.from);
    const b = nodeMap.get(hoveredEdge.to);
    if (!a || !b) return null;
    const { midX, midY } = buildGraphBezier(a.x, a.y, b.x, b.y, {
      colIdx: a.column,
      colCount: scene.columns.length,
      sceneWidth: scene.width,
      curveOffset: edgeOffsets.get(hoveredEdge.id) ?? 0,
      cardHalfW: NODE_CARD_HALF_W,
    });
    return { midX, midY, fromNode: a.node, toNode: b.node, edge: hoveredEdge };
  }, [hoveredEdge, nodeMap, scene.columns.length, scene.width, edgeOffsets]);

  if (!hoveredEdgeMid) return null;
  return (
    <div
      style={{
        left: `${(hoveredEdgeMid.midX / scene.width) * 100}%`,
        top: `${(hoveredEdgeMid.midY / scene.height) * 100}%`,
        transform: "translate(-50%, -50%)",
      }}
      className="desk-glass-island pointer-events-none absolute z-30 max-w-[280px] rounded-xl px-2.5 py-1.5 text-center shadow-lg"
    >
      <div className="font-mono text-[10.5px] font-semibold text-foreground">
        {hoveredEdgeMid.fromNode.badge} {hoveredEdgeMid.edge.forwardLabel} → {hoveredEdgeMid.toNode.badge}
      </div>
      <div className="font-mono text-[9.5px] text-muted-foreground">← {hoveredEdgeMid.edge.reverseLabel}</div>
    </div>
  );
}

function GraphCanvasEmptyState({
  workingSetNoSeeds, hasSourceNodes, onDisableWorkingSet, onResetFilters,
}: {
  workingSetNoSeeds?: boolean; hasSourceNodes?: boolean;
  onDisableWorkingSet?: () => void; onResetFilters?: () => void;
}) {
  const t = useT();
  if (workingSetNoSeeds) {
    return (
      <EmptyState
        data-graph-working-set-empty="true"
        icon={<Focus className="size-5 text-warning-fg" />}
        title={t("graph.workingSetNoSeedsTitle")}
        description={t("graph.workingSetNoSeedsDesc")}
        action={onDisableWorkingSet ? (
          <Button variant="outline" size="xs" data-graph-working-set-show-all="true" onClick={onDisableWorkingSet}>
            {t("graph.workingSetShowFull")}
          </Button>
        ) : undefined}
        className="m-auto max-w-md border-warning-border/70 bg-surface/92"
      />
    );
  }
  if (hasSourceNodes) {
    return (
      <EmptyState
        data-graph-empty="true" data-graph-empty-reason="filtered"
        icon={<FilterX className="size-5" />}
        title={t("graph.emptyFilterTitle")}
        description={t("graph.emptyFilterDesc")}
        action={onResetFilters ? (
          <Button variant="outline" size="xs" data-graph-reset-filters="true" onClick={onResetFilters}>
            {t("graph.resetFilters")}
          </Button>
        ) : undefined}
        className="m-auto max-w-md bg-surface/92"
      />
    );
  }
  return (
    <EmptyState
      data-graph-empty="true" data-graph-empty-reason="no_data"
      icon={<Network className="size-5" />}
      title={t("graph.emptyGraphTitle")}
      description={t("graph.emptyGraphDesc")}
      className="m-auto max-w-md bg-surface/92"
    />
  );
}

function useCanvasPanAndZoom(
  scrollRef: React.RefObject<HTMLDivElement | null>,
  enabled: boolean,
  onWheelZoom?: (deltaY: number) => void,
) {
  const [isPanning, setIsPanning] = React.useState(false);
  const panStateRef = React.useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    startScrollLeft: number;
    startScrollTop: number;
    active: boolean;
  } | null>(null);

  React.useEffect(() => {
    const el = scrollRef.current;
    if (!el || !onWheelZoom) return;
    const onWheel = (event: WheelEvent) => {
      if (!event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      onWheelZoom(event.deltaY);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [scrollRef, onWheelZoom]);

  const onPointerDown = React.useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    if (!enabled || e.button !== 0) return;
    const target = e.target as HTMLElement | null;
    if (target?.closest("button, input, a, [data-graph-node], [data-graph-floating-hud], [data-graph-legend-panel]")) {
      return;
    }
    const el = scrollRef.current;
    if (!el) return;
    panStateRef.current = {
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      startScrollLeft: el.scrollLeft,
      startScrollTop: el.scrollTop,
      active: false,
    };
  }, [enabled, scrollRef]);

  const onPointerMove = React.useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    const pan = panStateRef.current;
    const el = scrollRef.current;
    if (!pan || !el || pan.pointerId !== e.pointerId) return;
    const dx = e.clientX - pan.startX;
    const dy = e.clientY - pan.startY;
    if (!pan.active) {
      if (Math.hypot(dx, dy) < PAN_THRESHOLD_PX) return;
      pan.active = true;
      setIsPanning(true);
      if (typeof el.setPointerCapture === "function") {
        try { el.setPointerCapture(e.pointerId); } catch { /* ignore in synthetic environments */ }
      }
    }
    el.scrollLeft = pan.startScrollLeft - dx;
    el.scrollTop = pan.startScrollTop - dy;
  }, [scrollRef]);

  const stopPan = React.useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    const pan = panStateRef.current;
    if (!pan || pan.pointerId !== e.pointerId) return;
    const el = scrollRef.current;
    if (pan.active && el && typeof el.releasePointerCapture === "function") {
      try { el.releasePointerCapture(e.pointerId); } catch { /* ignore */ }
    }
    panStateRef.current = null;
    setIsPanning(false);
  }, [scrollRef]);

  return { isPanning, onPointerDown, onPointerMove, onPointerUp: stopPan, onPointerCancel: stopPan };
}

export interface GraphOverlayCanvasProps {
  scene: GraphLayoutScene;
  nodeMap: Map<string, LayoutNode>;
  zoom: number;
  embedded: boolean;
  canvasScrollRef: React.RefObject<HTMLDivElement | null>;
  hoveredNodeId: string | null;
  hoveredEdgeId: string | null;
  hoveredEdge: LayoutEdge | null;
  selectedNodeId?: string | null;
  connectedSet: Set<string> | null;
  searchMatchedNodeIds?: ReadonlySet<string> | null;
  reachDistances?: ReadonlyMap<string, number> | null;
  highlightedEdgeIds?: ReadonlySet<string> | null;
  routeBadgeByNodeId?: ReadonlyMap<string, string> | null;
  routeMode?: boolean;
  workingSetNoSeeds?: boolean;
  hasSourceNodes?: boolean;
  floatingHud?: React.ReactNode;
  onWheelZoom?: (deltaY: number) => void;
  onDisableWorkingSet?: () => void;
  onResetFilters?: () => void;
  onHoverNode: (id: string) => void;
  onLeaveNode: (id: string) => void;
  onHoverEdge: (id: string) => void;
  onLeaveEdge: (id: string) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onInspectNode?: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenNode?: (node: GraphNode) => void;
  onClose: () => void;
}

function GraphSceneViewport(props: GraphOverlayCanvasProps) {
  const { scene, nodeMap, zoom, hoveredNodeId, hoveredEdgeId, hoveredEdge, connectedSet } = props;
  const scaledWidth = Math.round(scene.width * zoom);
  const scaledHeight = Math.round(scene.height * zoom);
  const isRouteHighlight = Boolean(props.routeBadgeByNodeId && props.routeBadgeByNodeId.size > 0);
  const edgeOffsets = React.useMemo(() => computeParallelEdgeOffsets(scene.edges), [scene.edges]);

  return (
    <div
      className={cn("relative shrink-0 mx-auto", scaledHeight <= 660 && "my-auto")}
      style={{
        width: `${scaledWidth}px`, minWidth: `${scaledWidth}px`,
        height: `${scaledHeight}px`, minHeight: `${scaledHeight}px`,
      }}
    >
      <div
        className="relative origin-top-left"
        style={{ width: `${scene.width}px`, height: `${scene.height}px`, transform: zoom === 1 ? undefined : `scale(${zoom})` }}
      >
        {scene.columns.map((col) => (
          <div
            key={col.label}
            style={{ left: `${(col.x / scene.width) * 100}%`, top: "10px", transform: "translateX(-50%)" }}
            className="pointer-events-none absolute z-10 inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-border-subtle/80 bg-surface/85 px-2.5 py-0.5 font-mono text-[10px] font-semibold uppercase tracking-wider text-muted-foreground backdrop-blur-xs"
          >
            <span>{col.label}</span>
            <span className="text-foreground/70">{col.count}</span>
          </div>
        ))}
        <svg width={scene.width} height={scene.height} viewBox={`0 0 ${scene.width} ${scene.height}`} preserveAspectRatio="none" className="absolute inset-0 block">
          <GraphArrowDefs />
          {scene.edges.map((edge) => {
            const fromNode = nodeMap.get(edge.from);
            const toNode = nodeMap.get(edge.to);
            if (!fromNode || !toNode) return null;
            return (
              <GraphEdgeItem
                key={edge.id} edge={edge} fromNode={fromNode} toNode={toNode}
                colCount={scene.columns.length} sceneWidth={scene.width}
                curveOffset={edgeOffsets.get(edge.id) ?? 0}
                hoveredNodeId={hoveredNodeId} hoveredEdgeId={hoveredEdgeId}
                highlightedEdgeIds={props.highlightedEdgeIds} isRouteHighlight={isRouteHighlight}
                onHoverEdge={props.onHoverEdge} onLeaveEdge={props.onLeaveEdge}
              />
            );
          })}
        </svg>
        <GraphEdgeHoverCapsule hoveredEdge={hoveredEdge} nodeMap={nodeMap} scene={scene} edgeOffsets={edgeOffsets} />
        {scene.nodes.map((ln, idx) => (
          <GraphNodeCard
            key={ln.node.id} ln={ln} idx={idx} sceneWidth={scene.width} sceneHeight={scene.height}
            dimmed={Boolean(connectedSet && !connectedSet.has(ln.node.id))}
            active={hoveredNodeId === ln.node.id || hoveredEdge?.from === ln.node.id || hoveredEdge?.to === ln.node.id}
            selected={props.selectedNodeId === ln.node.id}
            searchMatched={Boolean(props.searchMatchedNodeIds?.has(ln.node.id))}
            reachDistance={props.reachDistances?.get(ln.node.id)}
            routeBadge={props.routeBadgeByNodeId?.get(ln.node.id)}
            routeMode={props.routeMode} onHoverNode={props.onHoverNode} onLeaveNode={props.onLeaveNode}
            onSelectNode={props.onSelectNode} onInspectNode={props.onInspectNode}
            onOpenNode={props.onOpenNode} onClose={props.onClose}
          />
        ))}
      </div>
    </div>
  );
}

export function GraphOverlayCanvas(props: GraphOverlayCanvasProps) {
  const { canvasScrollRef, scene, workingSetNoSeeds = false, hasSourceNodes = true } = props;
  const isEmpty = workingSetNoSeeds || scene.nodes.length === 0;
  const pan = useCanvasPanAndZoom(canvasScrollRef, !isEmpty, props.onWheelZoom);

  return (
    <div
      data-graph-canvas="true"
      onClick={(e) => e.stopPropagation()}
      className="relative min-h-0 min-w-0 flex-1 overflow-hidden flex rounded-2xl border border-border bg-surface/95 bg-dot-grid coss-panel"
    >
      <div
        ref={canvasScrollRef}
        data-graph-canvas-scroll="true"
        data-panning={pan.isPanning ? "true" : undefined}
        onPointerDown={pan.onPointerDown}
        onPointerMove={pan.onPointerMove}
        onPointerUp={pan.onPointerUp}
        onPointerCancel={pan.onPointerCancel}
        className={cn(
          "relative min-h-0 flex-1 overflow-auto flex p-2 sm:p-4",
          !isEmpty && (pan.isPanning ? "cursor-grabbing select-none" : "cursor-grab"),
        )}
      >
        {isEmpty ? (
          <GraphCanvasEmptyState
            workingSetNoSeeds={workingSetNoSeeds}
            hasSourceNodes={hasSourceNodes}
            onDisableWorkingSet={props.onDisableWorkingSet}
            onResetFilters={props.onResetFilters}
          />
        ) : (
          <GraphSceneViewport {...props} />
        )}
      </div>
      {props.floatingHud}
    </div>
  );
}
