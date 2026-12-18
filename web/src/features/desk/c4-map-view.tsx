import * as React from "react";
import { ArrowRight, ArrowUpRight, Box, Database, Server } from "lucide-react";
import type { C4Node } from "@/data/mock-desk-types";
import { cn } from "@/lib/cn";
import type { C4ContractStatus, RealityGraph } from "@/lib/reality-graph";

export interface C4MapLine {
  key: string;
  from: string;
  to: string;
  label: string;
  d: string;
  status: C4ContractStatus;
}

interface C4NodeBadgeStats {
  activeTasks: number;
  conflicts: number;
  adrs: number;
}

export function c4LayerIcon(layer: C4Node["layer"]) {
  if (layer === "client") return Box;
  if (layer === "storage") return Database;
  return Server;
}

export function c4LayerLabel(layer: C4Node["layer"]): string {
  if (layer === "client") return "Client / UI";
  if (layer === "storage") return "Storage / Git";
  return "Core / Server";
}

function buildC4MapBezier(a: HTMLElement, b: HTMLElement, cr: DOMRect): string {
  const ra = a.getBoundingClientRect();
  const rb = b.getBoundingClientRect();
  const ax = ra.left + ra.width / 2 - cr.left;
  const ay = ra.top + ra.height / 2 - cr.top;
  const bx = rb.left + rb.width / 2 - cr.left;
  const by = rb.top + rb.height / 2 - cr.top;

  // Route softly from bottom-to-top or side-to-side depending on relative echelon
  let x1 = ax;
  let y1 = ay;
  let x2 = bx;
  let y2 = by;
  if (Math.abs(by - ay) > 42) {
    y1 = by > ay ? ra.bottom - cr.top : ra.top - cr.top;
    y2 = by > ay ? rb.top - cr.top : rb.bottom - cr.top;
    const cy = (y1 + y2) / 2;
    return `M ${x1.toFixed(1)} ${y1.toFixed(1)} C ${x1.toFixed(1)} ${cy.toFixed(1)}, ${x2.toFixed(1)} ${cy.toFixed(1)}, ${x2.toFixed(1)} ${y2.toFixed(1)}`;
  }
  x1 = bx > ax ? ra.right - cr.left : ra.left - cr.left;
  x2 = bx > ax ? rb.left - cr.left : rb.right - cr.left;
  const cx = (x1 + x2) / 2;
  return `M ${x1.toFixed(1)} ${y1.toFixed(1)} C ${cx.toFixed(1)} ${y1.toFixed(1)}, ${cx.toFixed(1)} ${y2.toFixed(1)}, ${x2.toFixed(1)} ${y2.toFixed(1)}`;
}

function computeC4BadgeStats(
  nodes: C4Node[],
  graph?: RealityGraph,
): Map<string, C4NodeBadgeStats> {
  const out = new Map<string, C4NodeBadgeStats>();
  if (!graph) return out;
  for (const c of nodes) {
    const gid = `c4:${c.id}`;
    const edges = graph.adjByNodeId.get(gid) ?? [];
    let activeTasks = 0;
    let conflicts = 0;
    let adrs = 0;
    const seen = new Set<string>();
    for (const e of edges) {
      if (e.tier === "conflict") conflicts += 1;
      const otherId = e.from === gid ? e.to : e.from;
      if (seen.has(otherId)) continue;
      seen.add(otherId);
      const other = graph.nodesById.get(otherId);
      if (!other) continue;
      if (other.kind === "task" && !other.isArchived) activeTasks += 1;
      if (other.kind === "adr") adrs += 1;
    }
    out.set(c.id, { activeTasks, conflicts, adrs });
  }
  return out;
}

