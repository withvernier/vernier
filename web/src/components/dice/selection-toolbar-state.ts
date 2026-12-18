import * as React from "react";

interface SelectionAnchor {
  top: number;
  bottom: number;
  centerX: number;
  text: string;
}

const VIEWPORT_MARGIN = 12;
const FLOAT_OFFSET = 10;
const TOOLBAR_MIN_TOP_SPACE = 64;
const COMPOSER_MIN_TOP_SPACE = 160;
const TOOLBAR_HALF_WIDTH = 165;
const COMPOSER_HALF_WIDTH = 176;

function clamp(value: number, min: number, max: number): number {
  if (max < min) return min;
  return Math.min(Math.max(value, min), max);
}

export type SelectionMode = "actions" | "note" | "dispute" | "use";
export type SelectionPlanTarget = "plan" | "openspec" | "adr";

export function readSelectionAnchor(
  container: HTMLElement | null,
  selection: Selection | null,
  viewportHeight: number,
): SelectionAnchor | null {
  if (
    !container ||
    !selection ||
    selection.isCollapsed ||
    selection.rangeCount === 0
  )
    return null;
  const text = selection.toString().replace(/\s+/g, " ").trim();
  if (text.length < 3) return null;
  const range = selection.getRangeAt(0);
  if (!container.contains(range.commonAncestorContainer)) return null;
  const rect = range.getBoundingClientRect();
  if (
    (rect.width === 0 && rect.height === 0) ||
    rect.bottom < 0 ||
    rect.top > viewportHeight
  )
    return null;
  return {
    top: rect.top,
    bottom: rect.bottom,
    centerX: rect.left + rect.width / 2,
    text: text.slice(0, 320),
  };
}

export function selectionToolbarPosition(
  anchor: SelectionAnchor,
  composing: boolean,
  viewportWidth: number,
  viewportHeight: number,
) {
  const requiredTop = composing
    ? COMPOSER_MIN_TOP_SPACE
    : TOOLBAR_MIN_TOP_SPACE;
  const halfWidth = composing ? COMPOSER_HALF_WIDTH : TOOLBAR_HALF_WIDTH;

  const placement: "top" | "bottom" =
    anchor.top >= requiredTop ? "top" : "bottom";

  const clampedLeft = clamp(
    anchor.centerX,
    halfWidth + VIEWPORT_MARGIN,
    viewportWidth - halfWidth - VIEWPORT_MARGIN,
  );

  const clampedTop =
    placement === "top"
      ? clamp(
          anchor.top - FLOAT_OFFSET,
          VIEWPORT_MARGIN + 44,
          viewportHeight - VIEWPORT_MARGIN,
        )
      : clamp(
          anchor.bottom + FLOAT_OFFSET,
          VIEWPORT_MARGIN,
          viewportHeight - VIEWPORT_MARGIN - 44,
        );
  return { placement, top: clampedTop, left: clampedLeft };
}

