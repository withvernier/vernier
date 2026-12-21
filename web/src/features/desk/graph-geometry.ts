import type { GraphNode, LayoutEdge } from "@/lib/reality-graph";

export const CARD_HALF_W = 93;
export const NODE_CARD_HALF_W = 102;

export type EdgeToneKey =
  | "route"
  | "conflict"
  | "spine"
  | "warning"
  | "verified"
  | "c4"
  | "l2"
  | "neutral";

export const EDGE_TONE_COLORS: Readonly<Record<EdgeToneKey, string>> = {
  route: "var(--info-fg)",
  conflict: "var(--danger-fg)",
  spine: "var(--foreground)",
  warning: "var(--warning-fg)",
  verified: "var(--success-fg)",
  c4: "var(--c4-bar)",
  l2: "var(--l2-bar)",
  neutral: "var(--foreground-secondary)",
};

export function nodeToneColor(node: GraphNode): string {
  switch (node.tone) {
    case "c4":
      return "var(--c4-bar)";
    case "l1":
      return "var(--l1-bar)";
    case "l2":
      return "var(--l2-bar)";
    case "l3":
      return "var(--l3-bar)";
    case "l4":
    case "success":
      return "var(--success-fg)";
    case "danger":
      return "var(--danger-fg)";
    default:
      return "var(--foreground-secondary)";
  }
}

export function edgeToneKey(edge: LayoutEdge, isRouteEdge?: boolean): EdgeToneKey {
  if (isRouteEdge) return "route";
  if (edge.tier === "conflict") return "conflict";
  if (edge.isSpine) return "spine";
  if (edge.edge?.c4Status === "missing") return "warning";
  if (edge.tier === "verified") return "verified";
  if (edge.edge?.kind === "c4_depends_on" || edge.edge?.kind === "touches_component") {
    return "c4";
  }
  if (
    edge.edge?.kind === "governs_component" ||
    edge.edge?.kind === "governs_capability" ||
    edge.edge?.kind === "references_adr" ||
    edge.edge?.kind === "modifies_capability"
  ) {
    return "l2";
  }
  return "neutral";
}

export function edgeToneColor(edge: LayoutEdge, isRouteEdge?: boolean): string {
  return EDGE_TONE_COLORS[edgeToneKey(edge, isRouteEdge)];
}

export function computeParallelEdgeOffsets(edges: readonly LayoutEdge[]): Map<string, number> {
  const groups = new Map<string, LayoutEdge[]>();
  for (const edge of edges) {
    const pairKey = edge.from < edge.to ? `${edge.from}|${edge.to}` : `${edge.to}|${edge.from}`;
    const list = groups.get(pairKey);
    if (list) list.push(edge);
    else groups.set(pairKey, [edge]);
  }
  const offsets = new Map<string, number>();
  for (const group of groups.values()) {
    if (group.length <= 1) {
      offsets.set(group[0].id, 0);
      continue;
    }
    const center = (group.length - 1) / 2;
    group.forEach((edge, idx) => {
      offsets.set(edge.id, (idx - center) * 20);
    });
  }
  return offsets;
}

export interface GraphBezierOptions {
  colIdx?: number;
  colCount?: number;
  sceneWidth?: number;
  curveOffset?: number;
  cardHalfW?: number;
}

export function buildGraphBezier(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  opts?: GraphBezierOptions,
): { d: string; midX: number; midY: number } {
  const halfW = opts?.cardHalfW ?? CARD_HALF_W;
  const offset = opts?.curveOffset ?? 0;
  const dx = x2 - x1;
  const dy = y2 - y1;
  if (Math.abs(dx) < 8) {
    const colIdx = opts?.colIdx;
    const colCount = opts?.colCount ?? 0;
    const sceneWidth = opts?.sceneWidth ?? 1320;
    const isLeftOuter = colIdx !== undefined ? colIdx === 0 : x1 < 240;
    const isRightOuter =
      colIdx !== undefined && colCount > 1 ? colIdx === colCount - 1 : x1 > sceneWidth - 240;
    const extraBow = Math.abs(offset) * 0.75;
    const sy = y1 + offset * 0.15;
    const ey = y2 + offset * 0.15;

    if (isLeftOuter) {
      const sx = x1 - halfW;
      const bow = Math.min(Math.max(18, Math.min(34, sx - 6)), 18 + Math.abs(dy) * 0.06) + extraBow;
      const cx = sx - bow;
      return {
        d: `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${cx.toFixed(1)} ${sy.toFixed(1)}, ${cx.toFixed(1)} ${ey.toFixed(1)}, ${sx.toFixed(1)} ${ey.toFixed(1)}`,
        midX: sx - bow * 0.75,
        midY: (sy + ey) / 2,
      };
    }
    if (isRightOuter) {
      const sx = x1 + halfW;
      const bow =
        Math.min(Math.max(18, Math.min(34, sceneWidth - sx - 6)), 18 + Math.abs(dy) * 0.06) + extraBow;
      const cx = sx + bow;
      return {
        d: `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${cx.toFixed(1)} ${sy.toFixed(1)}, ${cx.toFixed(1)} ${ey.toFixed(1)}, ${sx.toFixed(1)} ${ey.toFixed(1)}`,
        midX: sx + bow * 0.75,
        midY: (sy + ey) / 2,
      };
    }
    const sx = x1 + halfW;
    const bow = Math.min(46, 22 + Math.abs(dy) * 0.06) + extraBow;
    const cx = sx + bow;
    return {
      d: `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${cx.toFixed(1)} ${sy.toFixed(1)}, ${cx.toFixed(1)} ${ey.toFixed(1)}, ${sx.toFixed(1)} ${ey.toFixed(1)}`,
      midX: sx + bow * 0.75,
      midY: (sy + ey) / 2,
    };
  }

  const dir = dx >= 0 ? 1 : -1;
  const rawSx = x1 + dir * halfW;
  const rawEx = x2 - dir * halfW;
  const hasGutter = (rawEx - rawSx) * dir > 4;
  const sx = hasGutter ? rawSx : x1;
  const ex = hasGutter ? rawEx : x2;
  const sy = y1 + offset * 0.25;
  const ey = y2 + offset * 0.25;
  const c = Math.max(28, Math.min(Math.abs(ex - sx) * 0.48, 120));
  const cx1 = sx + dir * c;
  const cx2 = ex - dir * c;
  const cy1 = sy + offset * 0.85;
  const cy2 = ey + offset * 0.85;
  return {
    d: `M ${sx.toFixed(1)} ${sy.toFixed(1)} C ${cx1.toFixed(1)} ${cy1.toFixed(1)}, ${cx2.toFixed(1)} ${cy2.toFixed(1)}, ${ex.toFixed(1)} ${ey.toFixed(1)}`,
    midX: (sx + ex) / 2,
    midY: (sy + ey) / 2 + offset * 0.65,
  };
}