function measureC4MapLines(
  relations: { from: string; to: string; label: string }[],
  graph: RealityGraph | undefined,
  nodeRefs: Map<string, HTMLButtonElement>,
  cr: DOMRect,
): C4MapLine[] {
  const lines: C4MapLine[] = [];
  const drawnDivergences = new Set<string>();

  for (let i = 0; i < relations.length; i++) {
    const rel = relations[i];
    const a = nodeRefs.get(rel.from);
    const b = nodeRefs.get(rel.to);
    if (!a || !b) continue;
    const d = buildC4MapBezier(a, b, cr);
    const depEdge = graph?.edgesById.get(`c4:${rel.from}--c4_depends_on-->c4:${rel.to}`);
    const divEdge = graph?.edgesById.get(`c4:${rel.from}--c4_divergence-->c4:${rel.to}`);
    const status: C4ContractStatus = divEdge
      ? "divergence"
      : (depEdge?.c4Status ?? (depEdge?.tier === "verified" ? "verified" : "declared"));
    if (divEdge) {
      drawnDivergences.add(`${rel.from}->${rel.to}`);
    }
    lines.push({
      key: `${rel.from}-${rel.to}-${i}`,
      from: rel.from,
      to: rel.to,
      label: rel.label,
      d,
      status,
    });
  }

  if (graph) {
    for (const edge of graph.edgesById.values()) {
      if (edge.kind !== "c4_divergence") continue;
      const from = edge.from.replace(/^c4:/, "");
      const to = edge.to.replace(/^c4:/, "");
      const pairKey = `${from}->${to}`;
      if (drawnDivergences.has(pairKey)) continue;
      const a = nodeRefs.get(from);
      const b = nodeRefs.get(to);
      if (!a || !b) continue;
      drawnDivergences.add(pairKey);
      lines.push({
        key: `div-${from}-${to}`,
        from,
        to,
        label: edge.forwardLabel,
        d: buildC4MapBezier(a, b, cr),
        status: "divergence",
      });
    }
  }

  return lines;
}

function C4MapSvgLayer({
  w,
  h,
  lines,
  hoveredId,
}: {
  w: number;
  h: number;
  lines: C4MapLine[];
  hoveredId: string | null;
}) {
  if (w <= 0 || lines.length === 0) return null;
  return (
    <svg
      aria-hidden="true"
      viewBox={`0 0 ${w} ${h}`}
      className="pointer-events-none absolute inset-0 h-full w-full"
    >
      {lines.map((line) => {
        const isInc = hoveredId ? line.from === hoveredId || line.to === hoveredId : false;
        const isOut = hoveredId ? line.from === hoveredId : false;
        const dimmed = Boolean(hoveredId && !isInc);
        const isDivergence = line.status === "divergence";
        const isMissing = line.status === "missing";
        const isRuntime = line.status === "runtime";
        const isVerified = line.status === "verified";
        const stroke = isDivergence
          ? "var(--danger-fg)"
          : isMissing
            ? "var(--warning-fg)"
            : isInc && isOut
              ? "var(--l2-bar)"
              : "var(--c4-bar)";
        const strokeDasharray =
          isDivergence || isMissing ? "4 3" : isRuntime ? "5 4" : undefined;
        const strokeWidth = isInc
          ? isDivergence
            ? 2.2
            : 2
          : isDivergence
            ? 1.6
            : isMissing || isVerified
              ? 1.35
              : 1.15;
        const strokeOpacity = dimmed
          ? 0.08
          : isInc
            ? isDivergence
              ? 0.92
              : 0.85
            : isDivergence
              ? 0.72
              : isMissing
                ? 0.55
                : isVerified
                  ? 0.42
                  : isRuntime
                    ? 0.24
                    : 0.28;
        return (
          <path
            key={line.key}
            d={line.d}
            fill="none"
            stroke={stroke}
            strokeWidth={strokeWidth}
            strokeOpacity={strokeOpacity}
            strokeDasharray={strokeDasharray}
            className="transition-[stroke-opacity,stroke-width] duration-150"
          />
        );
      })}
    </svg>
  );
}

