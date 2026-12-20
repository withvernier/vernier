import * as React from "react";
import { type DeskSheet, defaultSheetWidth, SPINE_WIDTH, SHEET_GAP, TRACK_PAD, EXPANDED_SPINE_STEP } from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskPointerState } from "./use-desk-pointer";

function computeStickyLeftOffsets(
  sheets: DeskSheet[],
  collapsedIds: Set<string>,
  trackWidth: number,
): number[] {
  const n = sheets.length;
  if (n === 0) return [];
  const maxBudget = trackWidth < 860 ? 0 : Math.max(0, Math.min(190, trackWidth - 380));
  if (maxBudget <= 0) return new Array<number>(n).fill(0);

  const stepOf = (i: number) =>
    collapsedIds.has(sheets[i].id) ? SPINE_WIDTH + 6 : EXPANDED_SPINE_STEP;

  const lastStickyIdx = Math.max(0, n - 2);
  let used = 0;
  let firstKept = lastStickyIdx;
  for (let i = lastStickyIdx; i >= 0; i--) {
    const s = stepOf(i);
    if (i < lastStickyIdx && used + s > maxBudget) break;
    used += s;
    firstKept = i;
  }

  const offsets = new Array<number>(n).fill(0);
  let acc = 0;
  for (let i = firstKept; i < n; i++) {
    offsets[i] = acc;
    acc += stepOf(i);
  }
  return offsets;
}

function applyTuckedSheetClips(
  sheets: DeskSheet[],
  sheetRefs: Map<string, HTMLElement>,
  dragId: string | undefined,
) {
  // Phase 1: Batch-READ all sheet rects first
  const rects: Array<{ el: HTMLElement; rect: DOMRect; id: string } | null> = sheets.map((s) => {
    const el = sheetRefs.get(s.id);
    return el ? { el, rect: el.getBoundingClientRect(), id: s.id } : null;
  });

  // Phase 2: Diff-WRITE clipPath & data-tucked ONLY when changed
  for (let i = 0; i < rects.length; i++) {
    const cur = rects[i];
    if (!cur) continue;
    const next = i < rects.length - 1 ? rects[i + 1] : null;
    if (cur.id === dragId || !next || next.id === dragId) {
      if (cur.el.style.clipPath !== "") cur.el.style.clipPath = "";
      if (cur.el.hasAttribute("data-tucked")) cur.el.removeAttribute("data-tucked");
      continue;
    }
    const gapBetween = next.rect.left - cur.rect.left;
    const isFullyTucked = gapBetween <= EXPANDED_SPINE_STEP + 6;
    const allowedVisibleW = gapBetween + 18;
    const rightClip = Math.ceil(cur.rect.width - allowedVisibleW);
    if (rightClip > 2) {
      const nextClip = `inset(-24px ${rightClip}px -24px -24px)`;
      if (cur.el.style.clipPath !== nextClip) cur.el.style.clipPath = nextClip;
      if (isFullyTucked) {
        if (cur.el.getAttribute("data-tucked") !== "true") {
          cur.el.setAttribute("data-tucked", "true");
        }
      } else if (cur.el.hasAttribute("data-tucked")) {
        cur.el.removeAttribute("data-tucked");
      }
    } else {
      if (cur.el.style.clipPath !== "") cur.el.style.clipPath = "";
      if (cur.el.hasAttribute("data-tucked")) cur.el.removeAttribute("data-tucked");
    }
  }
}

type DeskTrackOptions = Pick<SlidingDeskProps, "sheets" | "focusedSheetId" | "focusSeq"> & Pick<
  DeskPointerState,
     | "customWidths" | "draggingSheet" | "collapsedIds" | "setCollapsedIds"
     | "collapsedIdsRef" | "customWidthsRef" | "trackWidth" | "setTrackWidth"
     | "fadeShellRef" | "trackRef" | "sheetRefs"
>;

