import * as React from "react";
import { motion } from "motion/react";
import {
  AlertTriangle,
  BookOpen,
  Box,
  Database,
  FileCode2,
  Layers,
  MessageSquare,
  Server,
} from "lucide-react";
import { cn } from "@/lib/cn";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { EASE, staggerDelay } from "@/lib/motion";
import type {
  GraphLayoutScene,
  GraphNode,
  LayoutEdge,
  LayoutNode,
} from "@/lib/reality-graph";

const CARD_HALF_W = 93;

function nodeToneColor(node: GraphNode): string {
  switch (node.tone) {
    case "c4": return "var(--c4-bar)";
    case "l1": return "var(--l1-bar)";
    case "l2": return "var(--l2-bar)";
    case "l3": return "var(--l3-bar)";
    case "l4":
    case "success": return "var(--success-fg)";
    case "danger": return "var(--danger-fg)";
    default: return "var(--foreground-secondary)";
  }
}

function edgeToneColor(edge: LayoutEdge, isRouteEdge?: boolean): string {
  if (isRouteEdge) return "var(--info-fg)";
  if (edge.tier === "conflict") return "var(--danger-fg)";
  if (edge.isSpine) return "var(--foreground)";
  if (edge.edge?.c4Status === "missing") return "var(--warning-fg)";
  if (edge.tier === "verified") return "var(--success-fg)";
  if (edge.edge?.kind === "c4_depends_on" || edge.edge?.kind === "touches_component") {
    return "var(--c4-bar)";
  }
  if (
    edge.edge?.kind === "governs_component" ||
    edge.edge?.kind === "governs_capability" ||
    edge.edge?.kind === "references_adr" ||
    edge.edge?.kind === "modifies_capability"
  ) {
    return "var(--l2-bar)";
  }
  return "var(--foreground-secondary)";
}

function nodeIcon(node: GraphNode) {
  if (node.tone === "danger" || node.kind === "claim") return AlertTriangle;
  if (node.kind === "c4_component") {
    const layer = node.meta?.c4Node?.layer;
    if (layer === "storage") return Database;
    if (layer === "core") return Server;
    return Box;
  }
  if (node.kind === "adr") return BookOpen;
  if (node.kind === "openspec" || node.kind === "plan") return Layers;
  if (node.kind === "diff") return FileCode2;
  return MessageSquare;
}

export function buildGraphBezier(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  opts?: { colIdx?: number; colCount?: number; sceneWidth?: number },
): { d: string; midX: number; midY: number } {
  const dx = x2 - x1;
  const dy = y2 - y1;
  if (Math.abs(dx) < 8) {
    const colIdx = opts?.colIdx;
    const colCount = opts?.colCount ?? 0;
    const sceneWidth = opts?.sceneWidth ?? 1320;
    const isLeftOuter = colIdx !== undefined ? colIdx === 0 : x1 < 240;
    const isRightOuter =
      colIdx !== undefined && colCount > 1 ? colIdx === colCount - 1 : x1 > sceneWidth - 240;

    if (isLeftOuter) {
      const sx = x1 - CARD_HALF_W;
      const bow = Math.min(Math.max(18, Math.min(34, sx - 6)), 18 + Math.abs(dy) * 0.06);
      const cx = sx - bow;
      return {
        d: `M ${sx.toFixed(1)} ${y1.toFixed(1)} C ${cx.toFixed(1)} ${y1.toFixed(1)}, ${cx.toFixed(1)} ${y2.toFixed(1)}, ${sx.toFixed(1)} ${y2.toFixed(1)}`,
        midX: sx - bow * 0.75,
        midY: (y1 + y2) / 2,
      };
    }
    if (isRightOuter) {
      const sx = x1 + CARD_HALF_W;
      const bow = Math.min(Math.max(18, Math.min(34, sceneWidth - sx - 6)), 18 + Math.abs(dy) * 0.06);
      const cx = sx + bow;
      return {
        d: `M ${sx.toFixed(1)} ${y1.toFixed(1)} C ${cx.toFixed(1)} ${y1.toFixed(1)}, ${cx.toFixed(1)} ${y2.toFixed(1)}, ${sx.toFixed(1)} ${y2.toFixed(1)}`,
        midX: sx + bow * 0.75,
        midY: (y1 + y2) / 2,
      };
    }
    const sx = x1 + CARD_HALF_W;
    const bow = Math.min(46, 22 + Math.abs(dy) * 0.06);
    const cx = sx + bow;
    return {
      d: `M ${sx.toFixed(1)} ${y1.toFixed(1)} C ${cx.toFixed(1)} ${y1.toFixed(1)}, ${cx.toFixed(1)} ${y2.toFixed(1)}, ${sx.toFixed(1)} ${y2.toFixed(1)}`,
      midX: sx + bow * 0.75,
      midY: (y1 + y2) / 2,
    };
  }

  const dir = dx >= 0 ? 1 : -1;
  const rawSx = x1 + dir * CARD_HALF_W;
  const rawEx = x2 - dir * CARD_HALF_W;
  const hasGutter = (rawEx - rawSx) * dir > 4;
  const sx = hasGutter ? rawSx : x1;
  const ex = hasGutter ? rawEx : x2;
  const c = Math.max(28, Math.min(Math.abs(ex - sx) * 0.48, 120));
  const cx1 = sx + dir * c;
  const cx2 = ex - dir * c;
  return {
    d: `M ${sx.toFixed(1)} ${y1.toFixed(1)} C ${cx1.toFixed(1)} ${y1.toFixed(1)}, ${cx2.toFixed(1)} ${y2.toFixed(1)}, ${ex.toFixed(1)} ${y2.toFixed(1)}`,
    midX: (sx + ex) / 2,
    midY: (y1 + y2) / 2,
  };
}

