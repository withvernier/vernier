import type { GraphNode, LayoutEdge } from "@/lib/reality-graph";

export const CARD_HALF_W = 93;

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

export function edgeToneColor(edge: LayoutEdge, isRouteEdge?: boolean): string {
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
      const bow = Math.min(
        Math.max(18, Math.min(34, sceneWidth - sx - 6)),
        18 + Math.abs(dy) * 0.06,
      );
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
