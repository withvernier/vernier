export type FlowTone =
  | "c4"
  | "l1"
  | "l2"
  | "l3"
  | "l4"
  | "danger"
  | "warning"
  | "success"
  | "neutral";

export interface SheetHorizontalBounds {
  idx: number;
  left: number;
  right: number;
  visibleRight: number;
  dragging: boolean;
}

export interface GutterEndpoints {
  /** Viewport X of the source border where the wire starts. */
  x1Viewport: number;
  /** Viewport X of the target border where the wire ends. */
  x2Viewport: number;
  /** Signed horizontal gap between the facing borders (positive = open gutter). */
  gap: number;
  /** True when the target sheet sits to the left of the source sheet. */
  reversed: boolean;
}

export interface HorizontalSpan {
  left: number;
  right: number;
}

export interface GhostHoverTarget {
  id: string;
  targetId: string | null;
}

export const MIN_ARCH_APEX_Y = 4;
export const ARCH_STAGGER_STEP_PX = 8;

export function clamp(v: number, min: number, max: number): number {
  if (min > max) return (min + max) / 2;
  return Math.max(min, Math.min(max, v));
}

export function round1(n: number): number {
  return Math.round(n * 10) / 10;
}

export function toneToCssVar(tone: FlowTone): string {
  switch (tone) {
    case "c4":
      return "var(--c4-bar)";
    case "l1":
      return "var(--l1-bar)";
    case "l2":
      return "var(--l2-bar)";
    case "l3":
      return "var(--l3-bar)";
    case "l4":
      return "var(--l4-bar)";
    case "danger":
      return "var(--danger-fg)";
    case "warning":
      return "var(--warning-fg)";
    case "success":
      return "var(--success-fg)";
    default:
      return "var(--foreground-secondary)";
  }
}

export function parseGhostTone(raw: string | undefined, ghostId: string): FlowTone {
  if (
    raw === "c4" ||
    raw === "l1" ||
    raw === "l2" ||
    raw === "l3" ||
    raw === "l4" ||
    raw === "danger" ||
    raw === "warning" ||
    raw === "success" ||
    raw === "neutral"
  ) {
    return raw;
  }
  const lower = ghostId.toLowerCase();
  if (lower.includes("contradicts")) return "danger";
  if (lower.includes("supports")) return "success";
  if (lower.startsWith("ghost-c4-") || lower.startsWith("c4:")) return "c4";
  if (lower.startsWith("ghost-diff-") || lower.startsWith("diff:")) return "l1";
  if (
    lower.startsWith("ghost-spec-") ||
    lower.startsWith("spec:") ||
    lower.startsWith("ghost-doc-") ||
    lower.startsWith("doc:")
  ) {
    return "l2";
  }
  return "neutral";
}

/** Derive a canonical target ID (e.g. `diff:VRN-12`, `entity:VRN-12`, `doc:adr-001`) from a ghost card ID. */
export function inferGhostTargetId(ghostId: string, explicitTarget?: string): string | null {
  if (explicitTarget) return explicitTarget;
  if (ghostId.startsWith("ghost-c4-")) return `c4:${ghostId.slice("ghost-c4-".length)}`;
  if (ghostId.startsWith("ghost-diff-")) return `diff:${ghostId.slice("ghost-diff-".length)}`;
  if (ghostId.startsWith("ghost-spec-")) return `spec:${ghostId.slice("ghost-spec-".length)}`;
  if (ghostId.startsWith("ghost-task-")) return `entity:${ghostId.slice("ghost-task-".length)}`;
  if (ghostId.startsWith("ghost-doc-")) return `doc:${ghostId.slice("ghost-doc-".length).toLowerCase()}`;
  return null;
}

/**
 * Expand the active hovered target ID across ghost IDs and their canonical `targetId`s
 * so hovering a ghost card resonates with any matching sheet wire (and vice versa).
 */
export function expandHoveredTargetIds(
  hoveredTargetId: string | null,
  ghosts: readonly GhostHoverTarget[],
): Set<string> {
  const active = new Set<string>();
  if (!hoveredTargetId) return active;

  const base = hoveredTargetId.toLowerCase();
  active.add(base);
  if (base.startsWith("entity:")) {
    active.add(base.slice("entity:".length));
  }

  for (const ghost of ghosts) {
    const gid = ghost.id.toLowerCase();
    const tid = ghost.targetId?.toLowerCase() ?? null;
    const entityCode = tid?.startsWith("entity:") ? tid.slice("entity:".length) : null;
    if (
      active.has(gid) ||
      (tid && active.has(tid)) ||
      (entityCode && active.has(entityCode))
    ) {
      active.add(gid);
      if (tid) active.add(tid);
      if (entityCode) active.add(entityCode);
    }
  }

  return active;
}

