import * as React from "react";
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
import { motion } from "motion/react";
import { nodeToneColor } from "@/features/desk/graph-geometry";
import { cn } from "@/lib/cn";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { useT } from "@/lib/i18n";
import { EASE, staggerDelay } from "@/lib/motion";
import type { GraphNode, LayoutNode } from "@/lib/reality-graph";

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

function resolveCardToneClasses(
  n: GraphNode,
  ln: LayoutNode,
  opts: { selected: boolean; routeBadge?: string; searchMatched: boolean; active: boolean },
) {
  const isC4 = n.kind === "c4_component";
  const isDanger = n.tone === "danger";
  return cn(
    "group relative flex w-[204px] flex-col gap-0.5 border px-2.5 py-2 text-left transition-[border-color,background-color,box-shadow] cursor-pointer",
    isC4 ? "rounded-xl ring-1 ring-inset ring-c4-border/45" : "rounded-2xl",
    opts.selected
      ? "border-info-fg/80 bg-surface shadow-md ring-2 ring-info-border/80"
      : opts.routeBadge
        ? "border-info-fg/70 bg-surface shadow-md ring-1 ring-info-border"
        : opts.searchMatched
          ? "border-info-border bg-surface shadow-sm ring-1 ring-info-border/75"
          : ln.isFocused
            ? "desk-sheet-active border-foreground/45 bg-surface shadow-md"
            : ln.trailNumber
              ? "desk-sheet-idle border-border-strong bg-surface"
              : isDanger
                ? "border-danger-border bg-danger-bg/50"
                : "border-border/85 bg-surface/92 hover:border-border-strong hover:bg-surface",
    opts.active && !opts.selected && "border-foreground/50 shadow-lg",
  );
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
  const t = useT();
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
        {t("overlay.focusBadge")}
      </span>
    );
  }
  return null;
}

const NODE_INITIAL = { opacity: 0, scale: 0.92 } as const;
const NODE_ANIMATE_VISIBLE = { opacity: 1, scale: 1 } as const;
const NODE_ANIMATE_DIMMED = { opacity: 0.22, scale: 1 } as const;
const NODE_WHILE_HOVER = { scale: 1.035, transition: { duration: 0.12, ease: EASE.silk } } as const;
const NODE_WHILE_TAP = { scale: 0.97, transition: { duration: 0.08 } } as const;

interface GraphNodeCardHandlers {
  onHoverNode: (id: string) => void;
  onLeaveNode: (id: string) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onInspectNode?: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenNode?: (node: GraphNode) => void;
  onClose: () => void;
}

export interface GraphNodeCardProps extends GraphNodeCardHandlers {
  ln: LayoutNode;
  idx: number;
  sceneWidth: number;
  sceneHeight: number;
  dimmed: boolean;
  active: boolean;
  selected?: boolean;
  searchMatched?: boolean;
  reachDistance?: number;
  routeBadge?: string;
  routeMode?: boolean;
}

interface GraphNodeCardInnerProps {
  ln: LayoutNode;
  idx: number;
  sceneWidth: number;
  sceneHeight: number;
  dimmed: boolean;
  active: boolean;
  selected: boolean;
  searchMatched: boolean;
  reachDistance?: number;
  routeBadge?: string;
  routeMode?: boolean;
  handlersRef: React.RefObject<GraphNodeCardHandlers>;
}

const GraphNodeCardInner = React.memo(function GraphNodeCardInner({
  ln, idx, sceneWidth, sceneHeight, dimmed, active, selected, searchMatched,
  reachDistance, routeBadge, routeMode, handlersRef,
}: GraphNodeCardInnerProps) {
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
  const transition = React.useMemo(
    () => ({ duration: 0.2, delay: staggerDelay(idx, 0.012, 12), ease: EASE.silk }),
    [idx],
  );

  return (
    <div
      style={{
        left: `${(ln.x / sceneWidth) * 100}%`,
        top: `${(ln.y / sceneHeight) * 100}%`,
        transform: "translate(-50%, -50%)",
      }}
      className={cn("absolute", active || selected || ln.isFocused || routeBadge ? "z-20" : "z-10")}
    >
      <motion.button
        type="button"
        data-graph-node={n.id}
        data-selected={selected ? "true" : undefined}
        data-search-match={searchMatched ? "true" : undefined}
        data-reach-hop={reachDistance !== undefined ? String(reachDistance) : undefined}
        data-route-step={routeBadge}
        initial={NODE_INITIAL}
        animate={dimmed ? NODE_ANIMATE_DIMMED : NODE_ANIMATE_VISIBLE}
        whileHover={NODE_WHILE_HOVER}
        whileTap={NODE_WHILE_TAP}
        transition={transition}
        onMouseEnter={() => handlersRef.current.onHoverNode(n.id)}
        onMouseLeave={() => handlersRef.current.onLeaveNode(n.id)}
        onClick={(e) => {
          e.stopPropagation();
          const h = handlersRef.current;
          if (h.onInspectNode) { h.onInspectNode(n, { shiftKey: e.shiftKey }); return; }
          h.onSelectNode(n, { shiftKey: e.shiftKey });
          if (!e.shiftKey && !routeMode) h.onClose();
        }}
        onDoubleClick={(e) => {
          e.stopPropagation();
          if (routeMode) return;
          const h = handlersRef.current;
          if (h.onOpenNode) { h.onOpenNode(n); return; }
          h.onSelectNode(n, { shiftKey: false });
          h.onClose();
        }}
        className={resolveCardToneClasses(n, ln, { selected, routeBadge, searchMatched, active })}
      >
        <span
          aria-hidden="true"
          style={{ backgroundColor: nodeToneColor(n) }}
          className={cn(
            "absolute inset-y-2 left-0 w-[2.5px] rounded-r-full",
            isDanger || ln.isFocused || isC4 || selected ? "opacity-90" : "opacity-45 group-hover:opacity-90",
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
        <div className="pl-1 text-[11px] font-medium leading-snug text-foreground-secondary line-clamp-2">
          {n.title}
        </div>
        {ln.relationHint && (
          <div className="pl-1 font-mono text-[9.5px] text-muted-foreground truncate">{ln.relationHint}</div>
        )}
      </motion.button>
    </div>
  );
});

export const GraphNodeCard = React.memo(function GraphNodeCard(props: GraphNodeCardProps) {
  const handlersRef = React.useRef<GraphNodeCardHandlers>({
    onHoverNode: props.onHoverNode,
    onLeaveNode: props.onLeaveNode,
    onSelectNode: props.onSelectNode,
    onInspectNode: props.onInspectNode,
    onOpenNode: props.onOpenNode,
    onClose: props.onClose,
  });
  handlersRef.current.onHoverNode = props.onHoverNode;
  handlersRef.current.onLeaveNode = props.onLeaveNode;
  handlersRef.current.onSelectNode = props.onSelectNode;
  handlersRef.current.onInspectNode = props.onInspectNode;
  handlersRef.current.onOpenNode = props.onOpenNode;
  handlersRef.current.onClose = props.onClose;

  return (
    <GraphNodeCardInner
      ln={props.ln}
      idx={props.idx}
      sceneWidth={props.sceneWidth}
      sceneHeight={props.sceneHeight}
      dimmed={props.dimmed}
      active={props.active}
      selected={props.selected ?? false}
      searchMatched={props.searchMatched ?? false}
      reachDistance={props.reachDistance}
      routeBadge={props.routeBadge}
      routeMode={props.routeMode}
      handlersRef={handlersRef}
    />
  );
});