function GraphEdgeItem({
  edge,
  fromNode,
  toNode,
  colCount,
  sceneWidth,
  hoveredNodeId,
  hoveredEdgeId,
  highlightedEdgeIds,
  isRouteHighlight,
  onHoverEdge,
  onLeaveEdge,
}: {
  edge: LayoutEdge;
  fromNode: LayoutNode;
  toNode: LayoutNode;
  colCount: number;
  sceneWidth: number;
  hoveredNodeId: string | null;
  hoveredEdgeId: string | null;
  highlightedEdgeIds?: ReadonlySet<string> | null;
  isRouteHighlight?: boolean;
  onHoverEdge: (id: string) => void;
  onLeaveEdge: (id: string) => void;
}) {
  const isEdgeHovered = hoveredEdgeId === edge.id;
  const isIncident =
    isEdgeHovered ||
    (hoveredNodeId !== null && (edge.from === hoveredNodeId || edge.to === hoveredNodeId));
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
  });
  const stroke = edgeToneColor(edge, Boolean(isRouteHighlight && isQueryHit));
  const dashed = !edge.isSpine && edge.tier !== "conflict" && edge.tier !== "verified";

  return (
    <g>
      {(isActive || edge.isSpine) && !dimmed && (
        <path
          d={d}
          fill="none"
          stroke={stroke}
          strokeWidth={isQueryHit ? 6.5 : edge.isSpine ? 6 : 5}
          strokeOpacity={isActive ? 0.2 : 0.1}
          strokeLinecap="round"
          className="pointer-events-none"
        />
      )}
      <path
        d={d}
        fill="none"
        stroke={stroke}
        strokeWidth={
          isQueryHit ? 2.4 : isIncident ? 2.2 : edge.isSpine ? 2.0 : edge.tier === "conflict" ? 1.7 : 1.25
        }
        strokeOpacity={
          dimmed
            ? 0.08
            : isActive
              ? 0.94
              : edge.isSpine
                ? 0.78
                : edge.tier === "conflict"
                  ? 0.72
                  : 0.34
        }
        strokeDasharray={!isActive && dashed ? "5 4" : undefined}
        strokeLinecap="round"
        className="pointer-events-none transition-[stroke-opacity,stroke-width] duration-150"
      />
      <path
        d={d}
        fill="none"
        stroke="transparent"
        strokeWidth={14}
        className="pointer-events-auto cursor-pointer"
        onMouseEnter={() => onHoverEdge(edge.id)}
        onMouseLeave={() => onLeaveEdge(edge.id)}
      />
    </g>
  );
}

interface GraphNodeCardProps {
  ln: LayoutNode;
  idx: number;
  sceneWidth: number;
  sceneHeight: number;
  dimmed: boolean;
  active: boolean;
  reachDistance?: number;
  routeBadge?: string;
  routeMode?: boolean;
  onHoverNode: (id: string) => void;
  onLeaveNode: (id: string) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onClose: () => void;
}