function C4MapNodeButton({
  node,
  stats,
  isActive,
  isDimmed,
  registerRef,
  onHover,
  onLeave,
  onOpen,
}: {
  node: C4Node;
  stats?: C4NodeBadgeStats;
  isActive: boolean;
  isDimmed: boolean;
  registerRef: (el: HTMLButtonElement | null) => void;
  onHover: () => void;
  onLeave: () => void;
  onOpen: () => void;
}) {
  const Icon = c4LayerIcon(node.layer);
  return (
    <button
      ref={registerRef}
      type="button"
      data-flow-launcher={`c4:${node.id}`}
      data-c4-node={node.id}
      onMouseEnter={onHover}
      onMouseLeave={onLeave}
      onClick={onOpen}
      className={cn(
        "group relative flex flex-col gap-1 rounded-xl border px-3 py-2.5 text-left transition-all duration-150 cursor-pointer",
        "bg-surface/95 ring-1 ring-inset ring-c4-border/40 hover:border-c4-bar/70 hover:bg-surface",
        isActive && "border-c4-bar ring-c4-bar/40 shadow-sm",
        isDimmed && "opacity-30",
      )}
    >
      <div className="flex items-center justify-between gap-1.5">
        <span className="inline-flex items-center gap-1.5 font-mono text-[11px] font-semibold text-c4-fg">
          <Icon className="size-3 shrink-0" />
          {node.id}
        </span>
        <div className="flex items-center gap-1">
          {stats && stats.conflicts > 0 && (
            <span className="rounded bg-danger-bg px-1 py-0.5 font-mono text-[9.5px] font-semibold text-danger-fg">
              ≠ {stats.conflicts}
            </span>
          )}
          {stats && stats.activeTasks > 0 && (
            <span className="inline-flex items-center gap-1 rounded border border-border-subtle bg-surface-subtle/80 px-1 py-0.5 font-mono text-[9.5px] font-medium text-muted-foreground">
              <span className="size-1.5 rounded-full bg-l1-bar" aria-hidden="true" />
              {stats.activeTasks} акт.
            </span>
          )}
          {stats && stats.adrs > 0 && (
            <span className="inline-flex items-center gap-1 rounded border border-border-subtle bg-surface-subtle/80 px-1 py-0.5 font-mono text-[9.5px] font-medium text-muted-foreground">
              <span className="size-1.5 rounded-full bg-l2-bar" aria-hidden="true" />
              {stats.adrs} ADR
            </span>
          )}
          <ArrowUpRight className="size-3 text-muted-foreground/60 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-c4-fg" />
        </div>
      </div>
      <div className="text-[12px] font-medium text-foreground leading-snug line-clamp-1">
        {node.label}
      </div>
      <div className="font-mono text-[10px] text-muted-foreground truncate">
        {node.tech}
      </div>
    </button>
  );
}

