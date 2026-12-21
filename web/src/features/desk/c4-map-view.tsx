import {
  ArrowRight,
  ArrowUpRight,
  Box,
  Database,
  Route,
  Server,
  X,
} from "lucide-react";
import * as React from "react";
import type { C4Node } from "@/data/mock-desk-types";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import {
  buildC4RelationGraph,
  buildRouteStepBadges,
  computeReachability,
  findShortestRoute,
  type RealityGraph,
  type RouteProbeResult,
} from "@/lib/reality-graph";
import {
  type C4MapLine,
  type C4NodeBadgeStats,
  type C4ReachMode,
  computeC4BadgeStats,
  measureC4MapLines,
  resolveActiveC4NodeSet,
  resolveC4LineVisualStyle,
  resolveHighlightedC4LineKeys,
} from "./c4-map-svg-helpers";

export type { C4MapLine };

export function c4LayerIcon(layer: C4Node["layer"]) {
  return layer === "client" ? Box : layer === "storage" ? Database : Server;
}

export function c4LayerLabel(layer: C4Node["layer"]): string {
  return layer === "client" ? "Client / UI" : layer === "storage" ? "Storage / Git" : "Core / Server";
}

function C4MapSvgLayer({
  w, h, lines, hoveredId, highlightedLineKeys, isRouteHighlight,
}: {
  w: number; h: number; lines: C4MapLine[]; hoveredId: string | null;
  highlightedLineKeys: ReadonlySet<string> | null; isRouteHighlight: boolean;
}) {
  if (w <= 0 || lines.length === 0) return null;
  return (
    <svg aria-hidden="true" viewBox={`0 0 ${w} ${h}`} className="pointer-events-none absolute inset-0 h-full w-full">
      {lines.map((line) => {
        const style = resolveC4LineVisualStyle(
          line,
          hoveredId,
          highlightedLineKeys,
          isRouteHighlight,
        );
        return (
          <path
            key={line.key}
            d={line.d}
            fill="none"
            stroke={style.stroke}
            strokeWidth={style.strokeWidth}
            strokeOpacity={style.strokeOpacity}
            strokeDasharray={style.strokeDasharray}
            className="transition-[stroke-opacity,stroke-width] duration-150"
          />
        );
      })}
    </svg>
  );
}

function C4MapNodeButton({
  node, stats, isActive, isSelected, isDimmed, hopDistance, routeBadge, registerRef, onHover, onLeave, onOpen,
}: {
  node: C4Node; stats?: C4NodeBadgeStats; isActive: boolean; isSelected: boolean; isDimmed: boolean;
  hopDistance?: number; routeBadge?: string;
  registerRef: (el: HTMLButtonElement | null) => void; onHover: () => void; onLeave: () => void; onOpen: () => void;
}) {
  const Icon = c4LayerIcon(node.layer);
  return (
    <button
      ref={registerRef} type="button" data-flow-launcher={`c4:${node.id}`} data-c4-node={node.id}
      data-c4-hop={hopDistance !== undefined ? String(hopDistance) : undefined} data-c4-route-step={routeBadge}
      onMouseEnter={onHover} onMouseLeave={onLeave} onClick={onOpen}
      className={cn(
        "group relative flex flex-col gap-1 rounded-xl border px-3 py-2.5 text-left transition-all duration-150 cursor-pointer",
        "bg-surface/95 ring-1 ring-inset ring-c4-border/40 hover:border-c4-bar/70 hover:bg-surface",
        routeBadge && "border-info-fg/75 ring-info-border shadow-sm",
        (isActive || isSelected) && !routeBadge && "border-c4-bar ring-c4-bar/40 shadow-sm",
        isDimmed && "opacity-30",
      )}
    >
      <div className="flex items-center justify-between gap-1.5">
        <span className="inline-flex items-center gap-1.5 font-mono text-[11px] font-semibold text-c4-fg">
          <Icon className="size-3 shrink-0" />
          {node.id}
        </span>
        <div className="flex items-center gap-1">
          {routeBadge && <span className="rounded border border-info-border bg-info-bg px-1 py-0.5 font-mono text-[9.5px] font-semibold text-info-fg">{routeBadge}</span>}
          {!routeBadge && hopDistance !== undefined && (
            <span className="rounded border border-c4-border bg-c4-bg/75 px-1 py-0.5 font-mono text-[9.5px] font-semibold text-c4-fg">
              {hopDistance === 0 ? "0" : `+${hopDistance}`}
            </span>
          )}
          {stats && stats.conflicts > 0 && <span className="rounded bg-danger-bg px-1 py-0.5 font-mono text-[9.5px] font-semibold text-danger-fg">≠ {stats.conflicts}</span>}
          {stats && stats.activeTasks > 0 && (
            <span className="inline-flex items-center gap-1 rounded border border-border-subtle bg-surface-subtle/80 px-1 py-0.5 font-mono text-[9.5px] font-medium text-muted-foreground">
              <span className="size-1.5 rounded-full bg-l1-bar" aria-hidden="true" />{stats.activeTasks} акт.
            </span>
          )}
          {stats && stats.adrs > 0 && (
            <span className="inline-flex items-center gap-1 rounded border border-border-subtle bg-surface-subtle/80 px-1 py-0.5 font-mono text-[9.5px] font-medium text-muted-foreground">
              <span className="size-1.5 rounded-full bg-l2-bar" aria-hidden="true" />{stats.adrs} ADR
            </span>
          )}
          <ArrowUpRight className="size-3 text-muted-foreground/60 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-c4-fg" />
        </div>
      </div>
      <div className="text-[12px] font-medium text-foreground leading-snug line-clamp-1">{node.label}</div>
      <div className="font-mono text-[10px] text-muted-foreground truncate">{node.tech}</div>
    </button>
  );
}

