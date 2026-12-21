import { FilterX, Focus, Network } from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { buildGraphBezier, edgeToneColor } from "@/features/desk/graph-geometry";
import { GraphNodeCard } from "@/features/desk/graph-node-card";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { GraphLayoutScene, GraphNode, LayoutEdge, LayoutNode } from "@/lib/reality-graph";

export { buildGraphBezier } from "@/features/desk/graph-geometry";

function GraphEdgeItem({
  edge, fromNode, toNode, colCount, sceneWidth, hoveredNodeId, hoveredEdgeId,
  highlightedEdgeIds, isRouteHighlight, onHoverEdge, onLeaveEdge,
}: {
  edge: LayoutEdge; fromNode: LayoutNode; toNode: LayoutNode; colCount: number; sceneWidth: number;
  hoveredNodeId: string | null; hoveredEdgeId: string | null;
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
    colIdx: fromNode.column, colCount, sceneWidth,
  });
  const stroke = edgeToneColor(edge, Boolean(isRouteHighlight && isQueryHit));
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
  hoveredEdge, nodeMap, scene,
}: {
  hoveredEdge: LayoutEdge | null; nodeMap: Map<string, LayoutNode>; scene: GraphLayoutScene;
}) {
  const hoveredEdgeMid = React.useMemo(() => {
    if (!hoveredEdge) return null;
    const a = nodeMap.get(hoveredEdge.from);
    const b = nodeMap.get(hoveredEdge.to);
    if (!a || !b) return null;
    const { midX, midY } = buildGraphBezier(a.x, a.y, b.x, b.y, {
      colIdx: a.column, colCount: scene.columns.length, sceneWidth: scene.width,
    });
    return { midX, midY, fromNode: a.node, toNode: b.node, edge: hoveredEdge };
  }, [hoveredEdge, nodeMap, scene.columns.length, scene.width]);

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

export interface GraphOverlayCanvasProps {
  scene: GraphLayoutScene;
  nodeMap: Map<string, LayoutNode>;
  zoom: number;
  embedded: boolean;
  canvasScrollRef: React.RefObject<HTMLDivElement | null>;
  hoveredNodeId: string | null;
  hoveredEdgeId: string | null;
  hoveredEdge: LayoutEdge | null;
  connectedSet: Set<string> | null;
  reachDistances?: ReadonlyMap<string, number> | null;
  highlightedEdgeIds?: ReadonlySet<string> | null;
  routeBadgeByNodeId?: ReadonlyMap<string, string> | null;
  routeMode?: boolean;
  workingSetNoSeeds?: boolean;
  hasSourceNodes?: boolean;
  onDisableWorkingSet?: () => void;
  onResetFilters?: () => void;
  onHoverNode: (id: string) => void;
  onLeaveNode: (id: string) => void;
  onHoverEdge: (id: string) => void;
  onLeaveEdge: (id: string) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onClose: () => void;
}

function GraphSceneViewport(props: GraphOverlayCanvasProps) {
  const { scene, nodeMap, zoom, hoveredNodeId, hoveredEdgeId, hoveredEdge, connectedSet } = props;
  const scaledWidth = Math.round(scene.width * zoom);
  const scaledHeight = Math.round(scene.height * zoom);
  const isRouteHighlight = Boolean(props.routeBadgeByNodeId && props.routeBadgeByNodeId.size > 0);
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
          {scene.edges.map((edge) => {
            const fromNode = nodeMap.get(edge.from);
            const toNode = nodeMap.get(edge.to);
            if (!fromNode || !toNode) return null;
            return (
              <GraphEdgeItem
                key={edge.id} edge={edge} fromNode={fromNode} toNode={toNode}
                colCount={scene.columns.length} sceneWidth={scene.width}
                hoveredNodeId={hoveredNodeId} hoveredEdgeId={hoveredEdgeId}
                highlightedEdgeIds={props.highlightedEdgeIds} isRouteHighlight={isRouteHighlight}
                onHoverEdge={props.onHoverEdge} onLeaveEdge={props.onLeaveEdge}
              />
            );
          })}
        </svg>
        <GraphEdgeHoverCapsule hoveredEdge={hoveredEdge} nodeMap={nodeMap} scene={scene} />
        {scene.nodes.map((ln, idx) => (
          <GraphNodeCard
            key={ln.node.id} ln={ln} idx={idx} sceneWidth={scene.width} sceneHeight={scene.height}
            dimmed={Boolean(connectedSet && !connectedSet.has(ln.node.id))}
            active={hoveredNodeId === ln.node.id || hoveredEdge?.from === ln.node.id || hoveredEdge?.to === ln.node.id}
            reachDistance={props.reachDistances?.get(ln.node.id)}
            routeBadge={props.routeBadgeByNodeId?.get(ln.node.id)}
            routeMode={props.routeMode} onHoverNode={props.onHoverNode} onLeaveNode={props.onLeaveNode}
            onSelectNode={props.onSelectNode} onClose={props.onClose}
          />
        ))}
      </div>
    </div>
  );
}

export function GraphOverlayCanvas(props: GraphOverlayCanvasProps) {
  const { embedded, canvasScrollRef, scene, workingSetNoSeeds = false, hasSourceNodes = true } = props;
  const isEmpty = workingSetNoSeeds || scene.nodes.length === 0;
  return (
    <div
      ref={canvasScrollRef}
      data-graph-canvas="true"
      onClick={(e) => e.stopPropagation()}
      className={cn(
        "relative min-h-0 flex-1 overflow-auto flex p-2 sm:p-4",
        "rounded-2xl border border-border bg-surface/95 bg-dot-grid coss-panel",
        embedded ? "mx-1 my-1" : "mx-3 my-2",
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
  );
}
