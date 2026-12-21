import type { C4Node } from "@/data/mock-desk-types";
import {
  type C4ContractStatus,
  collectRouteEdgeMatches,
  type ReachDirection,
  type ReachabilityResult,
  type RealityGraph,
  type RouteProbeResult,
} from "@/lib/reality-graph";

export interface C4MapLine {
  key: string;
  from: string;
  to: string;
  label: string;
  d: string;
  status: C4ContractStatus;
}

export type C4ReachMode = "all" | ReachDirection;

export interface C4NodeBadgeStats {
  activeTasks: number;
  conflicts: number;
  adrs: number;
}

export interface C4LineVisualStyle {
  stroke: string;
  strokeWidth: number;
  strokeOpacity: number;
  strokeDasharray: string | undefined;
}

export function buildC4MapBezier(
  a: HTMLElement,
  b: HTMLElement,
  cr: DOMRect,
): string {
  const ra = a.getBoundingClientRect();
  const rb = b.getBoundingClientRect();
  const ax = ra.left + ra.width / 2 - cr.left;
  const ay = ra.top + ra.height / 2 - cr.top;
  const bx = rb.left + rb.width / 2 - cr.left;
  const by = rb.top + rb.height / 2 - cr.top;
  if (Math.abs(by - ay) > 42) {
    const y1 = by > ay ? ra.bottom - cr.top : ra.top - cr.top;
    const y2 = by > ay ? rb.top - cr.top : rb.bottom - cr.top;
    const cy = (y1 + y2) / 2;
    return `M ${ax.toFixed(1)} ${y1.toFixed(1)} C ${ax.toFixed(1)} ${cy.toFixed(1)}, ${bx.toFixed(1)} ${cy.toFixed(1)}, ${bx.toFixed(1)} ${y2.toFixed(1)}`;
  }
  const x1 = bx > ax ? ra.right - cr.left : ra.left - cr.left;
  const x2 = bx > ax ? rb.left - cr.left : rb.right - cr.left;
  const cx = (x1 + x2) / 2;
  return `M ${x1.toFixed(1)} ${ay.toFixed(1)} C ${cx.toFixed(1)} ${ay.toFixed(1)}, ${cx.toFixed(1)} ${by.toFixed(1)}, ${x2.toFixed(1)} ${by.toFixed(1)}`;
}

export function computeC4BadgeStats(
  nodes: C4Node[],
  graph?: RealityGraph,
): Map<string, C4NodeBadgeStats> {
  const out = new Map<string, C4NodeBadgeStats>();
  if (!graph) return out;
  for (const c of nodes) {
    const gid = `c4:${c.id}`;
    let activeTasks = 0;
    let conflicts = 0;
    let adrs = 0;
    const seen = new Set<string>();
    for (const e of graph.adjByNodeId.get(gid) ?? []) {
      if (e.tier === "conflict") conflicts += 1;
      const otherId = e.from === gid ? e.to : e.from;
      if (seen.has(otherId)) continue;
      seen.add(otherId);
      const other = graph.nodesById.get(otherId);
      if (other?.kind === "task" && !other.isArchived) activeTasks += 1;
      if (other?.kind === "adr") adrs += 1;
    }
    out.set(c.id, { activeTasks, conflicts, adrs });
  }
  return out;
}

export function measureC4MapLines(
  relations: { from: string; to: string; label: string }[],
  graph: RealityGraph | undefined,
  nodeRefs: Map<string, HTMLButtonElement>,
  cr: DOMRect,
): C4MapLine[] {
  const lines: C4MapLine[] = [];
  const drawn = new Set<string>();
  for (let i = 0; i < relations.length; i++) {
    const rel = relations[i];
    const a = nodeRefs.get(rel.from);
    const b = nodeRefs.get(rel.to);
    if (!a || !b) continue;
    const depEdge = graph?.edgesById.get(
      `c4:${rel.from}--c4_depends_on-->c4:${rel.to}`,
    );
    const divEdge = graph?.edgesById.get(
      `c4:${rel.from}--c4_divergence-->c4:${rel.to}`,
    );
    const status: C4ContractStatus = divEdge
      ? "divergence"
      : (depEdge?.c4Status ??
        (depEdge?.tier === "verified" ? "verified" : "declared"));
    if (divEdge) drawn.add(`${rel.from}->${rel.to}`);
    lines.push({
      key: `${rel.from}-${rel.to}-${i}`,
      from: rel.from,
      to: rel.to,
      label: rel.label,
      d: buildC4MapBezier(a, b, cr),
      status,
    });
  }
  for (const edge of graph?.edgesById.values() ?? []) {
    if (edge.kind !== "c4_divergence") continue;
    const from = edge.from.replace(/^c4:/, "");
    const to = edge.to.replace(/^c4:/, "");
    if (drawn.has(`${from}->${to}`)) continue;
    const a = nodeRefs.get(from);
    const b = nodeRefs.get(to);
    if (!a || !b) continue;
    drawn.add(`${from}->${to}`);
    lines.push({
      key: `div-${from}-${to}`,
      from,
      to,
      label: edge.forwardLabel,
      d: buildC4MapBezier(a, b, cr),
      status: "divergence",
    });
  }
  return lines;
}