function C4RouteControls({
  routeActive, routeSourceId, routeTargetId, routeResult, onToggleRoute, onClearRoute,
}: {
  routeActive: boolean; routeSourceId: string | null; routeTargetId: string | null;
  routeResult: RouteProbeResult | null; onToggleRoute: () => void; onClearRoute: () => void;
}) {
  const t = useT();
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <button
        type="button" data-c4-route-toggle="true" aria-pressed={routeActive} onClick={onToggleRoute}
        className={cn(
          "inline-flex h-5 items-center gap-1 rounded-md border px-2 font-mono text-[10px] font-medium transition-colors cursor-pointer",
          routeActive ? "border-info-border bg-info-bg/75 text-info-fg" : "border-border/75 bg-surface text-muted-foreground hover:border-border-strong hover:text-foreground",
        )}
      >
        <Route className="size-3 shrink-0" />
        <span>{t("graph.routeButton")}</span>
      </button>
      {routeActive && !routeTargetId && (
        <span className="font-mono text-[10px] text-muted-foreground">
          {routeSourceId ? t("graph.routePromptFrom", { source: routeSourceId }) : t("graph.routePromptPick")}
        </span>
      )}
      {routeActive && routeTargetId && routeResult && (
        <span
          data-c4-route-result={routeResult.found ? "found" : "none"}
          className={cn(
            "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 font-mono text-[10px]",
            routeResult.found ? "border-info-border/80 bg-info-bg/45 text-foreground" : "border-warning-border/80 bg-warning-bg/50 text-warning-fg",
          )}
        >
          {routeResult.found ? (
            <span>
              {routeResult.nodePath.map((id) => id.replace(/^c4:/, "")).join(" → ")} ({t("graph.routeHops", { count: routeResult.hops })}{!routeResult.directed ? ` · ${t("graph.routeUndirected")}` : ""})
            </span>
          ) : (
            <span>{t("graph.routeNotFound")}: {routeSourceId} → {routeTargetId}</span>
          )}
          <button type="button" aria-label={t("graph.routeReset")} onClick={onClearRoute} className="inline-flex size-3.5 items-center justify-center rounded hover:bg-surface cursor-pointer">
            <X className="size-2.5" />
          </button>
        </span>
      )}
    </div>
  );
}

