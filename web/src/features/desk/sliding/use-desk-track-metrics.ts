import * as React from "react";
import { defaultSheetWidth, SPINE_WIDTH, SHEET_GAP, GHOST_CHANNEL, TRACK_PAD, EXPANDED_SPINE_STEP } from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskPointerState } from "./use-desk-pointer";
import type { DeskTrackState } from "./use-desk-track";
import type { DeskConnectionsState } from "./use-desk-connections";

export function useDeskTrackMetrics({
  sheets,
  customWidths,
  collapsedIds,
  setShowAllConnections,
  setShowArchivedConnections,
  trackWidth,
  stickyLefts,
  ghostContext,
}: Pick<SlidingDeskProps, "sheets"> & Pick<
  DeskPointerState,
     | "customWidths" | "collapsedIds" | "setShowAllConnections"
     | "setShowArchivedConnections" | "trackWidth"
> & Pick<DeskTrackState, "stickyLefts"> & Pick<DeskConnectionsState, "ghostContext">) {
  const usedDeskWidth = React.useMemo(() => {
    let sum = TRACK_PAD * 2;
    for (let i = 0; i < sheets.length; i++) {
      const s = sheets[i];
      const w = collapsedIds.has(s.id)
        ? SPINE_WIDTH
        : customWidths[s.id] ?? defaultSheetWidth(s.kind);
      sum += w + (i > 0 ? SHEET_GAP : 0);
    }
    return sum;
  }, [sheets, collapsedIds, customWidths]);

  React.useEffect(() => {
    setShowAllConnections(false);
    setShowArchivedConnections(false);
  }, [ghostContext.key, setShowAllConnections, setShowArchivedConnections]);

  const isAnySheetExpanded = sheets.some((s) => !collapsedIds.has(s.id));
  void isAnySheetExpanded;
  const showGhostColumn =
    ghostContext.items.length > 0 ||
    ghostContext.archived.count > 0 ||
    ghostContext.hasGraphAnchor;
  // Enable consistent sticky spines & scroll-to-tuck whenever 2+ sheets are expanded
  // (works identically with 2 sheets or 6 sheets — no sudden threshold only on the 3rd sheet!)
  const expandedCount = sheets.reduce((n, s) => n + (collapsedIds.has(s.id) ? 0 : 1), 0);
  const trackOverflows =
    expandedCount >= 2 || usedDeskWidth + (showGhostColumn ? 286 + GHOST_CHANNEL : 0) > trackWidth;
  const { rightRunwayW } = React.useMemo(() => {
    if (sheets.length === 0) return { rightRunwayW: 0 };
    const lastIdx = sheets.length - 1;
    const lastLeft = stickyLefts[lastIdx] ?? lastIdx * EXPANDED_SPINE_STEP;
    const lastSheet = sheets[lastIdx];
    const lastW = collapsedIds.has(lastSheet.id)
      ? SPINE_WIDTH
      : Math.min(
          customWidths[lastSheet.id] ?? defaultSheetWidth(lastSheet.kind),
          Math.max(320, trackWidth - (lastSheet.kind === "stream" ? 32 : 72)),
        );
    const ghostW = showGhostColumn ? 286 + GHOST_CHANNEL : 0;
    const runway = trackOverflows
      ? Math.max(0, trackWidth - (TRACK_PAD + lastLeft + lastW + ghostW + TRACK_PAD))
      : 0;
    return { rightRunwayW: runway };
  }, [trackOverflows, sheets, stickyLefts, collapsedIds, customWidths, trackWidth, showGhostColumn]);

  return {
    showGhostColumn,
    rightRunwayW,
  };
}

export type DeskTrackMetricsState = ReturnType<typeof useDeskTrackMetrics>;
