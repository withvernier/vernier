import {
  clamp,
  matchesHoverSet,
  resolveGutterEndpoints,
} from "@/features/desk/flow-geometry";
import { sheetKindToTone, sheetClusterCode } from "./flow-dom-measure";
import type { DeskFlowLinesProps, FlowWireInput } from "./flow-types";
import type { FlowMeasurement } from "./measure-flow";

/**
 * Route open-sheet connections strictly through open gutters (`allowOverlapArch: false`)
 * using scroll-invariant architectural header ports (`y = top + 24px`).
 * Keeps wires locked to sheet borders during vertical reading with zero scroll drift
 * and eliminates roof-jumping sky arches over stacked spines.
 */
export function routeSheetWires({
  focusedSheetId,
  pushWireIfValid,
  measurement,
}: {
  focusedSheetId: DeskFlowLinesProps["focusedSheetId"];
  pushWireIfValid: (wire: FlowWireInput) => void;
  measurement: Pick<
    FlowMeasurement,
    "measuredSheets" | "sheetBounds" | "activeHoverIds"
  >;
}) {
  const routes = {
    measuredSheets: measurement.measuredSheets,
    activeHoverIds: measurement.activeHoverIds,
    focusedSheetId,
    pushWireIfValid,
  };
  routeStreamConnections(routes);
  routeSiblingConnections(routes);
}

type SheetRouteArgs = Pick<
  FlowMeasurement,
  "measuredSheets" | "activeHoverIds"
> & {
  focusedSheetId: string;
  pushWireIfValid: (wire: FlowWireInput) => void;
};

