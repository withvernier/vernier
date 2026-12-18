import * as React from "react";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { type DeskSheet, defaultSheetWidth, wideSheetWidth } from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";

import { beginSpineDrag, type SpineDragSession } from "./desk-spine-drag";

function usePointerState(sheets: DeskSheet[]) {
  const [customWidths, setCustomWidths] = React.useState<Record<string, number>>({});
  const [resizingSheetId, setResizingSheetId] = React.useState<string | null>(null);
  const [draggingSheet, setDraggingSheet] = React.useState<SpineDragSession | null>(null);
  const [settlingSheetId, setSettlingSheetId] = React.useState<string | null>(null);
  const settlingTimerRef = React.useRef<number | null>(null);
  const didDragSpineRef = React.useRef<boolean>(false);
  const activeInteractionCleanupRef = React.useRef<(() => void) | null>(null);
  React.useEffect(
    () => () => {
      activeInteractionCleanupRef.current?.();
      if (settlingTimerRef.current) window.clearTimeout(settlingTimerRef.current);
    },
    [],
  );
  const sheetsLatestRef = React.useRef<DeskSheet[]>(sheets);
  sheetsLatestRef.current = sheets;
  const [collapsedIds, setCollapsedIds] = React.useState<Set<string>>(() => new Set());
  const collapsedIdsRef = React.useRef(collapsedIds);
  collapsedIdsRef.current = collapsedIds;
  const customWidthsRef = React.useRef(customWidths);
  customWidthsRef.current = customWidths;
  const [showAllConnections, setShowAllConnections] = React.useState(false);
  const [showArchivedConnections, setShowArchivedConnections] = React.useState(false);
  const [trackWidth, setTrackWidth] = React.useState<number>(1440);
  const [peekSpine, setPeekSpine] = React.useState<{ sheetId: string; x: number; y: number } | null>(
    null,
  );
  const peekSpineRef = React.useRef(peekSpine);
  peekSpineRef.current = peekSpine;
  const peekTimerRef = React.useRef<number | null>(null);

  return {
    customWidths, setCustomWidths, resizingSheetId, setResizingSheetId, draggingSheet, setDraggingSheet,
    settlingSheetId, setSettlingSheetId, settlingTimerRef, didDragSpineRef, activeInteractionCleanupRef,
    sheetsLatestRef, collapsedIds, setCollapsedIds, collapsedIdsRef, customWidthsRef, showAllConnections,
    setShowAllConnections, showArchivedConnections, setShowArchivedConnections, trackWidth, setTrackWidth,
    peekSpine, setPeekSpine, peekSpineRef, peekTimerRef,
  };
}

type PointerState = ReturnType<typeof usePointerState>;

function usePointerDom() {
  const containerRef = React.useRef<HTMLDivElement>(null);
  const fadeShellRef = React.useRef<HTMLDivElement>(null);
  const trackRef = React.useRef<HTMLDivElement>(null);
  const ghostColElRef = React.useRef<HTMLElement | null>(null);
  const ghostColRef = useScrollFadeCallback<HTMLElement>("y", { fadeSize: 26 }, ghostColElRef);
  const sheetRefs = React.useRef<Map<string, HTMLElement>>(new Map());
  const flowSyncRef = React.useRef<((durationMs?: number) => void) | null>(null);
  const composerRef = React.useRef<HTMLTextAreaElement>(null);

  return { containerRef, fadeShellRef, trackRef, ghostColRef, sheetRefs, flowSyncRef, composerRef };
}

function useSheetFolding(
  { setCollapsedIds }: Pick<PointerState, "setCollapsedIds">,
  syncFlow: (durationMs: number) => void,
) {
  const toggleCollapseSheet = React.useCallback((sheetId: string) => {
    setCollapsedIds((prev) => {
      const next = new Set(prev);
      if (next.has(sheetId)) next.delete(sheetId);
      else next.add(sheetId);
      return next;
    });
    syncFlow(360);
  }, [setCollapsedIds, syncFlow]);

  const unfoldSheet = React.useCallback((sheetId: string) => {
    setCollapsedIds((prev) => {
      if (!prev.has(sheetId)) return prev;
      const next = new Set(prev);
      next.delete(sheetId);
      return next;
    });
    syncFlow(360);
  }, [setCollapsedIds, syncFlow]);

  return { toggleCollapseSheet, unfoldSheet };
}

