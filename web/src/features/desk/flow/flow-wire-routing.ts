import {
  clamp,
  computeStaggeredArchSourceX,
  selectWireRouteMode,
  type SheetHorizontalBounds,
} from "@/features/desk/flow-geometry";
import type { FlowWireInput, RawFlowWire, SheetMeasure } from "./flow-types";

type WireMode = "gutter" | "arch";

export function createFlowWireRouting(
  containerRect: DOMRect,
  sheetBounds: SheetHorizontalBounds[],
  prevWireModes: Map<string, WireMode>,
) {
  const rawWires: RawFlowWire[] = [];
  const activeModeIds = new Set<string>();
  const archCountBySourceId = new Map<string, number>();

  function pushWireIfValid(args: FlowWireInput) {
    const gap = args.gap ?? args.x2Viewport - args.x1Viewport;
    const mode = selectWireRouteMode({
      sourceIdx: args.sourceSheet.idx,
      targetIdx: args.targetSheet?.idx ?? args.targetSheetIdx,
      x1Viewport: args.x1Viewport,
      x2Viewport: args.x2Viewport,
      gap,
      allowOverlapArch: args.allowOverlapArch,
      hasTargetSheet: Boolean(args.targetSheet),
      prevMode: prevWireModes.get(args.id),
      sheets: sheetBounds,
    });

    let wire: RawFlowWire | undefined;
    if (mode === "gutter") {
      wire = buildGutterWire(args, gap, containerRect);
    } else if (mode === "arch" && args.targetSheet) {
      const sourceId = args.sourceSheet.sheet.id;
      const archIdx = archCountBySourceId.get(sourceId) ?? 0;
      wire = buildArchWire(args, args.targetSheet, archIdx, containerRect);
      if (wire) archCountBySourceId.set(sourceId, archIdx + 1);
    }
    if (!wire) return;
    prevWireModes.set(args.id, wire.isArch ? "arch" : "gutter");
    activeModeIds.add(args.id);
    rawWires.push(wire);
  }

  function pruneModes() {
    for (const id of prevWireModes.keys()) {
      if (!activeModeIds.has(id)) prevWireModes.delete(id);
    }
  }

  return { rawWires, archCountBySourceId, pushWireIfValid, pruneModes };
}

function wireMetadata(args: FlowWireInput) {
  return {
    id: args.id,
    kind: args.kind,
    tone: args.tone,
    dashed: args.dashed,
    staggerIndex: args.staggerIndex ?? 0,
    sourceSheetIdx: args.sourceSheet.idx,
    targetSheetIdx: args.targetSheetIdx,
    isIlluminated: args.isIlluminated,
    isFocused: args.isFocused,
  };
}

function buildGutterWire(
  args: FlowWireInput,
  gap: number,
  containerRect: DOMRect,
): RawFlowWire | undefined {
  const x1 = args.x1Viewport - containerRect.left;
  const x2 = args.x2Viewport - containerRect.left;
  if (Math.max(x1, x2) < -4 || Math.min(x1, x2) > containerRect.width + 4)
    return;

  const y1 = args.y1Viewport - containerRect.top;
  const y2 = args.y2Viewport - containerRect.top;
  const bottom = containerRect.height + 8;
  if ((y1 < -8 && y2 < -8) || (y1 > bottom && y2 > bottom)) return;

  const gutterFade = args.allowOverlapArch
    ? clamp((gap - 10) / 16, 0.32, 1)
    : 1;
  return {
    ...wireMetadata(args),
    isArch: false,
    spanCount: 1,
    geomOpacity: gutterFade * (args.geomOpacity ?? 1),
    srcPortId: args.srcPortId,
    tgtPortId: args.tgtPortId,
    x1,
    y1,
    x2,
    y2,
  };
}

function buildArchWire(
  args: FlowWireInput,
  target: SheetMeasure,
  archIdx: number,
  containerRect: DOMRect,
): RawFlowWire | undefined {
  const source = args.sourceSheet;
  const srcVisW = Math.max(0, source.visibleRight - source.rect.left);
  const tgtVisW = Math.max(0, target.visibleRight - target.rect.left);
  if (srcVisW < 10 || tgtVisW < 10) return;

  const x1 = computeStaggeredArchSourceX(
    source.rect.left - containerRect.left,
    srcVisW,
    archIdx,
  );
  const y1 = source.rect.top - containerRect.top;
  const x2 = target.rect.left + Math.min(20, tgtVisW / 2) - containerRect.left;
  const y2 = target.rect.top - containerRect.top;

  const dist = Math.abs(x2 - x1);
  if (dist < 12) return;
  if (Math.max(x1, x2) < -4 || Math.min(x1, x2) > containerRect.width + 4)
    return;

  return {
    ...wireMetadata(args),
    isArch: true,
    spanCount: Math.max(1, Math.abs(args.targetSheetIdx - source.idx)),
    geomOpacity: clamp((dist - 10) / 22, 0.35, 1),
    srcPortId: `port:arch:${source.sheet.id}:${archIdx}`,
    tgtPortId: `port:arch:${target.sheet.id}`,
    x1,
    y1,
    x2,
    y2,
  };
}