export function matchesHoverSet(
  activeHoverIds: ReadonlySet<string>,
  matchIds: readonly (string | null | undefined)[],
): boolean {
  if (activeHoverIds.size === 0) return false;
  for (const id of matchIds) {
    if (!id) continue;
    if (activeHoverIds.has(id.toLowerCase())) return true;
  }
  return false;
}

/**
 * Compute each sheet's visible right edge under sticky paper-deck stacking and drag lift.
 * - Non-dragging sheets are clamped by subsequent non-dragging sheets (so dragging a neighbor
 *   never exposes a tucked 640px sheet tail as a bogus mask cutout erasing neighbor gutter wires).
 * - If a dragging sheet fully covers a non-dragging sheet's right tail (`other.left >= cur.left && other.right >= visibleRight`),
 *   we also clamp the non-dragging sheet's visibleRight at `other.left + 2`.
 * - The actively dragging sheet itself lifts above all others (`zIndex: 38`) unclipped, so its
 *   visibleRight matches its real rendered right edge.
 */
export function computeVisibleRightEdges(
  sheets: readonly { left: number; right: number; dragging: boolean }[],
): number[] {
  const visibleRights = sheets.map((s) => s.right);

  for (let i = 0; i < sheets.length; i++) {
    const cur = sheets[i];
    if (cur.dragging) {
      visibleRights[i] = cur.right;
      continue;
    }

    let minRight = cur.right;
    for (let j = i + 1; j < sheets.length; j++) {
      const other = sheets[j];
      if (other.dragging) continue;
      minRight = Math.min(minRight, other.left + 2);
    }

    for (let j = 0; j < sheets.length; j++) {
      if (j === i) continue;
      const other = sheets[j];
      if (!other.dragging) continue;
      if (other.left >= cur.left && other.right >= minRight) {
        minRight = Math.min(minRight, other.left + 2);
      }
    }

    visibleRights[i] = Math.max(cur.left, minRight);
  }

  return visibleRights;
}

export function isBorderOccluded(
  xViewport: number,
  ownerSheetIdx: number,
  sheets: readonly SheetHorizontalBounds[],
): boolean {
  const owner = sheets.find((s) => s.idx === ownerSheetIdx);
  if (owner?.dragging) return false;
  // Higher-index sheets have higher z-index in sticky stacking; a dragging sheet sits above all others.
  for (const other of sheets) {
    if (other.idx === ownerSheetIdx) continue;
    if (!other.dragging && other.idx <= ownerSheetIdx) continue;
    if (other.left <= xViewport + 1 && other.visibleRight >= xViewport - 1) {
      return true;
    }
  }
  return false;
}

export function hasObstructingSheetBetween(
  sourceIdx: number,
  targetIdx: number,
  xMin: number,
  xMax: number,
  sheets: readonly SheetHorizontalBounds[],
): boolean {
  for (const other of sheets) {
    if (other.idx === sourceIdx || other.idx === targetIdx) continue;
    if (other.visibleRight > xMin + 2 && other.left < xMax - 2) {
      return true;
    }
  }
  return false;
}

/**
 * Resolve horizontal gutter endpoints between two sheets, supporting both normal left-to-right
 * order (`source.left <= target.left`) and reordered right-to-left order (`source.left > target.left`).
 */
export function resolveGutterEndpoints(
  source: { left: number; right: number },
  target: { left: number; right: number },
): GutterEndpoints {
  if (source.left > target.left) {
    return {
      x1Viewport: source.left,
      x2Viewport: target.right,
      gap: source.left - target.right,
      reversed: true,
    };
  }
  return {
    x1Viewport: source.right,
    x2Viewport: target.left,
    gap: target.left - source.right,
    reversed: false,
  };
}

export function selectWireRouteMode(params: {
  sourceIdx: number;
  targetIdx?: number;
  x1Viewport: number;
  x2Viewport: number;
  gap: number;
  allowOverlapArch: boolean;
  hasTargetSheet: boolean;
  prevMode?: "gutter" | "arch";
  sheets: readonly SheetHorizontalBounds[];
}): "gutter" | "arch" | "none" {
  const {
    sourceIdx,
    targetIdx,
    x1Viewport,
    x2Viewport,
    gap,
    allowOverlapArch,
    hasTargetSheet,
    prevMode,
    sheets,
  } = params;

  const sourceOccluded = isBorderOccluded(x1Viewport, sourceIdx, sheets);
  const targetOccluded =
    hasTargetSheet &&
    targetIdx !== undefined &&
    isBorderOccluded(x2Viewport, targetIdx, sheets);
  const obstructed = hasObstructingSheetBetween(
    sourceIdx,
    targetIdx ?? -1,
    Math.min(x1Viewport, x2Viewport),
    Math.max(x1Viewport, x2Viewport),
    sheets,
  );

  // Asymmetric hysteresis band (12px / 22px) prevents 60Hz chatter at the gutter <-> arch boundary.
  const minGutterGap = allowOverlapArch
    ? prevMode === "arch"
      ? 22
      : 12
    : 14;

  if (gap > minGutterGap && !sourceOccluded && !targetOccluded && !obstructed) {
    return "gutter";
  }

  if (allowOverlapArch && hasTargetSheet) {
    return "arch";
  }

  return "none";
}