function GraphNodeBadgeSlot({
  routeBadge,
  reachDistance,
  isFocused,
}: {
  routeBadge?: string;
  reachDistance?: number;
  isFocused?: boolean;
}) {
  if (routeBadge) {
    return (
      <span className="shrink-0 rounded-md border border-info-border bg-info-bg px-1.5 py-0 font-mono text-[9px] font-semibold text-info-fg">
        {routeBadge}
      </span>
    );
  }
  if (reachDistance !== undefined) {
    return (
      <span className="shrink-0 rounded-md border border-c4-border bg-c4-bg/70 px-1.5 py-0 font-mono text-[9px] font-semibold text-c4-fg">
        {reachDistance === 0 ? "0" : `+${reachDistance}`}
      </span>
    );
  }
  if (isFocused) {
    return (
      <span className="shrink-0 rounded-md border border-info-border bg-info-bg px-1.5 py-0 font-mono text-[9px] font-medium text-info-fg">
        фокус
      </span>
    );
  }
  return null;
}

function GraphNodeCard({
  ln,
  idx,
  sceneWidth,
  sceneHeight,
  dimmed,
  active,
  reachDistance,
  routeBadge,
  routeMode,
  onHoverNode,
  onLeaveNode,
  onSelectNode,
  onClose,
}: GraphNodeCardProps) {
  const n = ln.node;
  const Icon = nodeIcon(n);
  const isC4 = n.kind === "c4_component";
  const isDanger = n.tone === "danger";
  const levelDot = n.level ? LEVEL_COLOR[n.level].dot : null;
  const iconToneClass = isC4
    ? "text-c4-fg"
    : isDanger
      ? "text-danger-fg"
      : n.tone === "l1"
        ? "text-l1-fg"
        : n.tone === "l2"
          ? "text-l2-fg"
          : "text-muted-foreground";

  return (
    <div
      style={{
        left: `${(ln.x / sceneWidth) * 100}%`,
        top: `${(ln.y / sceneHeight) * 100}%`,
        transform: "translate(-50%, -50%)",
      }}
      className={cn("absolute", active || ln.isFocused || routeBadge ? "z-20" : "z-10")}
    >
      <motion.button
        type="button"
        data-graph-node={n.id}
        data-reach-hop={reachDistance !== undefined ? String(reachDistance) : undefined}
        data-route-step={routeBadge}
        initial={{ opacity: 0, scale: 0.92 }}
        animate={{ opacity: dimmed ? 0.22 : 1, scale: 1 }}
        whileHover={{ scale: 1.035, transition: { duration: 0.12, ease: EASE.silk } }}
        whileTap={{ scale: 0.97, transition: { duration: 0.08 } }}
        transition={{ duration: 0.2, delay: staggerDelay(idx, 0.012, 12), ease: EASE.silk }}
        onMouseEnter={() => onHoverNode(n.id)}
        onMouseLeave={() => onLeaveNode(n.id)}
        onClick={(e) => {
          e.stopPropagation();
          onSelectNode(n, { shiftKey: e.shiftKey });
          if (!e.shiftKey && !routeMode) onClose();
        }}
        className={cn(
          "group relative flex w-[186px] flex-col gap-0.5 border px-2.5 py-2 text-left transition-[border-color,background-color,box-shadow] cursor-pointer",
          isC4 ? "rounded-xl ring-1 ring-inset ring-c4-border/45" : "rounded-2xl",
          routeBadge
            ? "border-info-fg/70 bg-surface shadow-md ring-1 ring-info-border"
            : ln.isFocused
              ? "desk-sheet-active border-foreground/45 bg-surface shadow-md"
              : ln.trailNumber
                ? "desk-sheet-idle border-border-strong bg-surface"
                : isDanger
                  ? "border-danger-border bg-danger-bg/50"
                  : "border-border/85 bg-surface/92 hover:border-border-strong hover:bg-surface",
          active && "border-foreground/50 shadow-lg",
        )}
      >
        <span
          aria-hidden="true"
          style={{ backgroundColor: nodeToneColor(n) }}
          className={cn(
            "absolute inset-y-2 left-0 w-[2.5px] rounded-r-full",
            isDanger || ln.isFocused || isC4 ? "opacity-90" : "opacity-45 group-hover:opacity-90",
          )}
        />
        <div className="flex items-center justify-between gap-1.5 pl-1">
          <span className="inline-flex items-center gap-1.5 min-w-0 font-mono text-[10.5px] font-semibold">
            {ln.trailNumber !== undefined && (
              <span className="flex size-4 shrink-0 items-center justify-center rounded-md border border-border-strong bg-surface-subtle text-[9.5px] font-bold text-foreground">
                {ln.trailNumber}
              </span>
            )}
            {levelDot && n.kind === "task" ? (
              <span className={cn("size-1.5 rounded-full shrink-0", levelDot)} />
            ) : (
              <Icon className={cn("size-3 shrink-0", iconToneClass)} />
            )}
            <span className={cn("truncate", isC4 ? "text-c4-fg" : isDanger ? "text-danger-fg" : "text-foreground")}>
              {n.badge}
            </span>
          </span>
          <GraphNodeBadgeSlot routeBadge={routeBadge} reachDistance={reachDistance} isFocused={ln.isFocused} />
        </div>
        <div className="pl-1 text-[11px] font-medium leading-snug text-foreground-secondary line-clamp-1">
          {n.title}
        </div>
        {ln.relationHint && (
          <div className="pl-1 font-mono text-[9.5px] text-muted-foreground truncate">{ln.relationHint}</div>
        )}
      </motion.button>
    </div>
  );
}