function C4MapArchifyBar(p: {
  selectedId: string | null; reachMode: C4ReachMode; upstreamCount: number; downstreamCount: number;
  routeActive: boolean; routeSourceId: string | null; routeTargetId: string | null; routeResult: RouteProbeResult | null;
  onReachModeChange: (next: C4ReachMode) => void; onClearSelection: () => void;
  onToggleRoute: () => void; onClearRoute: () => void;
}) {
  const t = useT();
  const modes: Array<{ id: C4ReachMode; label: string }> = [
    { id: "all", label: t("graph.reachAll") },
    { id: "upstream", label: t("graph.reachUpstream") },
    { id: "downstream", label: t("graph.reachDownstream") },
    { id: "both", label: t("graph.reachBoth") },
  ];
  return (
    <div data-c4-archify-bar="true" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border-subtle/80 bg-surface-subtle/40 px-2.5 py-1.5 text-[11px]">
      <div className="flex flex-wrap items-center gap-1.5">
        {p.selectedId ? (
          <>
            <span className="font-mono text-[10.5px] font-semibold text-c4-fg">{p.selectedId}</span>
            <span className="font-mono text-[10px] text-muted-foreground">↑{p.upstreamCount} / ↓{p.downstreamCount}</span>
            <div className="inline-flex items-center rounded-md border border-border/70 bg-surface-subtle p-0.5">
              {modes.map((m) => (
                <button
                  key={m.id} type="button" data-c4-reach-mode={m.id} aria-pressed={p.reachMode === m.id}
                  onClick={() => p.onReachModeChange(m.id)}
                  className={cn(
                    "inline-flex h-4.5 items-center rounded px-1.5 font-mono text-[10px] transition-colors cursor-pointer",
                    p.reachMode === m.id ? "bg-surface text-foreground font-semibold shadow-2xs" : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {m.label}
                </button>
              ))}
            </div>
            <button type="button" aria-label={t("c4.archifyClearSelection")} onClick={p.onClearSelection} className="inline-flex size-4.5 items-center justify-center rounded text-muted-foreground hover:bg-surface hover:text-foreground cursor-pointer">
              <X className="size-3" />
            </button>
          </>
        ) : (
          <span className="text-[10.5px] text-muted-foreground">
            {t("c4.archifySelectHint")}
          </span>
        )}
      </div>
      <C4RouteControls
        routeActive={p.routeActive} routeSourceId={p.routeSourceId} routeTargetId={p.routeTargetId}
        routeResult={p.routeResult} onToggleRoute={p.onToggleRoute} onClearRoute={p.onClearRoute}
      />
    </div>
  );
}

function C4MapContractsList({
  relations, focusId, onOpenC4Node,
}: {
  relations: { from: string; to: string; label: string }[]; focusId: string | null; onOpenC4Node?: (nodeId: string) => void;
}) {
  const visible = focusId ? relations.filter((r) => r.from === focusId || r.to === focusId) : relations;
  return (
    <div className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-2">
      <div className="flex items-center justify-between gap-2 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
        <span>{focusId ? `Контракты ${focusId} (${visible.length})` : `Контракты и связи (${relations.length})`}</span>
        {focusId && <span className="font-mono text-[10px] text-c4-fg normal-case">← вх / исх →</span>}
      </div>
      <div className="space-y-1.5">
        {visible.slice(0, 14).map((rel, idx) => (
          <div
            key={`${rel.from}-${rel.to}-${idx}`}
            className={cn(
              "flex items-center justify-between gap-2 rounded-xl border px-3 py-2 text-[12px] transition-colors",
              focusId === rel.from ? "border-l2-border bg-l2-bg/35" : focusId === rel.to ? "border-c4-border bg-c4-bg/40" : "border-border-subtle bg-surface-subtle/35",
            )}
          >
            <span className="inline-flex items-center gap-1.5 font-mono text-[11px] font-medium text-foreground shrink-0">
              <button type="button" onClick={() => onOpenC4Node?.(rel.from)} className="hover:text-c4-fg hover:underline cursor-pointer">{rel.from}</button>
              <ArrowRight className="size-3 text-muted-foreground" />
              <button type="button" onClick={() => onOpenC4Node?.(rel.to)} className="hover:text-c4-fg hover:underline cursor-pointer">{rel.to}</button>
            </span>
            <span className="truncate text-right text-muted-foreground">{rel.label}</span>
          </div>
        ))}
      </div>
    </div>
  );
}

function useC4MapArchify(
  nodes: C4Node[], relations: { from: string; to: string; label: string }[],
  graph: RealityGraph | undefined, lines: C4MapLine[], hoveredId: string | null,
) {
  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [reachMode, setReachMode] = React.useState<C4ReachMode>("all");
  const [routeActive, setRouteActive] = React.useState(false);
  const [routeSourceId, setRouteSourceId] = React.useState<string | null>(null);
  const [routeTargetId, setRouteTargetId] = React.useState<string | null>(null);

  const c4Graph = React.useMemo(() => buildC4RelationGraph(nodes, relations, graph), [nodes, relations, graph]);
  const reachDirection = reachMode === "all" ? "both" : reachMode;
  const reachResult = React.useMemo(
    () => (selectedId ? computeReachability(c4Graph, `c4:${selectedId}`, reachDirection, 6) : null),
    [c4Graph, selectedId, reachDirection],
  );
  const effectiveRouteSource = routeActive ? (routeSourceId ?? selectedId) : null;
  const routeResult = React.useMemo(
    () => (effectiveRouteSource && routeTargetId ? findShortestRoute(c4Graph, `c4:${effectiveRouteSource}`, `c4:${routeTargetId}`, 12) : null),
    [c4Graph, effectiveRouteSource, routeTargetId],
  );
  const routeBadgeById = React.useMemo(
    () => buildRouteStepBadges(routeActive, routeResult, effectiveRouteSource ? `c4:${effectiveRouteSource}` : null, true),
    [routeActive, routeResult, effectiveRouteSource],
  );
  const activeNodeSet = React.useMemo(
    () => resolveActiveC4NodeSet({ hoveredId, relations, graph, routeActive, routeResult, selectedId, reachMode, reachResult }),
    [hoveredId, relations, graph, routeActive, routeResult, selectedId, reachMode, reachResult],
  );
  const highlightedLineKeys = React.useMemo(
    () => resolveHighlightedC4LineKeys({ routeActive, routeResult, selectedId, reachMode, reachResult, lines }),
    [routeActive, routeResult, selectedId, reachMode, reachResult, lines],
  );

  const clearSelection = () => {
    setSelectedId(null);
    setReachMode("all");
  };
  const clearRoute = () => {
    setRouteActive(false);
    setRouteSourceId(null);
    setRouteTargetId(null);
  };
  const toggleRoute = () => {
    const next = !routeActive;
    setRouteActive(next);
    setRouteSourceId(next ? selectedId : null);
    setRouteTargetId(null);
  };
  const pickRouteNode = (nodeId: string) => {
    if (!effectiveRouteSource || routeTargetId) {
      setRouteSourceId(nodeId);
      setRouteTargetId(null);
      return;
    }
    setRouteTargetId(nodeId);
  };

  return {
    selectedId, setSelectedId, reachMode, setReachMode, reachResult,
    routeActive, effectiveRouteSource, routeTargetId,
    routeResult, routeBadgeById, activeNodeSet, highlightedLineKeys,
    clearSelection, clearRoute, toggleRoute, pickRouteNode,
  };
}

function useC4MapMeasurements(
  nodes: C4Node[],
  relations: { from: string; to: string; label: string }[],
  graph: RealityGraph | undefined,
) {
  const gridRef = React.useRef<HTMLDivElement>(null);
  const nodeRefs = React.useRef<Map<string, HTMLButtonElement>>(new Map());
  const [svgState, setSvgState] = React.useState<{ w: number; h: number; lines: C4MapLine[] }>({ w: 0, h: 0, lines: [] });

  React.useLayoutEffect(() => {
    const measure = () => {
      const container = gridRef.current;
      if (!container) return;
      const cr = container.getBoundingClientRect();
      if (cr.width <= 0 || cr.height <= 0) return;
      setSvgState({ w: cr.width, h: cr.height, lines: measureC4MapLines(relations, graph, nodeRefs.current, cr) });
    };
    const raf = requestAnimationFrame(measure);
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(measure) : null;
    if (gridRef.current && ro) ro.observe(gridRef.current);
    return () => { cancelAnimationFrame(raf); ro?.disconnect(); };
  }, [nodes, relations, graph]);

  const registerNodeRef = (nodeId: string, el: HTMLButtonElement | null) => {
    if (el) nodeRefs.current.set(nodeId, el);
    else nodeRefs.current.delete(nodeId);
  };

  return { gridRef, svgState, registerNodeRef };
}

function C4MapEchelonSection({
  echelon, badgeStatsById, hoveredId, selectedId, activeNodeSet, reachMode, reachDistances, routeBadgeById,
  onRegisterRef, onHover, onLeave, onOpen,
}: {
  echelon: { layer: C4Node["layer"]; label: string; items: C4Node[] };
  badgeStatsById: Map<string, C4NodeBadgeStats>;
  hoveredId: string | null;
  selectedId: string | null;
  activeNodeSet: Set<string> | null;
  reachMode: C4ReachMode;
  reachDistances?: Map<string, number>;
  routeBadgeById: Map<string, string>;
  onRegisterRef: (nodeId: string, el: HTMLButtonElement | null) => void;
  onHover: (nodeId: string) => void;
  onLeave: (nodeId: string) => void;
  onOpen: (nodeId: string) => void;
}) {
  return (
    <div className="relative z-10 space-y-2">
      <div className="font-mono text-[10px] font-semibold uppercase tracking-wider text-c4-fg/80">{echelon.label}</div>
      <div className="grid gap-2 @[480px]:grid-cols-2 @[820px]:grid-cols-3">
        {echelon.items.map((n) => (
          <C4MapNodeButton
            key={n.id} node={n} stats={badgeStatsById.get(n.id)}
            isActive={hoveredId === n.id} isSelected={selectedId === n.id}
            isDimmed={Boolean(activeNodeSet && !activeNodeSet.has(n.id))}
            hopDistance={reachMode !== "all" ? reachDistances?.get(`c4:${n.id}`) : undefined}
            routeBadge={routeBadgeById.get(n.id)}
            registerRef={(el) => onRegisterRef(n.id, el)}
            onHover={() => onHover(n.id)}
            onLeave={() => onLeave(n.id)}
            onOpen={() => onOpen(n.id)}
          />
        ))}
      </div>
    </div>
  );
}

export interface InteractiveC4MapProps {
  nodes: C4Node[];
  relations: { from: string; to: string; label: string }[];
  graph?: RealityGraph;
  onOpenC4Node?: (nodeId: string) => void;
}

/**
 * Interactive 3-echelon C4 Architecture Map (Client -> Core -> Storage)
 * with live SVG Bezier contract highlighting, BFS reach, route probe, and click-to-open C4NodeSheet.
 */
export function InteractiveC4Map({ nodes, relations, graph, onOpenC4Node }: InteractiveC4MapProps) {
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const { gridRef, svgState, registerNodeRef } = useC4MapMeasurements(nodes, relations, graph);

  const echelons = React.useMemo(() => {
    const order: C4Node["layer"][] = ["client", "core", "storage"];
    return order.map((layer) => ({ layer, label: c4LayerLabel(layer), items: nodes.filter((n) => n.layer === layer) })).filter((g) => g.items.length > 0);
  }, [nodes]);
  const badgeStatsById = React.useMemo(() => computeC4BadgeStats(nodes, graph), [nodes, graph]);
  const archify = useC4MapArchify(nodes, relations, graph, svgState.lines, hoveredId);

  const handleNodeClick = (nodeId: string) => {
    if (archify.routeActive) {
      archify.pickRouteNode(nodeId);
      return;
    }
    archify.setSelectedId(nodeId);
    onOpenC4Node?.(nodeId);
  };

  const handleNodeLeave = (nodeId: string) => {
    setHoveredId((cur) => (cur === nodeId ? null : cur));
  };

  return (
    <div className="space-y-3">
      <div className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-3">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
            Интерактивная карта C4 ({nodes.length} компонентов)
          </span>
          <span className="text-[10.5px] text-muted-foreground">Клик — открыть лист компонента</span>
        </div>

        <C4MapArchifyBar
          selectedId={archify.selectedId} reachMode={archify.reachMode}
          upstreamCount={archify.reachResult?.upstreamCount ?? 0} downstreamCount={archify.reachResult?.downstreamCount ?? 0}
          routeActive={archify.routeActive} routeSourceId={archify.effectiveRouteSource}
          routeTargetId={archify.routeTargetId} routeResult={archify.routeResult}
          onReachModeChange={archify.setReachMode}
          onClearSelection={archify.clearSelection}
          onToggleRoute={archify.toggleRoute}
          onClearRoute={archify.clearRoute}
        />

        <div ref={gridRef} className="@container relative rounded-xl border border-border-subtle bg-dot-grid p-3.5 space-y-4 overflow-hidden">
          <C4MapSvgLayer
            w={svgState.w} h={svgState.h} lines={svgState.lines} hoveredId={hoveredId}
            highlightedLineKeys={archify.highlightedLineKeys}
            isRouteHighlight={Boolean(archify.routeActive && archify.routeResult?.found)}
          />
          {echelons.map((ech) => (
            <C4MapEchelonSection
              key={ech.layer} echelon={ech} badgeStatsById={badgeStatsById}
              hoveredId={hoveredId} selectedId={archify.selectedId}
              activeNodeSet={archify.activeNodeSet} reachMode={archify.reachMode}
              reachDistances={archify.reachResult?.distances} routeBadgeById={archify.routeBadgeById}
              onRegisterRef={registerNodeRef}
              onHover={setHoveredId}
              onLeave={handleNodeLeave}
              onOpen={handleNodeClick}
            />
          ))}
        </div>
      </div>

      <C4MapContractsList relations={relations} focusId={hoveredId ?? archify.selectedId} onOpenC4Node={onOpenC4Node} />
    </div>
  );
}