function useSheetResize(
  { customWidthsRef, setResizingSheetId, setCustomWidths, activeInteractionCleanupRef }:
    Pick<PointerState, "customWidthsRef" | "setResizingSheetId" | "setCustomWidths" | "activeInteractionCleanupRef">,
  syncFlow: (durationMs: number) => void,
) {
  const startResize = React.useCallback(
    (e: React.PointerEvent, sheet: DeskSheet) => {
      e.preventDefault();
      e.stopPropagation();
      const startX = e.clientX;
      const startW = customWidthsRef.current[sheet.id] ?? defaultSheetWidth(sheet.kind);
      setResizingSheetId(sheet.id);
      document.body.style.cursor = "col-resize";
      document.body.style.userSelect = "none";

      const teardown = () => {
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", teardown);
        window.removeEventListener("pointercancel", teardown);
        document.body.style.cursor = "";
        document.body.style.userSelect = "";
        activeInteractionCleanupRef.current = null;
        setResizingSheetId(null);
        syncFlow(180);
      };

      const onMove = (ev: PointerEvent) => {
        const nextW = Math.max(320, Math.min(1120, Math.round(startW + (ev.clientX - startX))));
        setCustomWidths((prev) => (prev[sheet.id] === nextW ? prev : { ...prev, [sheet.id]: nextW }));
        syncFlow(80);
      };

      activeInteractionCleanupRef.current?.();
      activeInteractionCleanupRef.current = teardown;
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", teardown);
      window.addEventListener("pointercancel", teardown);
    },
    [customWidthsRef, setResizingSheetId, setCustomWidths, activeInteractionCleanupRef, syncFlow],
  );

  const toggleWideSheet = React.useCallback((sheet: DeskSheet) => {
    setCustomWidths((prev) => {
      const defW = defaultSheetWidth(sheet.kind);
      const wideW = wideSheetWidth(sheet.kind);
      const cur = prev[sheet.id] ?? defW;
      return { ...prev, [sheet.id]: Math.abs(cur - wideW) < 40 ? defW : wideW };
    });
    syncFlow(360);
  }, [setCustomWidths, syncFlow]);

  return { startResize, toggleWideSheet };
}

function useSpinePeek({ peekTimerRef, peekSpineRef, setPeekSpine }:
  Pick<PointerState, "peekTimerRef" | "peekSpineRef" | "setPeekSpine">,
) {
  // Warm-hover Spine Peek: appears right beside the mouse pointer Y (clamped inside viewport).
  const schedulePeek = React.useCallback((sheetId: string, rect: DOMRect, clientY?: number) => {
    if (peekTimerRef.current) window.clearTimeout(peekTimerRef.current);
    const anchorY = typeof clientY === "number" ? clientY - 36 : rect.top + 48;
    const nextPos = {
      sheetId,
      x: Math.max(12, Math.min(window.innerWidth - 296, rect.right + 10)),
      y: Math.max(64, Math.min(window.innerHeight - 190, anchorY)),
    };
    if (peekSpineRef.current) {
      setPeekSpine(nextPos);
      return;
    }
    peekTimerRef.current = window.setTimeout(() => {
      setPeekSpine(nextPos);
    }, 180);
  }, [peekTimerRef, peekSpineRef, setPeekSpine]);

  const clearPeek = React.useCallback(() => {
    if (peekTimerRef.current) window.clearTimeout(peekTimerRef.current);
    setPeekSpine(null);
  }, [peekTimerRef, setPeekSpine]);

  return { schedulePeek, clearPeek };
}

export function useDeskPointer({ sheets, onReorderSheet }: Pick<SlidingDeskProps, "sheets" | "onReorderSheet">) {
  const pointer = usePointerState(sheets);
  const dom = usePointerDom();
  const { sheetRefs, trackRef, flowSyncRef } = dom;
  const {
    sheetsLatestRef, activeInteractionCleanupRef, didDragSpineRef,
    settlingTimerRef, setDraggingSheet, setSettlingSheetId,
  } = pointer;
  const syncFlow = React.useCallback(
    (durationMs: number) => flowSyncRef.current?.(durationMs),
    [flowSyncRef],
  );
  const folding = useSheetFolding(pointer, syncFlow);
  const resize = useSheetResize(pointer, syncFlow);
  const { schedulePeek, clearPeek } = useSpinePeek(pointer);
  const startSpineDrag = React.useCallback((event: React.PointerEvent, sheetId: string) => {
    beginSpineDrag(event, sheetId, {
      sheetsLatestRef, sheetRefs, trackRef, flowSyncRef, activeInteractionCleanupRef,
      didDragSpineRef, settlingTimerRef, setDraggingSheet, setSettlingSheetId,
      clearPeek, onReorderSheet,
    });
  }, [
    sheetsLatestRef, sheetRefs, trackRef, flowSyncRef, activeInteractionCleanupRef,
    didDragSpineRef, settlingTimerRef, setDraggingSheet, setSettlingSheetId,
    clearPeek, onReorderSheet,
  ]);

  return {
    customWidths: pointer.customWidths,
    resizingSheetId: pointer.resizingSheetId,
    draggingSheet: pointer.draggingSheet,
    settlingSheetId: pointer.settlingSheetId,
    didDragSpineRef: pointer.didDragSpineRef,
    collapsedIds: pointer.collapsedIds,
    setCollapsedIds: pointer.setCollapsedIds,
    collapsedIdsRef: pointer.collapsedIdsRef,
    customWidthsRef: pointer.customWidthsRef,
    showAllConnections: pointer.showAllConnections,
    setShowAllConnections: pointer.setShowAllConnections,
    showArchivedConnections: pointer.showArchivedConnections,
    setShowArchivedConnections: pointer.setShowArchivedConnections,
    trackWidth: pointer.trackWidth,
    setTrackWidth: pointer.setTrackWidth,
    peekSpine: pointer.peekSpine,
    ...folding,
    ...resize,
    schedulePeek,
    clearPeek,
    startSpineDrag,
    ...dom,
  };
}

export type DeskPointerState = ReturnType<typeof useDeskPointer>;