/**
 * Build a strictly x-monotonic cubic Bezier path between (x1, y1) and (x2, y2).
 * Supports both left-to-right (x2 >= x1) and right-to-left (x1 > x2, reordered sheets).
 * Because control-point offset c <= 0.56 * |dx| < |dx|, x(t) NEVER leaves [min(x1,x2), max(x1,x2)].
 */
export function buildBezierPath(x1: number, y1: number, x2: number, y2: number): string {
  const dx = x2 - x1;
  const dist = Math.abs(dx);
  const dir = dx >= 0 ? 1 : -1;
  const c = Math.min(dist * 0.56, 72);
  const cx1 = round1(x1 + dir * c);
  const cx2 = round1(x2 - dir * c);
  return `M ${round1(x1)} ${round1(y1)} C ${cx1} ${round1(y1)}, ${cx2} ${round1(y2)}, ${round1(x2)} ${round1(y2)}`;
}

/**
 * Sculptural organic S-curve for Ghost Connection Cards:
 * Leaves the source sheet cleanly horizontally and arrives tangentially into each card's
 * left socket with zero muddy stacked vertical bus bars.
 */
export function buildTrunkBranchPath(x1: number, y1: number, x2: number, y2: number): string {
  const dx = Math.max(0, x2 - x1);
  if (dx < 20) {
    return buildBezierPath(x1, y1, x2, y2);
  }
  const c1 = round1(Math.min(dx * 0.56, 46));
  const c2 = round1(Math.min(dx * 0.52, 42));
  return `M ${round1(x1)} ${round1(y1)} C ${round1(x1 + c1)} ${round1(y1)}, ${round1(x2 - c2)} ${round1(y2)}, ${round1(x2)} ${round1(y2)}`;
}

/**
 * Compute the top-corridor arch apex Y, clamped strictly to >= 4px so the 5.5px stroke halo
 * (half-width 2.75px) is never clipped at y = 0.
 */
export function computeOverlapArchApexY(
  y1: number,
  y2: number,
  spanCount: number,
): number {
  const baseTop = Math.min(y1, y2);
  const desiredLift = 8.5 + Math.min(Math.max(spanCount - 1, 0), 3) * 2.2;
  return round1(Math.max(MIN_ARCH_APEX_Y, baseTop - desiredLift));
}

/**
 * Compute the container-local X anchor for an overlap arch leaving a source sheet.
 * Staggers concurrent arches from the same source sheet by +8px per arch while remaining
 * within the sheet's visible top edge.
 */
export function computeStaggeredArchSourceX(
  sheetLeftLocal: number,
  sheetVisibleWidth: number,
  archIndexForSource: number,
): number {
  const baseOffset = Math.min(20, sheetVisibleWidth / 2);
  const maxOffset = Math.max(baseOffset, sheetVisibleWidth - 10);
  const staggeredOffset = baseOffset + Math.max(0, archIndexForSource) * ARCH_STAGGER_STEP_PX;
  return round1(sheetLeftLocal + Math.min(staggeredOffset, maxOffset));
}

/**
 * Architectural Top-Corridor Overlap Arch:
 * Routes a silky cubic Bezier arch through the top dot-grid sky above overlapping/stacked sheets
 * (ZERO text occlusion!), preserving visible connections even when sheets tuck or reorder.
 */
export function buildOverlapArchPath(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  spanCount: number,
): string {
  const dx = x2 - x1;
  const dist = Math.abs(dx);
  const apexY = computeOverlapArchApexY(y1, y2, spanCount);
  const cOff = round1(Math.min(dist * 0.26, 48));
  const dir = dx >= 0 ? 1 : -1;
  const cx1 = round1(x1 + dir * cOff);
  const cx2 = round1(x2 - dir * cOff);
  return `M ${round1(x1)} ${round1(y1)} C ${cx1} ${apexY}, ${cx2} ${apexY}, ${round1(x2)} ${round1(y2)}`;
}

/**
 * Gate `wire:ghost-arch` and `wire:ghost-stem` on at least one measured ghost card overlapping
 * the horizontal viewport `[0, viewportWidth + 4]` AND the hub X staying within `[-16, viewportWidth + 16]`.
 * Prevents scrolling left from leaving a sky-arch shooting off the right edge into empty space.
 */
export function shouldRenderGhostHub(
  ghostSpansLocal: readonly HorizontalSpan[],
  hubXLocal: number,
  viewportWidth: number,
): boolean {
  if (viewportWidth <= 0) return false;
  if (hubXLocal < -16 || hubXLocal > viewportWidth + 16) return false;
  return ghostSpansLocal.some(
    (span) => span.right >= 0 && span.left <= viewportWidth + 4,
  );
}
