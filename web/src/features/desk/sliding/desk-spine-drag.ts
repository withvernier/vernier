import type { PointerEvent as ReactPointerEvent, RefObject } from "react";
import { type DeskSheet, SHEET_GAP } from "./desk-sheets";

export type SpineDragSession = {
  id: string;
  dx: number;
  previewNeighborId: string | null;
  previewNudgeX: number;
};

type SpineDragControls = {
  sheetsLatestRef: RefObject<DeskSheet[]>;
  sheetRefs: RefObject<Map<string, HTMLElement>>;
  trackRef: RefObject<HTMLDivElement | null>;
  flowSyncRef: RefObject<((durationMs?: number) => void) | null>;
  activeInteractionCleanupRef: RefObject<(() => void) | null>;
  didDragSpineRef: RefObject<boolean>;
  settlingTimerRef: RefObject<number | null>;
  setDraggingSheet: (dragging: SpineDragSession | null) => void;
  setSettlingSheetId: (id: string | null) => void;
  clearPeek: () => void;
  onReorderSheet: (from: number, to: number) => void;
};

type LastSwap = { neighborId: string; until: number };

function computeSpineDragDx(
  rawDx: number,
  curIdx: number,
  listLength: number,
  curVisW: number,
): number {
  if ((curIdx === 0 && rawDx < 0) || (curIdx === listLength - 1 && rawDx > 0)) {
    return Math.sign(rawDx) * Math.min(24, Math.pow(Math.abs(rawDx), 0.62));
  }
  const maxDx = Math.max(260, curVisW * 0.6);
  return Math.max(-maxDx, Math.min(maxDx, rawDx));
}

function stepTrackEdgeAutoScroll(
  track: HTMLDivElement,
  lastPointerX: number,
  dt: number,
  onFlowSync: ((durationMs?: number) => void) | null,
) {
  const tr = track.getBoundingClientRect();
  const maxScroll = Math.max(0, track.scrollWidth - track.clientWidth);
  if (lastPointerX < tr.left + 32 && track.scrollLeft > 0) {
    track.scrollLeft = Math.max(0, track.scrollLeft - 12 * dt);
    onFlowSync?.(90);
  } else if (lastPointerX > tr.right - 48 && track.scrollLeft < maxScroll - 2) {
    track.scrollLeft = Math.min(maxScroll, track.scrollLeft + 12 * dt);
    onFlowSync?.(90);
  }
}

function planSpineMove(
  sheetId: string,
  list: DeskSheet[],
  curIdx: number,
  sheetRefs: Map<string, HTMLElement>,
  rawDx: number,
  lastSwap: LastSwap,
) {
  const curEl = sheetRefs.get(sheetId);
  const curRect = curEl?.getBoundingClientRect();
  const nextEl = curIdx < list.length - 1 ? sheetRefs.get(list[curIdx + 1].id) : undefined;
  const nextRect = nextEl?.getBoundingClientRect();
  const curVisW = curRect
    ? Math.max(38, Math.min(curRect.width, nextRect ? nextRect.left - curRect.left : curRect.width))
    : 260;
  // Soft rubber-band resistance at desk edges; generous dynamic clamp elsewhere
  const dx = computeSpineDragDx(rawDx, curIdx, list.length, curVisW);

  const now = performance.now();
  let previewNeighborId: string | null = null;
  let previewNudgeX = 0;
  let swap: { index: number; neighborId: string } | null = null;
  // Swap LEFT (curIdx > 0, dx < 0)
  if (curIdx > 0 && rawDx < 0 && curRect) {
    const prevId = list[curIdx - 1].id;
    const prevEl = sheetRefs.get(prevId);
    if (prevEl) {
      const pr = prevEl.getBoundingClientRect();
      const prevVisW = Math.max(38, Math.min(pr.width, curRect.left - pr.left));
      const extraPad = lastSwap.neighborId === prevId && now < lastSwap.until ? 32 : 0;
      const threshold =
        prevVisW <= 60
          ? pr.left + prevVisW * 0.52 - extraPad
          : pr.right - Math.min(prevVisW * 0.42, 130) - extraPad;
      if (curRect.left < threshold) {
        swap = { index: curIdx - 1, neighborId: prevId };
      } else if (Math.abs(dx) > 18) {
        previewNeighborId = prevId;
        previewNudgeX = Math.min(12, Math.abs(dx) * 0.14);
      }
    }
  }

  // Swap RIGHT (curIdx < list.length - 1, dx > 0) — uses visible strip / dx, never left-spine wall!
  if (curIdx < list.length - 1 && rawDx > 0 && curRect && nextRect) {
    const nextId = list[curIdx + 1].id;
    const nextNextEl =
      curIdx + 2 < list.length ? sheetRefs.get(list[curIdx + 2].id) : undefined;
    const nextNextRect = nextNextEl?.getBoundingClientRect();
    const nextVisW = Math.max(
      38,
      Math.min(nextRect.width, nextNextRect ? nextNextRect.left - nextRect.left : nextRect.width),
    );
    const extraPad = lastSwap.neighborId === nextId && now < lastSwap.until ? 32 : 0;
    const penetrateRight = Math.min(nextVisW * 0.42, 120) + extraPad;
    const shouldSwapRight =
      curVisW <= 80
        ? curRect.left + curVisW > nextRect.left + penetrateRight
        : rawDx > SHEET_GAP + penetrateRight;
    if (shouldSwapRight) {
      swap = { index: curIdx + 1, neighborId: nextId };
    } else if (Math.abs(dx) > 18) {
      previewNeighborId = nextId;
      previewNudgeX = -Math.min(12, Math.abs(dx) * 0.14);
    }
  }

  return { swap, now, preview: { id: sheetId, dx, previewNeighborId, previewNudgeX } };
}