function useTrackWidth({
  trackRef,
  setTrackWidth,
}: Pick<DeskTrackOptions, "trackRef" | "setTrackWidth">) {
  // Track available horizontal desk width for Magnetic Auto-Fold (zero half-chopped sheets!)
  React.useEffect(() => {
    const el = trackRef.current;
    if (!el) return;
    const update = () => {
      if (el.clientWidth > 0) setTrackWidth(el.clientWidth);
    };
    update();
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [trackRef, setTrackWidth]);

}

function useFocusedSheetUnfolding({
  sheets,
  focusedSheetId,
  focusSeq,
  trackWidth,
  customWidthsRef,
  setCollapsedIds,
}: Pick<
  DeskTrackOptions,
  "sheets" | "focusedSheetId" | "focusSeq" | "trackWidth" | "customWidthsRef" | "setCollapsedIds"
>) {
  // Respect user's manual fold on wide screens; on narrow viewports (< 1180px),
  // auto-collapse earlier sheets into spines so the focused sheet stays 100% unclipped.
  const lastFocusSeqRef = React.useRef<number>(-1);
  const lastSheetCountRef = React.useRef<number>(sheets.length);
  const lastNarrowRef = React.useRef<boolean>(trackWidth < 1180);

  React.useEffect(() => {
    if (sheets.length === 0) return;
    const focusedIdx = sheets.findIndex((s) => s.id === focusedSheetId);
    const activeIdx = focusedIdx >= 0 ? focusedIdx : sheets.length - 1;
    const activeId = sheets[activeIdx].id;
    const explicitFocus = focusSeq !== lastFocusSeqRef.current;
    const addedSheet = sheets.length > lastSheetCountRef.current;
    const isNarrowDesktop = trackWidth >= 768 && trackWidth < 1180;
    const enteredNarrow = isNarrowDesktop && !lastNarrowRef.current;
    lastFocusSeqRef.current = focusSeq;
    lastSheetCountRef.current = sheets.length;
    lastNarrowRef.current = isNarrowDesktop;

    setCollapsedIds((prev) => {
      const next = new Set<string>();
      for (const id of prev) {
        if (sheets.some((s) => s.id === id)) {
          next.add(id);
        }
      }
      if (explicitFocus || addedSheet || enteredNarrow) {
        next.delete(activeId);
      }
      if (isNarrowDesktop && sheets.length >= 2 && (explicitFocus || addedSheet || enteredNarrow)) {
        const curCustom = customWidthsRef.current;
        const activeW = curCustom[activeId] ?? defaultSheetWidth(sheets[activeIdx].kind);
        let used = TRACK_PAD * 2 + activeW;
        for (let i = sheets.length - 1; i >= 0; i--) {
          const s = sheets[i];
          if (s.id === activeId) continue;
          const w = next.has(s.id) ? SPINE_WIDTH : (curCustom[s.id] ?? defaultSheetWidth(s.kind));
          if (used + SHEET_GAP + w > trackWidth) {
            next.add(s.id);
            used += SHEET_GAP + SPINE_WIDTH;
          } else {
            used += SHEET_GAP + w;
          }
        }
      }
      if (next.size === prev.size && [...next].every((id) => prev.has(id))) {
        return prev;
      }
      return next;
    });
  }, [sheets, focusedSheetId, focusSeq, trackWidth, customWidthsRef, setCollapsedIds]);

}

function useStickyOffsets({
  sheets,
  collapsedIds,
  trackWidth,
}: Pick<DeskTrackOptions, "sheets" | "collapsedIds" | "trackWidth">) {
  // Architectural spatial rhythm constants:
  // - 28px dot-grid channel between open sheets (gives Bezier flow wires room to breathe!)
  // - 56px dot-grid river before Ghost Suggestion Cards (clean metro trunk-and-branch bus!)
  // - 38px tactile overlapping deck step (sheets physically layer over each other with cast shadow!)
  const stickyLefts = React.useMemo(
    () => computeStickyLeftOffsets(sheets, collapsedIds, trackWidth),
    [sheets, collapsedIds, trackWidth],
  );
  const stickyLeftsRef = React.useRef(stickyLefts);
  stickyLeftsRef.current = stickyLefts;

  return { stickyLefts, stickyLeftsRef };
}

function useFocusedSheetScroll({
  trackRef,
  sheets,
  focusedSheetId,
  focusSeq,
  trackWidth,
  collapsedIdsRef,
  customWidthsRef,
  stickyLeftsRef,
}: Pick<DeskTrackOptions, "trackRef" | "sheets" | "focusedSheetId" | "focusSeq" | "trackWidth" | "collapsedIdsRef" | "customWidthsRef"> & { stickyLeftsRef: React.RefObject<number[]> }) {
  // Flush-aligned programmatic horizontal scroll on explicit focus/open or viewport shrink:
  const scrollKeyRef = React.useRef<string>("");
  React.useEffect(() => {
    const track = trackRef.current;
    if (!track || sheets.length === 0) return;
    const widthBucket = trackWidth < 768 ? "sm" : trackWidth < 1180 ? "md" : "lg";
    const key = `${focusSeq}:${widthBucket}`;
    if (key === scrollKeyRef.current) return;

    const targetIdx = sheets.findIndex((s) => s.id === focusedSheetId);
    if (targetIdx < 0) return;

    const frame = requestAnimationFrame(() => {
      scrollKeyRef.current = key;
      if (targetIdx === 0) {
        track.scrollTo({ left: 0, behavior: "smooth" });
        return;
      }
      const gap = SHEET_GAP;
      const pad = TRACK_PAD;
      const curCollapsed = collapsedIdsRef.current;
      const curCustom = customWidthsRef.current;
      const curSticky = stickyLeftsRef.current;
      const widthOf = (i: number) => {
        const s = sheets[i];
        // Treat the target focused sheet as unfolded even if setCollapsedIds is still committing
        const isFolded = s.id !== focusedSheetId && curCollapsed.has(s.id);
        if (isFolded) return SPINE_WIDTH;
        if (track.clientWidth < 768) return Math.max(296, track.clientWidth - 24);
        return Math.min(
          curCustom[s.id] ?? defaultSheetWidth(s.kind),
          Math.max(320, track.clientWidth - (curSticky[i] ?? 0) - TRACK_PAD * 2),
        );
      };
      const naturalLefts: number[] = [];
      let cursor = pad;
      for (let i = 0; i < sheets.length; i++) {
        naturalLefts.push(cursor);
        cursor += widthOf(i) + gap;
      }

      // On compact screens (< 860px), scroll cleanly to the focused sheet's exact left edge (never half-clipped!)
      if (track.clientWidth < 860) {
        const compactLeft = Math.max(0, naturalLefts[targetIdx] - pad);
        track.scrollTo({ left: compactLeft, behavior: "smooth" });
        return;
      }

      let firstVisibleIdx = targetIdx;
      let groupWidth = widthOf(targetIdx);
      for (let i = targetIdx - 1; i >= 0; i--) {
        const nextGroupWidth = groupWidth + widthOf(i) + gap;
        const leftAllowance = (curSticky[i] ?? i * EXPANDED_SPINE_STEP) + pad;
        if (leftAllowance + nextGroupWidth + pad <= track.clientWidth) {
          firstVisibleIdx = i;
          groupWidth = nextGroupWidth;
        } else {
          break;
        }
      }

      const flushLeft =
        firstVisibleIdx === 0
          ? 0
          : Math.max(
              0,
              naturalLefts[firstVisibleIdx] -
                (curSticky[firstVisibleIdx] ?? firstVisibleIdx * EXPANDED_SPINE_STEP) -
                pad,
            );

      track.scrollTo({ left: flushLeft, behavior: "smooth" });
    });
    return () => cancelAnimationFrame(frame);
  }, [focusedSheetId, focusSeq, trackWidth, sheets, trackRef, collapsedIdsRef, customWidthsRef, stickyLeftsRef]);

}

export function observeTuckedSheetClips({
  sheets,
  draggingSheetId,
  trackRef,
  sheetRefs,
  fadeShellRef,
}: Pick<DeskTrackOptions, "sheets" | "trackRef" | "sheetRefs" | "fadeShellRef"> & { draggingSheetId?: string }) {
  const track = trackRef.current;
  if (!track) return;
  let rafId = 0;
  let settleUntil = 0;

  const updateClips = (now?: number) => {
    rafId = 0;
    applyTuckedSheetClips(sheets, sheetRefs.current, draggingSheetId);

    // Update smooth right-edge fade mask when more sheets/connections overflow to the right
    const fadeShell = fadeShellRef.current;
    if (fadeShell) {
      const hasRightOverflow =
        track.scrollWidth - track.clientWidth - track.scrollLeft > 6;
      const nextAttr = hasRightOverflow ? "true" : "false";
      if (fadeShell.dataset.fadeRight !== nextAttr) {
        fadeShell.dataset.fadeRight = nextAttr;
      }
    }

    if (now !== undefined && now < settleUntil) {
      rafId = requestAnimationFrame(updateClips);
    }
  };

  const schedule = () => {
    if (!rafId) rafId = requestAnimationFrame(() => updateClips());
  };
  const scheduleSettle = (ms = 320) => {
    settleUntil = Math.max(settleUntil, performance.now() + ms);
    if (!rafId) rafId = requestAnimationFrame(updateClips);
  };

  scheduleSettle(340);
  track.addEventListener("scroll", schedule, { passive: true });
  window.addEventListener("resize", schedule, { passive: true });

  return () => {
    if (rafId) cancelAnimationFrame(rafId);
    track.removeEventListener("scroll", schedule);
    window.removeEventListener("resize", schedule);
  };
}

function useTuckedSheetClipping({
  sheets,
  collapsedIds,
  customWidths,
  trackWidth,
  focusSeq,
  draggingSheet,
  trackRef,
  sheetRefs,
  fadeShellRef,
}: Pick<DeskTrackOptions, "sheets" | "collapsedIds" | "customWidths" | "trackWidth" | "focusSeq" | "draggingSheet" | "trackRef" | "sheetRefs" | "fadeShellRef">) {
  const draggingSheetId = draggingSheet?.id;
  React.useEffect(
    () => observeTuckedSheetClips({ sheets, draggingSheetId, trackRef, sheetRefs, fadeShellRef }),
    [sheets, collapsedIds, customWidths, trackWidth, focusSeq, draggingSheetId, trackRef, sheetRefs, fadeShellRef],
  );
}

export function useDeskTrack(options: DeskTrackOptions) {
  useTrackWidth(options);
  useFocusedSheetUnfolding(options);
  const { stickyLefts, stickyLeftsRef } = useStickyOffsets(options);
  useFocusedSheetScroll({ ...options, stickyLeftsRef });
  useTuckedSheetClipping(options);
  return { stickyLefts };
}

export type DeskTrackState = ReturnType<typeof useDeskTrack>;
