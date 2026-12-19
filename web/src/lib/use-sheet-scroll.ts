import * as React from "react";

export const MAX_SAVED_SHEET_SCROLLS = 120;
export const USER_SCROLL_INTENT_MS = 400;

const RESTORE_ECHO_MS = 60;
const INVOLUNTARY_ZERO_THRESHOLD = 16;
const SCROLL_NAV_KEYS = new Set([
  "ArrowUp",
  "ArrowDown",
  "PageUp",
  "PageDown",
  "Home",
  "End",
  " ",
]);

const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? React.useLayoutEffect : React.useEffect;

const sheetScrollPositions = new Map<string, number>();

export function getSavedSheetScroll(sheetId: string): number {
  const saved = sheetScrollPositions.get(sheetId);
  if (saved === undefined) return 0;
  // Refresh LRU recency on read.
  sheetScrollPositions.delete(sheetId);
  sheetScrollPositions.set(sheetId, saved);
  return saved;
}

export function setSavedSheetScroll(sheetId: string, scrollTop: number): void {
  if (!sheetId) return;
  const normalized =
    Number.isFinite(scrollTop) && scrollTop > 0 ? Math.round(scrollTop) : 0;
  if (sheetScrollPositions.has(sheetId)) {
    sheetScrollPositions.delete(sheetId);
  }
  sheetScrollPositions.set(sheetId, normalized);
  while (sheetScrollPositions.size > MAX_SAVED_SHEET_SCROLLS) {
    const oldest = sheetScrollPositions.keys().next().value;
    if (oldest === undefined) break;
    sheetScrollPositions.delete(oldest);
  }
}

export function clearSavedSheetScroll(sheetId?: string): void {
  if (sheetId === undefined) {
    sheetScrollPositions.clear();
  } else {
    sheetScrollPositions.delete(sheetId);
  }
}

export function getSavedSheetScrollCount(): number {
  return sheetScrollPositions.size;
}

export interface PreserveSheetScrollOptions {
  disabled?: boolean;
  onRestore?: (scrollTop: number) => void;
}

interface ScrollBindingState {
  sheetId: string;
  lastKnownTop: number;
  pendingRestore: number | null;
  lastUserIntentAt: number;
  pointerDown: boolean;
  restoringUntil: number;
  lastRestoredTop: number;
}

interface ScrollBinding {
  el: HTMLElement;
  state: ScrollBindingState;
  isUserIntent: () => boolean;
  applyRestore: (target: number) => void;
  detach: () => void;
}

function clampScrollTop(el: HTMLElement, target: number): number {
  if (target <= 0) return 0;
  const maxScroll = el.scrollHeight - el.clientHeight;
  if (el.scrollHeight > 0 && el.clientHeight > 0 && maxScroll >= 0) {
    return Math.min(target, maxScroll);
  }
  return target;
}

function canFitScrollTop(el: HTMLElement, target: number): boolean {
  if (target <= 0) return true;
  if (el.scrollHeight <= 0 || el.clientHeight <= 0) return true;
  return el.scrollHeight - el.clientHeight >= target - 2;
}

function attachScrollObservers(
  el: HTMLElement,
  onLayoutChange: () => void,
): () => void {
  let ro: ResizeObserver | null = null;
  if (typeof ResizeObserver !== "undefined") {
    ro = new ResizeObserver(onLayoutChange);
    ro.observe(el);
    if (el.firstElementChild) {
      ro.observe(el.firstElementChild);
    }
  }
  let mo: MutationObserver | null = null;
  if (typeof MutationObserver !== "undefined") {
    mo = new MutationObserver(onLayoutChange);
    mo.observe(el, { childList: true });
  }
  return () => {
    ro?.disconnect();
    mo?.disconnect();
  };
}

