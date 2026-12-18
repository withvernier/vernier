import type { DeskSheet } from "@/features/desk/sliding-desk";
import { type FlowTone } from "@/features/desk/flow-geometry";

export function sheetKindToTone(kind: DeskSheet["kind"]): FlowTone {
  if (kind === "c4") return "c4";
  if (kind === "diff") return "l1";
  if (kind === "spec" || kind === "doc") return "l2";
  if (kind === "today") return "l4";
  return "neutral";
}

export function safeCssEscape(value: string): string {
  if (typeof CSS !== "undefined" && typeof CSS.escape === "function") {
    return CSS.escape(value);
  }
  return value.replace(/["\\]/g, "\\$&");
}

export function sheetClusterCode(sheet: DeskSheet): string | null {
  if (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") {
    return sheet.code;
  }
  return null;
}

/**
 * Find the vertical scroll clip bounds of an element inside its parent sheet.
 * Prevents wires from anchoring to off-screen scrolled cards/links.
 */
export function getVerticalClipBounds(
  el: HTMLElement,
  boundaryEl: HTMLElement,
  boundaryRect: DOMRect,
  defaultTopInset: number,
): { top: number; bottom: number } {
  let top = boundaryRect.top + defaultTopInset;
  let bottom = boundaryRect.bottom - 8;

  // Fast path: check nearest marked vertical scroll container without walking ancestors with getComputedStyle()
  const fastScroll = el.closest<HTMLElement>('[data-scroll-fade="y"]');
  if (fastScroll && fastScroll !== boundaryEl && boundaryEl.contains(fastScroll)) {
    const r = fastScroll.getBoundingClientRect();
    return {
      top: Math.max(top, r.top),
      bottom: Math.min(bottom, r.bottom),
    };
  }

  let cur: HTMLElement | null = el.parentElement;
  while (cur && cur !== boundaryEl && cur !== document.body) {
    const style = window.getComputedStyle(cur);
    const overflowY = style.overflowY;
    if (overflowY === "auto" || overflowY === "scroll" || overflowY === "hidden") {
      const r = cur.getBoundingClientRect();
      top = Math.max(top, r.top);
      bottom = Math.min(bottom, r.bottom);
    }
    cur = cur.parentElement;
  }

  return { top, bottom };
}

/**
 * Query a source element inside a sheet by exact or case-insensitive data attribute.
 */
export function findLauncherElement(sheetEl: HTMLElement, targetId: string): HTMLElement | null {
  const escaped = safeCssEscape(targetId);
  const direct = sheetEl.querySelector<HTMLElement>(
    `[data-flow-launcher="${escaped}"], [data-flow-link="${escaped}"]`,
  );
  if (direct) return direct;

  // Case-insensitive fallback for doc:* or mixed-case queries
  const lowerTarget = targetId.toLowerCase();
  const candidates = sheetEl.querySelectorAll<HTMLElement>(
    "[data-flow-launcher], [data-flow-link]",
  );
  for (const el of candidates) {
    const launcher = el.dataset.flowLauncher?.toLowerCase();
    const link = el.dataset.flowLink?.toLowerCase();
    if (launcher === lowerTarget || link === lowerTarget) {
      return el;
    }
    if (
      lowerTarget.startsWith("doc:") &&
      ((launcher && launcher.startsWith("doc:") && launcher.includes(lowerTarget.slice(4))) ||
        (link && link.startsWith("doc:") && link.includes(lowerTarget.slice(4))))
    ) {
      return el;
    }
  }
  return null;
}

export function findStreamCardElement(streamSheetEl: HTMLElement, code: string): HTMLElement | null {
  const escaped = safeCssEscape(code);
  return streamSheetEl.querySelector<HTMLElement>(`[data-flow-stream-card="${escaped}"]`);
}