function routeStreamConnections({
  measuredSheets,
  activeHoverIds,
  focusedSheetId,
  pushWireIfValid,
}: SheetRouteArgs) {
  const streamMeasure = measuredSheets.find((m) => m.sheet.kind === "stream");
  if (!streamMeasure) return;

  const streamScrollEl = !streamMeasure.collapsed
    ? streamMeasure.el.querySelector<HTMLElement>("[data-stream-scroll]")
    : null;
  const streamViewportRect = streamScrollEl
    ? streamScrollEl.getBoundingClientRect()
    : streamMeasure.rect;

  for (const target of measuredSheets) {
    if (target.sheet.kind !== "entity" || target.idx === streamMeasure.idx)
      continue;

    const endpoints = resolveGutterEndpoints(streamMeasure.rect, target.rect);
    const headerFallbackY = clamp(
      streamMeasure.rect.top + 24,
      streamMeasure.rect.top + 18,
      streamMeasure.rect.bottom - 18,
    );

    let y1Viewport = headerFallbackY;
    let srcPortId = `port:hdr-out:${streamMeasure.sheet.id}`;

    if (!streamMeasure.collapsed && target.sheet.code) {
      const escapedCode =
        typeof CSS !== "undefined" && typeof CSS.escape === "function"
          ? CSS.escape(target.sheet.code)
          : target.sheet.code.replace(/"/g, '\\"');
      const rowEl = streamMeasure.el.querySelector<HTMLElement>(
        `[data-flow-stream-card="${escapedCode}"]`,
      );
      if (rowEl) {
        const rowRect = rowEl.getBoundingClientRect();
        if (rowRect.height > 4) {
          const rowMidY = rowRect.top + rowRect.height / 2;
          const visibleTop = Math.max(streamMeasure.rect.top + 18, streamViewportRect.top + 6);
          const visibleBottom = Math.min(streamMeasure.rect.bottom - 18, streamViewportRect.bottom - 6);
          if (rowMidY >= visibleTop && rowMidY <= visibleBottom) {
            y1Viewport = rowMidY;
            srcPortId = `port:stream-row:${target.sheet.code}`;
          }
        }
      }
    }

    const y2Viewport = clamp(
      target.rect.top + 24,
      target.rect.top + 18,
      target.rect.bottom - 18,
    );

    const isIlluminated = matchesHoverSet(activeHoverIds, [
      target.sheet.id,
      target.sheet.code,
    ]);
    const isFocused = focusedSheetId === target.sheet.id;

    pushWireIfValid({
      id: `wire:stream->${target.sheet.id}`,
      kind: "stream-entity",
      tone: isFocused || isIlluminated ? "l1" : "neutral",
      dashed: false,
      sourceSheet: streamMeasure,
      targetSheet: target,
      targetSheetIdx: target.idx,
      x1Viewport: endpoints.x1Viewport,
      y1Viewport,
      x2Viewport: endpoints.x2Viewport,
      y2Viewport,
      gap: endpoints.gap,
      isIlluminated,
      isFocused,
      allowOverlapArch: false,
      srcPortId,
      tgtPortId: endpoints.reversed
        ? `port:hdr-out:${target.sheet.id}`
        : `port:hdr-in:${target.sheet.id}`,
    });
  }
}

function routeSiblingConnections({
  measuredSheets,
  activeHoverIds,
  focusedSheetId,
  pushWireIfValid,
}: SheetRouteArgs) {
  const emittedSiblingPairs = new Set<string>();
  for (const source of measuredSheets) {
    const sourceCode = sheetClusterCode(source.sheet);

    for (const target of measuredSheets) {
      if (target.idx === source.idx || target.sheet.kind === "stream") continue;
      if (source.sheet.kind === "stream" && target.sheet.kind === "entity")
        continue;

      const pairKey =
        source.sheet.id < target.sheet.id
          ? `${source.sheet.id}|${target.sheet.id}`
          : `${target.sheet.id}|${source.sheet.id}`;
      if (emittedSiblingPairs.has(pairKey)) continue;

      const targetCode = sheetClusterCode(target.sheet);
      const isSameCluster = Boolean(
        sourceCode && targetCode && sourceCode === targetCode,
      );
      const isTargetChildOfSource =
        target.sheet.fromSheetId === source.sheet.id;
      const isSourceChildOfTarget =
        source.sheet.fromSheetId === target.sheet.id;

      if (isSourceChildOfTarget && !isTargetChildOfSource) continue;
      if (!isSameCluster && !isTargetChildOfSource) continue;
      if (
        isSameCluster &&
        !isTargetChildOfSource &&
        source.sheet.kind !== "entity" &&
        target.sheet.kind === "entity"
      ) {
        continue;
      }
      emittedSiblingPairs.add(pairKey);

      const y1Viewport = clamp(
        source.rect.top + 24,
        source.rect.top + 18,
        source.rect.bottom - 18,
      );
      const y2Viewport = clamp(
        target.rect.top + 24,
        target.rect.top + 18,
        target.rect.bottom - 18,
      );

      const isIlluminated = matchesHoverSet(activeHoverIds, [
        target.sheet.id,
        target.sheet.kind === "doc" ? `doc:${target.sheet.docQuery}` : null,
        target.sheet.kind === "c4" ? `c4:${target.sheet.nodeId}` : null,
      ]);
      const isFocused =
        focusedSheetId === target.sheet.id ||
        focusedSheetId === source.sheet.id;

      const endpoints = resolveGutterEndpoints(source.rect, target.rect);

      pushWireIfValid({
        id: `wire:${source.sheet.id}->${target.sheet.id}`,
        kind: "sheet-sibling",
        tone: sheetKindToTone(target.sheet.kind),
        dashed: false,
        sourceSheet: source,
        targetSheet: target,
        targetSheetIdx: target.idx,
        x1Viewport: endpoints.x1Viewport,
        y1Viewport,
        x2Viewport: endpoints.x2Viewport,
        y2Viewport,
        gap: endpoints.gap,
        isIlluminated,
        isFocused,
        allowOverlapArch: false,
        srcPortId: endpoints.reversed
          ? `port:hdr-in:${source.sheet.id}`
          : `port:hdr-out:${source.sheet.id}`,
        tgtPortId: endpoints.reversed
          ? `port:hdr-out:${target.sheet.id}`
          : `port:hdr-in:${target.sheet.id}`,
      });
    }
  }
}
