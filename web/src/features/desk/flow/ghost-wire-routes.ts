import {
  clamp,
  hasObstructingSheetBetween,
  isBorderOccluded,
  matchesHoverSet,
} from "@/features/desk/flow-geometry";
import type {
  DeskFlowLinesProps,
  RawFlowWire,
  FlowWireInput,
} from "./flow-types";
import type { FlowMeasurement } from "./measure-flow";

/**
 * Route direct gutter fan-out curves from the adjacent anchor sheet's right border
 * into visible ConnectionsRail cards.
 * - Never draws roof-jumping sky arches or vertical hook stems over intervening sheets.
 * - Detaches cards cleanly as their vertical center crosses the scroll viewport edge,
 *   fading opacity smoothly across the 24px edge zone so ports never stick to clipped borders.
 */
export function routeGhostWires({
  containerRect,
  ghostAnchorSheetId,
  pushWireIfValid,
  measurement,
}: {
  containerRect: DOMRect;
  width: number;
  height: number;
  ghostAnchorSheetId: DeskFlowLinesProps["ghostAnchorSheetId"];
  rawWires: RawFlowWire[];
  archCountBySourceId: Map<string, number>;
  pushWireIfValid: (wire: FlowWireInput) => void;
  measurement: Pick<
    FlowMeasurement,
    | "measuredSheets"
    | "sheetById"
    | "sheetBounds"
    | "ghostColumnRect"
    | "measuredGhosts"
    | "activeHoverIds"
  >;
}) {
  const {
    measuredSheets,
    sheetById,
    sheetBounds,
    ghostColumnRect,
    measuredGhosts,
    activeHoverIds,
  } = measurement;

  const anchorMeasure =
    (ghostAnchorSheetId ? sheetById.get(ghostAnchorSheetId) : undefined) ??
    measuredSheets[measuredSheets.length - 1];

  if (!anchorMeasure || measuredGhosts.length === 0) return;

  const ghostClipTop = ghostColumnRect
    ? ghostColumnRect.top
    : containerRect.top;
  const ghostClipBottom = ghostColumnRect
    ? ghostColumnRect.bottom
    : containerRect.bottom;

  const visibleGhosts = visibleGhostEndpoints(
    measuredGhosts,
    anchorMeasure.visibleRight,
    ghostClipTop,
    ghostClipBottom,
    activeHoverIds,
  );
  if (visibleGhosts.length === 0) return;

  const ghostLeftEdge = visibleGhosts[0].ghost.rect.left;
  const anchorSourceOccluded = isBorderOccluded(
    anchorMeasure.visibleRight,
    anchorMeasure.idx,
    sheetBounds,
  );
  const anchorObstructedToGhost =
    anchorSourceOccluded ||
    hasObstructingSheetBetween(
      anchorMeasure.idx,
      measuredSheets.length,
      anchorMeasure.visibleRight,
      ghostLeftEdge,
      sheetBounds,
    );

  // Do NOT draw roof-jumping pipes across intervening open sheets; the rail header already
  // names the anchor sheet and hover highlights resonate bidirectionally on tabs/spines.
  if (anchorObstructedToGhost) return;

  // Single calm architectural focal hub on the anchor sheet's right edge, centered with the visible rail cards
  const sumY = visibleGhosts.reduce((acc, item) => acc + item.y2Viewport, 0);
  const avgY = sumY / visibleGhosts.length;
  const sharedHubY = clamp(
    avgY,
    anchorMeasure.rect.top + 88,
    Math.min(anchorMeasure.rect.bottom - 88, anchorMeasure.rect.top + 260),
  );

  for (let gi = 0; gi < visibleGhosts.length; gi++) {
    const item = visibleGhosts[gi];

    pushWireIfValid({
      id: `wire:ghost:${anchorMeasure.sheet.id}->${item.ghost.id}`,
      kind: "anchor-ghost",
      tone: item.ghost.tone,
      dashed: item.ghost.tone !== "danger",
      sourceSheet: anchorMeasure,
      targetSheetIdx: measuredSheets.length,
      x1Viewport: anchorMeasure.visibleRight,
      y1Viewport: sharedHubY,
      x2Viewport: item.ghost.rect.left,
      y2Viewport: item.y2Viewport,
      geomOpacity: item.edgeOpacity,
      isIlluminated: item.isIlluminated,
      isFocused: item.ghost.tone === "danger",
      allowOverlapArch: false,
      staggerIndex: gi,
      srcPortId: `port:ghost-hub:${anchorMeasure.sheet.id}`,
      tgtPortId: `port:ghost-in:${item.ghost.id}`,
    });
  }
}

function visibleGhostEndpoints(
  measuredGhosts: FlowMeasurement["measuredGhosts"],
  anchorRight: number,
  ghostClipTop: number,
  ghostClipBottom: number,
  activeHoverIds: FlowMeasurement["activeHoverIds"],
) {
  const visibleGhosts: Array<{
    ghost: (typeof measuredGhosts)[number];
    y2Viewport: number;
    isIlluminated: boolean;
    edgeOpacity: number;
  }> = [];

  for (const ghost of measuredGhosts) {
    if (ghost.rect.left <= anchorRight + 12) continue;

    // Anchor strictly to the card's true vertical center; detach cleanly once center leaves scroll viewport
    // so ports NEVER get pinned to the fixed ConnectionsRail header or bottom edge during scroll.
    const centerY = ghost.rect.top + ghost.rect.height / 2;
    if (centerY < ghostClipTop + 4 || centerY > ghostClipBottom - 4) {
      continue;
    }

    const edgeDist = Math.min(
      centerY - ghostClipTop,
      ghostClipBottom - centerY,
    );
    const edgeOpacity = clamp(edgeDist / 24, 0.12, 1);

    const isIlluminated = matchesHoverSet(activeHoverIds, [
      ghost.id,
      ghost.targetId,
      ghost.targetId?.startsWith("entity:")
        ? ghost.targetId.slice("entity:".length)
        : null,
    ]);

    visibleGhosts.push({
      ghost,
      y2Viewport: centerY,
      isIlluminated,
      edgeOpacity,
    });
  }
  return visibleGhosts;
}