function resolveC4LineStroke(
  line: C4MapLine,
  hoveredId: string | null,
  isQuery: boolean,
  isInc: boolean,
  isRouteHighlight: boolean,
): string {
  if (isRouteHighlight && isQuery) return "var(--info-fg)";
  if (line.status === "divergence") return "var(--danger-fg)";
  if (line.status === "missing") return "var(--warning-fg)";
  if (isInc && hoveredId === line.from) return "var(--l2-bar)";
  return "var(--c4-bar)";
}

function resolveC4LineStrokeWidth(
  status: C4ContractStatus,
  isQuery: boolean,
  isInc: boolean,
): number {
  if (isQuery) return 2.4;
  if (isInc) return status === "divergence" ? 2.2 : 2;
  if (status === "divergence") return 1.6;
  if (status === "missing" || status === "verified") return 1.35;
  return 1.15;
}

function resolveC4LineStrokeOpacity(
  status: C4ContractStatus,
  dimmed: boolean,
  isInc: boolean,
): number {
  if (dimmed) return 0.08;
  if (isInc) return status === "divergence" ? 0.92 : 0.88;
  if (status === "divergence") return 0.72;
  if (status === "missing") return 0.55;
  if (status === "verified") return 0.42;
  if (status === "runtime") return 0.24;
  return 0.28;
}

function resolveC4LineDashArray(status: C4ContractStatus): string | undefined {
  if (status === "divergence" || status === "missing") return "4 3";
  if (status === "runtime") return "5 4";
  return undefined;
}

export function resolveC4LineVisualStyle(
  line: C4MapLine,
  hoveredId: string | null,
  highlightedLineKeys: ReadonlySet<string> | null,
  isRouteHighlight: boolean,
): C4LineVisualStyle {
  const isQuery = Boolean(highlightedLineKeys?.has(line.key));
  const isInc = hoveredId
    ? line.from === hoveredId || line.to === hoveredId
    : isQuery;
  const dimmed = Boolean((hoveredId || highlightedLineKeys) && !isInc);
  return {
    stroke: resolveC4LineStroke(
      line,
      hoveredId,
      isQuery,
      isInc,
      isRouteHighlight,
    ),
    strokeWidth: resolveC4LineStrokeWidth(line.status, isQuery, isInc),
    strokeOpacity: resolveC4LineStrokeOpacity(line.status, dimmed, isInc),
    strokeDasharray: resolveC4LineDashArray(line.status),
  };
}

export function computeConnectedC4Nodes(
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
  for (const edge of graph?.edgesById.values() ?? []) {
    if (edge.kind !== "c4_divergence") continue;
    const from = edge.from.replace(/^c4:/, "");
    const to = edge.to.replace(/^c4:/, "");
    if (from === hoveredId) set.add(to);
    if (to === hoveredId) set.add(from);
  }
  return set;
}

export function resolveActiveC4NodeSet(params: {
  hoveredId: string | null;
  relations: { from: string; to: string; label: string }[];
  graph: RealityGraph | undefined;
  routeActive: boolean;
  routeResult: RouteProbeResult | null;
  selectedId: string | null;
  reachMode: C4ReachMode;
  reachResult: ReachabilityResult | null;
}): Set<string> | null {
  if (params.hoveredId) {
    return computeConnectedC4Nodes(
      params.hoveredId,
      params.relations,
      params.graph,
    );
  }
  if (params.routeActive && params.routeResult?.found) {
    return new Set(
      params.routeResult.nodePath.map((gid) => gid.replace(/^c4:/, "")),
    );
  }
  if (params.selectedId && params.reachMode !== "all" && params.reachResult) {
    return new Set(
      Array.from(params.reachResult.nodeIds, (gid) => gid.replace(/^c4:/, "")),
    );
  }
  return null;
}

export function resolveHighlightedC4LineKeys(params: {
  routeActive: boolean;
  routeResult: RouteProbeResult | null;
  selectedId: string | null;
  reachMode: C4ReachMode;
  reachResult: ReachabilityResult | null;
  lines: C4MapLine[];
}): Set<string> | null {
  if (params.routeActive && params.routeResult?.found) {
    return collectRouteEdgeMatches(
      params.routeResult.nodePath,
      params.lines.map((l) => ({ id: l.key, from: l.from, to: l.to })),
      true,
    );
  }
  if (!params.selectedId || params.reachMode === "all" || !params.reachResult) {
    return null;
  }
  const keys = new Set<string>();
  for (const line of params.lines) {
    const depId = `c4:${line.from}--c4_depends_on-->c4:${line.to}`;
    const divId = `c4:${line.from}--c4_divergence-->c4:${line.to}`;
    if (params.reachResult.edgeIds.has(depId) || params.reachResult.edgeIds.has(divId)) {
      keys.add(line.key);
    }
  }
  return keys;
}