function useSelectionListeners({
  toolbarRef,
  anchorRef,
  composingRef,
  dismiss,
  scheduleRead,
  clearPendingRaf,
  clearCopyTimer,
}: {
  toolbarRef: React.RefObject<HTMLDivElement | null>;
  anchorRef: React.RefObject<SelectionAnchor | null>;
  composingRef: React.RefObject<boolean>;
  dismiss: (clearNativeSelection?: boolean) => void;
  scheduleRead: () => void;
  clearPendingRaf: () => void;
  clearCopyTimer: () => void;
}) {
  React.useEffect(() => {
    const onMouseUp = (e: MouseEvent) => {
      if (toolbarRef.current?.contains(e.target as Node)) return;
      scheduleRead();
    };

    const onSelectionChange = () => {
      if (composingRef.current) return;
      const activeEl = document.activeElement;
      if (activeEl && toolbarRef.current?.contains(activeEl)) return;
      scheduleRead();
    };

    const onScroll = () => {
      if (composingRef.current) return;
      scheduleRead();
    };

    const onResize = () => {
      if (composingRef.current) return;
      scheduleRead();
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (composingRef.current || anchorRef.current) {
          e.preventDefault();
          dismiss(true);
        }
      }
    };

    const onKeyUp = (e: KeyboardEvent) => {
      if (composingRef.current) return;
      if (e.shiftKey) {
        scheduleRead();
      }
    };

    const onMouseDown = (e: MouseEvent) => {
      if (toolbarRef.current?.contains(e.target as Node)) return;
      if (composingRef.current) {
        dismiss(false);
      }
    };

    document.addEventListener("mouseup", onMouseUp);
    document.addEventListener("selectionchange", onSelectionChange);
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("keyup", onKeyUp);
    document.addEventListener("mousedown", onMouseDown);
    window.addEventListener("scroll", onScroll, {
      passive: true,
      capture: true,
    });
    window.addEventListener("resize", onResize, { passive: true });

    return () => {
      clearPendingRaf();
      clearCopyTimer();
      document.removeEventListener("mouseup", onMouseUp);
      document.removeEventListener("selectionchange", onSelectionChange);
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("keyup", onKeyUp);
      document.removeEventListener("mousedown", onMouseDown);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", onResize);
    };
  }, [
    anchorRef,
    clearCopyTimer,
    clearPendingRaf,
    composingRef,
    dismiss,
    scheduleRead,
    toolbarRef,
  ]);
}

export function useSelectionToolbarState(
  containerRef: React.RefObject<HTMLElement | null>,
) {
  const [anchor, setAnchor] = React.useState<SelectionAnchor | null>(null);
  const [mode, setMode] = React.useState<SelectionMode>("actions");
  const [note, setNote] = React.useState("");
  const [copied, setCopied] = React.useState(false);
  const composing = mode !== "actions";

  const toolbarRef = React.useRef<HTMLDivElement>(null);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const anchorRef = React.useRef<SelectionAnchor | null>(null);
  const composingRef = React.useRef(false);
  const rafRef = React.useRef<number | null>(null);
  const copyTimerRef = React.useRef<number | null>(null);

  React.useEffect(() => {
    anchorRef.current = anchor;
  }, [anchor]);

  React.useEffect(() => {
    composingRef.current = composing;
    if (composing) {
      requestAnimationFrame(() => {
        inputRef.current?.focus();
      });
    }
  }, [composing]);

  const clearPendingRaf = React.useCallback(() => {
    if (rafRef.current !== null) {
      cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
  }, []);

  const clearCopyTimer = React.useCallback(() => {
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  const dismiss = React.useCallback(
    (clearNativeSelection = true) => {
      clearCopyTimer();
      composingRef.current = false;
      setMode("actions");
      setNote("");
      setCopied(false);
      setAnchor(null);
      if (clearNativeSelection) {
        window.getSelection()?.removeAllRanges();
      }
    },
    [clearCopyTimer],
  );

  const readSelection = React.useCallback(() => {
    if (composingRef.current) return;
    const nextAnchor = readSelectionAnchor(
      containerRef.current,
      window.getSelection(),
      window.innerHeight,
    );
    if (nextAnchor) setCopied(false);
    setAnchor(nextAnchor);
  }, [containerRef]);

  const scheduleRead = React.useCallback(() => {
    clearPendingRaf();
    rafRef.current = requestAnimationFrame(() => {
      rafRef.current = null;
      readSelection();
    });
  }, [clearPendingRaf, readSelection]);

  useSelectionListeners({
    anchorRef,
    composingRef,
    toolbarRef,
    dismiss,
    scheduleRead,
    clearPendingRaf,
    clearCopyTimer,
  });

  return {
    anchor,
    mode,
    setMode,
    note,
    setNote,
    copied,
    setCopied,
    composing,
    toolbarRef,
    inputRef,
    copyTimerRef,
    clearCopyTimer,
    dismiss,
  };
}