function C4MapContractsList({
  relations,
  hoveredId,
  onOpenC4Node,
}: {
  relations: { from: string; to: string; label: string }[];
  hoveredId: string | null;
  onOpenC4Node?: (nodeId: string) => void;
}) {
  const visibleRelations = hoveredId
    ? relations.filter((r) => r.from === hoveredId || r.to === hoveredId)
    : relations;

  return (
    <div className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-2">
      <div className="flex items-center justify-between gap-2 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
        <span>
          {hoveredId
            ? `Контракты ${hoveredId} (${visibleRelations.length})`
            : `Контракты и связи (${relations.length})`}
        </span>
        {hoveredId && (
          <span className="font-mono text-[10px] text-c4-fg normal-case">
            ← вх / исх →
          </span>
        )}
      </div>
      <div className="space-y-1.5">
        {visibleRelations.slice(0, 14).map((rel, idx) => {
          const isOut = hoveredId === rel.from;
          const isIn = hoveredId === rel.to;
          return (
            <div
              key={`${rel.from}-${rel.to}-${idx}`}
              className={cn(
                "flex items-center justify-between gap-2 rounded-xl border px-3 py-2 text-[12px] transition-colors",
                isOut
                  ? "border-l2-border bg-l2-bg/35"
                  : isIn
                    ? "border-c4-border bg-c4-bg/40"
                    : "border-border-subtle bg-surface-subtle/35",
              )}
            >
              <span className="inline-flex items-center gap-1.5 font-mono text-[11px] font-medium text-foreground shrink-0">
                <button
                  type="button"
                  onClick={() => onOpenC4Node?.(rel.from)}
                  className="hover:text-c4-fg hover:underline cursor-pointer"
                >
                  {rel.from}
                </button>
                <ArrowRight className="size-3 text-muted-foreground" />
                <button
                  type="button"
                  onClick={() => onOpenC4Node?.(rel.to)}
                  className="hover:text-c4-fg hover:underline cursor-pointer"
                >
                  {rel.to}
                </button>
              </span>
              <span className="truncate text-right text-muted-foreground">
                {rel.label}
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function computeConnectedC4Nodes(
  hoveredId: string | null,
  relations: { from: string; to: string; label: string }[],
  graph?: RealityGraph,
): Set<string> | null {
  if (!hoveredId) return null;
  const set = new Set<string>([hoveredId]);
  for (const rel of relations) {
    if (rel.from === hoveredId) set.add(rel.to);
    if (rel.to === hoveredId) set.add(rel.from);
  }
  if (graph) {
    for (const edge of graph.edgesById.values()) {
      if (edge.kind !== "c4_divergence") continue;
      const from = edge.from.replace(/^c4:/, "");
      const to = edge.to.replace(/^c4:/, "");
      if (from === hoveredId) set.add(to);
      if (to === hoveredId) set.add(from);
    }
  }
  return set;
}

export interface InteractiveC4MapProps {
  nodes: C4Node[];
  relations: { from: string; to: string; label: string }[];
  graph?: RealityGraph;
  onOpenC4Node?: (nodeId: string) => void;
}

/**
 * Interactive 3-echelon C4 Architecture Map (Client -> Core -> Storage)
 * with live SVG Bezier contract highlighting and click-to-open C4NodeSheet.
 */
export function InteractiveC4Map({
  nodes,
  relations,
  graph,
  onOpenC4Node,
}: InteractiveC4MapProps) {
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const gridRef = React.useRef<HTMLDivElement>(null);
  const nodeRefs = React.useRef<Map<string, HTMLButtonElement>>(new Map());
  const [svgState, setSvgState] = React.useState<{
    w: number;
    h: number;
    lines: C4MapLine[];
  }>({ w: 0, h: 0, lines: [] });

  const echelons = React.useMemo(() => {
    const order: C4Node["layer"][] = ["client", "core", "storage"];
    return order
      .map((layer) => ({
        layer,
        label: c4LayerLabel(layer),
        items: nodes.filter((n) => n.layer === layer),
      }))
      .filter((g) => g.items.length > 0);
  }, [nodes]);

  const badgeStatsById = React.useMemo(
    () => computeC4BadgeStats(nodes, graph),
    [nodes, graph],
  );

  React.useLayoutEffect(() => {
    const measure = () => {
      const container = gridRef.current;
      if (!container) return;
      const cr = container.getBoundingClientRect();
      if (cr.width <= 0 || cr.height <= 0) return;
      const lines = measureC4MapLines(relations, graph, nodeRefs.current, cr);
      setSvgState({ w: cr.width, h: cr.height, lines });
    };

    const raf = requestAnimationFrame(measure);
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(measure) : null;
    if (gridRef.current && ro) ro.observe(gridRef.current);
    return () => {
      cancelAnimationFrame(raf);
      ro?.disconnect();
    };
  }, [nodes, relations, graph]);

  const connectedToHovered = React.useMemo(
    () => computeConnectedC4Nodes(hoveredId, relations, graph),
    [hoveredId, relations, graph],
  );

  return (
    <div className="space-y-3">
      <div className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-3">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
            Интерактивная карта C4 ({nodes.length} компонентов)
          </span>
          <span className="text-[10.5px] text-muted-foreground">
            Клик — открыть лист компонента
          </span>
        </div>

        <div
          ref={gridRef}
          className="@container relative rounded-xl border border-border-subtle coss-dot-grid p-3.5 space-y-4 overflow-hidden"
        >
          <C4MapSvgLayer
            w={svgState.w}
            h={svgState.h}
            lines={svgState.lines}
            hoveredId={hoveredId}
          />

          {echelons.map((ech) => (
            <div key={ech.layer} className="relative z-10 space-y-2">
              <div className="font-mono text-[10px] font-semibold uppercase tracking-wider text-c4-fg/80">
                {ech.label}
              </div>
              <div className="grid gap-2 @[480px]:grid-cols-2">
                {ech.items.map((n) => (
                  <C4MapNodeButton
                    key={n.id}
                    node={n}
                    stats={badgeStatsById.get(n.id)}
                    isActive={hoveredId === n.id}
                    isDimmed={Boolean(connectedToHovered && !connectedToHovered.has(n.id))}
                    registerRef={(el) => {
                      if (el) nodeRefs.current.set(n.id, el);
                      else nodeRefs.current.delete(n.id);
                    }}
                    onHover={() => setHoveredId(n.id)}
                    onLeave={() => setHoveredId((cur) => (cur === n.id ? null : cur))}
                    onOpen={() => onOpenC4Node?.(n.id)}
                  />
                ))}
              </div>
            </div>
          ))}
        </div>
      </div>

      <C4MapContractsList
        relations={relations}
        hoveredId={hoveredId}
        onOpenC4Node={onOpenC4Node}
      />
    </div>
  );
}