// Keep clicks below the drag threshold and retain pointer capture once lifted.
export function beginSpineDrag(e: ReactPointerEvent, sheetId: string, controls: SpineDragControls) {
  const {
    sheetsLatestRef, sheetRefs, trackRef, flowSyncRef, activeInteractionCleanupRef,
    didDragSpineRef, settlingTimerRef, setDraggingSheet, setSettlingSheetId, clearPeek, onReorderSheet,
  } = controls;
  if (e.button !== 0 || sheetsLatestRef.current.length <= 1) return;
  e.preventDefault();
  e.stopPropagation();

  const captureEl = e.currentTarget as HTMLElement;
  const pointerId = e.pointerId;
  const startX = e.clientX;
  let anchorX = e.clientX;
  let lastPointerX = e.clientX;
  let started = false;
  let autoScrollRaf = 0;
  let lastFrameTs = 0;
  let lastSwap = { neighborId: "", until: 0 };
  didDragSpineRef.current = false;

  const stepAutoScroll = (now: number) => {
    autoScrollRaf = 0;
    if (!started) return;
    const track = trackRef.current;
    if (track) {
      const dt = lastFrameTs ? Math.min(32, now - lastFrameTs) / 16 : 1;
      lastFrameTs = now;
      stepTrackEdgeAutoScroll(track, lastPointerX, dt, flowSyncRef.current);
    }
    autoScrollRaf = window.requestAnimationFrame(stepAutoScroll);
  };

  const teardown = () => {
    window.removeEventListener("pointermove", onMove);
    window.removeEventListener("pointerup", onUp);
    window.removeEventListener("pointercancel", onUp);
    window.removeEventListener("keydown", onKeyDown);
    if (autoScrollRaf) window.cancelAnimationFrame(autoScrollRaf);
    autoScrollRaf = 0;
    activeInteractionCleanupRef.current = null;
    try {
      if (captureEl.hasPointerCapture?.(pointerId)) {
        captureEl.releasePointerCapture(pointerId);
      }
    } catch {}
    if (started) {
      document.body.style.cursor = "";
      document.body.style.userSelect = "";
      setDraggingSheet(null);
      setSettlingSheetId(sheetId);
      if (settlingTimerRef.current) window.clearTimeout(settlingTimerRef.current);
      settlingTimerRef.current = window.setTimeout(() => setSettlingSheetId(null), 280);
      flowSyncRef.current?.(360);
      window.requestAnimationFrame(() => {
        didDragSpineRef.current = false;
      });
    }
  };

  const onKeyDown = (ev: KeyboardEvent) => {
    if (ev.key === "Escape") {
      teardown();
    }
  };

  const onMove = (ev: PointerEvent) => {
    const list = sheetsLatestRef.current;
    const curIdx = list.findIndex((s) => s.id === sheetId);
    if (curIdx < 0) {
      teardown();
      return;
    }
    lastPointerX = ev.clientX;
    const totalDx = ev.clientX - startX;
    if (!started) {
      if (Math.abs(totalDx) < 5) return;
      started = true;
      didDragSpineRef.current = true;
      clearPeek();
      window.getSelection()?.removeAllRanges();
      try {
        captureEl.setPointerCapture?.(pointerId);
      } catch {}
      document.body.style.cursor = "grabbing";
      document.body.style.userSelect = "none";
      lastFrameTs = performance.now();
      autoScrollRaf = window.requestAnimationFrame(stepAutoScroll);
    }

    const move = planSpineMove(sheetId, list, curIdx, sheetRefs.current, ev.clientX - anchorX, lastSwap);
    if (move.swap) {
      onReorderSheet(curIdx, move.swap.index);
      anchorX = ev.clientX;
      lastSwap = { neighborId: move.swap.neighborId, until: move.now + 180 };
      setDraggingSheet({ id: sheetId, dx: 0, previewNeighborId: null, previewNudgeX: 0 });
      flowSyncRef.current?.(420);
      return;
    }
    setDraggingSheet(move.preview);
    flowSyncRef.current?.(90);
  };

  const onUp = () => teardown();

  activeInteractionCleanupRef.current?.();
  activeInteractionCleanupRef.current = teardown;
  window.addEventListener("pointermove", onMove);
  window.addEventListener("pointerup", onUp);
  window.addEventListener("pointercancel", onUp);
  window.addEventListener("keydown", onKeyDown);
}