function GraphEdgeHoverCapsule({
  hoveredEdge,
  nodeMap,
  scene,
}: {
  hoveredEdge: LayoutEdge | null;
  nodeMap: Map<string, LayoutNode>;
  scene: GraphLayoutScene;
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
      <div className="font-mono text-[9.5px] text-muted-foreground">
        ← {hoveredEdgeMid.edge.reverseLabel}
      </div>
    </div>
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
  onHoverNode: (id: string) => void;
  onLeaveNode: (id: string) => void;
  onHoverEdge: (id: string) => void;
  onLeaveEdge: (id: string) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onClose: () => void;
}

export function GraphOverlayCanvas({
  scene,
  nodeMap,
  zoom,
  embedded,
  canvasScrollRef,
  hoveredNodeId,
  hoveredEdgeId,
  hoveredEdge,
  connectedSet,
  reachDistances,
  highlightedEdgeIds,
  routeBadgeByNodeId,
  routeMode = false,
  onHoverNode,
  onLeaveNode,
  onHoverEdge,
  onLeaveEdge,
  onSelectNode,
  onClose,
}: GraphOverlayCanvasProps) {
  const scaledWidth = Math.round(scene.width * zoom);
  const scaledHeight = Math.round(scene.height * zoom);
  const isRouteHighlight = Boolean(routeBadgeByNodeId && routeBadgeByNodeId.size > 0);

  return (
    <div
      ref={canvasScrollRef}
      className={cn("relative min-h-0 flex-1 overflow-auto flex p-2 sm:p-4", !embedded && "bg-dot-grid")}
    >
      <div
        className={cn("relative shrink-0 mx-auto", scaledHeight <= 660 && "my-auto")}
        style={{
          width: `${scaledWidth}px`,
          minWidth: `${scaledWidth}px`,
          height: `${scaledHeight}px`,
          minHeight: `${scaledHeight}px`,
        }}
      >
        <div
          className="relative origin-top-left"
          style={{
            width: `${scene.width}px`,
            height: `${scene.height}px`,
            transform: zoom === 1 ? undefined : `scale(${zoom})`,
          }}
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

          <svg
            width={scene.width}
            height={scene.height}
            viewBox={`0 0 ${scene.width} ${scene.height}`}
            preserveAspectRatio="none"
            className="absolute inset-0 block"
          >
            {scene.edges.map((edge) => {
              const fromNode = nodeMap.get(edge.from);
              const toNode = nodeMap.get(edge.to);
              if (!fromNode || !toNode) return null;
              return (
                <GraphEdgeItem
                  key={edge.id}
                  edge={edge}
                  fromNode={fromNode}
                  toNode={toNode}
                  colCount={scene.columns.length}
                  sceneWidth={scene.width}
                  hoveredNodeId={hoveredNodeId}
                  hoveredEdgeId={hoveredEdgeId}
                  highlightedEdgeIds={highlightedEdgeIds}
                  isRouteHighlight={isRouteHighlight}
                  onHoverEdge={onHoverEdge}
                  onLeaveEdge={onLeaveEdge}
                />
              );
            })}
          </svg>

          <GraphEdgeHoverCapsule hoveredEdge={hoveredEdge} nodeMap={nodeMap} scene={scene} />

          {scene.nodes.map((ln, idx) => (
            <GraphNodeCard
              key={ln.node.id}
              ln={ln}
              idx={idx}
              sceneWidth={scene.width}
              sceneHeight={scene.height}
              dimmed={Boolean(connectedSet && !connectedSet.has(ln.node.id))}
              active={
                hoveredNodeId === ln.node.id ||
                hoveredEdge?.from === ln.node.id ||
                hoveredEdge?.to === ln.node.id
              }
              reachDistance={reachDistances?.get(ln.node.id)}
              routeBadge={routeBadgeByNodeId?.get(ln.node.id)}
              routeMode={routeMode}
              onHoverNode={onHoverNode}
              onLeaveNode={onLeaveNode}
              onSelectNode={onSelectNode}
              onClose={onClose}
            />
          ))}
        </div>
      </div>
    </div>
  );
}