function createScrollBinding(
  el: HTMLElement,
  sheetId: string,
  onRestoreRef: React.RefObject<((scrollTop: number) => void) | undefined>,
): ScrollBinding {
  const initialTop = getSavedSheetScroll(sheetId);
  const state: ScrollBindingState = {
    sheetId,
    lastKnownTop: initialTop,
    pendingRestore: null,
    lastUserIntentAt: 0,
    pointerDown: false,
    restoringUntil: 0,
    lastRestoredTop: initialTop,
  };

  const isUserIntent = () =>
    state.pointerDown ||
    Date.now() - state.lastUserIntentAt <= USER_SCROLL_INTENT_MS;

  const applyRestore = (target: number) => {
    const next = clampScrollTop(el, target);
    state.restoringUntil = Date.now() + RESTORE_ECHO_MS;
    state.lastRestoredTop = next;
    if (Math.abs(el.scrollTop - next) > 1 || (next === 0 && el.scrollTop !== 0)) {
      el.scrollTop = next;
    }
    onRestoreRef.current?.(next);
    state.pendingRestore = canFitScrollTop(el, target) ? null : target;
  };

  const markIntent = () => {
    state.lastUserIntentAt = Date.now();
    state.pendingRestore = null;
  };
  const onPointerDown = () => {
    state.pointerDown = true;
    markIntent();
  };
  const onPointerUp = () => {
    if (!state.pointerDown) return;
    state.pointerDown = false;
    state.lastUserIntentAt = Date.now();
  };
  const onKeyDown = (event: KeyboardEvent) => {
    if (SCROLL_NAV_KEYS.has(event.key)) markIntent();
  };

  const onScroll = () => {
    const top = el.scrollTop;
    if (
      Date.now() <= state.restoringUntil &&
      Math.abs(top - state.lastRestoredTop) <= 2
    ) {
      return;
    }
    const saved = state.lastKnownTop;
    if (!isUserIntent() && saved >= INVOLUNTARY_ZERO_THRESHOLD) {
      if (top === 0) {
        applyRestore(saved);
        return;
      }
      if (el.scrollHeight > 0 && el.clientHeight > 0) {
        const maxScroll = Math.max(0, el.scrollHeight - el.clientHeight);
        if (top < saved - 2 && maxScroll < saved && Math.abs(top - maxScroll) <= 2) {
          state.pendingRestore = saved;
          return;
        }
      }
    }
    state.pendingRestore = null;
    state.lastKnownTop = top;
    setSavedSheetScroll(state.sheetId, top);
  };

  const onLayoutChange = () => {
    if (isUserIntent()) return;
    const target =
      state.pendingRestore ??
      (el.scrollTop === 0 && state.lastKnownTop >= INVOLUNTARY_ZERO_THRESHOLD
        ? state.lastKnownTop
        : null);
    if (target !== null && target > 0) applyRestore(target);
  };

  const passiveOpts: AddEventListenerOptions = { passive: true };
  el.addEventListener("scroll", onScroll, passiveOpts);
  el.addEventListener("wheel", markIntent, passiveOpts);
  el.addEventListener("touchstart", markIntent, passiveOpts);
  el.addEventListener("touchmove", markIntent, passiveOpts);
  el.addEventListener("pointerdown", onPointerDown, passiveOpts);
  el.addEventListener("mousedown", onPointerDown, passiveOpts);

  const win = typeof window !== "undefined" ? window : null;
  win?.addEventListener("pointerup", onPointerUp, passiveOpts);
  win?.addEventListener("mouseup", onPointerUp, passiveOpts);
  win?.addEventListener("keydown", onKeyDown, passiveOpts);
  const detachObservers = attachScrollObservers(el, onLayoutChange);

  const detach = () => {
    el.removeEventListener("scroll", onScroll);
    el.removeEventListener("wheel", markIntent);
    el.removeEventListener("touchstart", markIntent);
    el.removeEventListener("touchmove", markIntent);
    el.removeEventListener("pointerdown", onPointerDown);
    el.removeEventListener("mousedown", onPointerDown);
    win?.removeEventListener("pointerup", onPointerUp);
    win?.removeEventListener("mouseup", onPointerUp);
    win?.removeEventListener("keydown", onKeyDown);
    detachObservers();
  };

  return { el, state, isUserIntent, applyRestore, detach };
}

/**
 * Persist and restore vertical scrollTop per sheetId across fold/unfold remounts
 * and protect against involuntary WKWebView scroll-to-top jumps during live updates.
 */
export function usePreserveSheetScroll<T extends HTMLElement = HTMLDivElement>(
  sheetId: string,
  ref: React.RefObject<T | null>,
  options?: PreserveSheetScrollOptions,
): void {
  const disabled = options?.disabled ?? false;
  const onRestoreRef = React.useRef(options?.onRestore);
  onRestoreRef.current = options?.onRestore;
  const bindingRef = React.useRef<ScrollBinding | null>(null);

  useIsomorphicLayoutEffect(() => {
    const node = disabled || !sheetId ? null : ref.current;
    const current = bindingRef.current;

    if (!node) {
      if (current) {
        current.detach();
        bindingRef.current = null;
      }
      return;
    }

    if (!current || current.el !== node) {
      current?.detach();
      const nextBinding = createScrollBinding(node, sheetId, onRestoreRef);
      bindingRef.current = nextBinding;
      if (nextBinding.state.lastKnownTop > 0) {
        nextBinding.applyRestore(nextBinding.state.lastKnownTop);
      }
      return;
    }

    if (current.state.sheetId !== sheetId) {
      current.state.sheetId = sheetId;
      const saved = getSavedSheetScroll(sheetId);
      current.state.lastKnownTop = saved;
      current.state.pendingRestore = null;
      current.applyRestore(saved);
      return;
    }

    if (!current.isUserIntent()) {
      const saved = current.state.lastKnownTop;
      if (saved >= INVOLUNTARY_ZERO_THRESHOLD && node.scrollTop === 0) {
        current.applyRestore(saved);
      } else if (
        current.state.pendingRestore !== null &&
        current.state.pendingRestore > 0
      ) {
        current.applyRestore(current.state.pendingRestore);
      }
    }
  });

  useIsomorphicLayoutEffect(() => {
    return () => {
      bindingRef.current?.detach();
      bindingRef.current = null;
    };
  }, []);
}
