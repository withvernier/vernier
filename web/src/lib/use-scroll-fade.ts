import * as React from "react";

export type ScrollFadeAxis = "x" | "y";

export interface ScrollFadeOptions {
  fadeSize?: number;
  disabled?: boolean;
}

/**
 * Bind zero-re-render dynamic scroll-edge fade masks onto an actual DOM node.
 * - Observes the container + ALL direct children in ResizeObserver (catches Archive expand,
 *   Ghost Card cascades, Diff accordions, and window/sheet resize with zero subtree thrash).
 * - Uses a subpixel-safe 2px epsilon (no phantom fades on Retina displays).
 * - Clamps fade width on compact containers so content never fades completely away.
 */
function useBindScrollFade<T extends HTMLElement>(
  el: T | null,
  axis: ScrollFadeAxis,
  fadeSize: number,
  disabled: boolean,
): void {
  React.useEffect(() => {
    if (!el) return;

    el.setAttribute("data-scroll-fade", axis);

    if (disabled) {
      el.setAttribute("data-fade-start", "false");
      el.setAttribute("data-fade-end", "false");
      return;
    }

    let rafId = 0;

    const update = () => {
      rafId = 0;
      const clientSize = axis === "x" ? el.clientWidth : el.clientHeight;
      const scrollSize = axis === "x" ? el.scrollWidth : el.scrollHeight;
      const scrollPos = axis === "x" ? el.scrollLeft : el.scrollTop;

      const hasOverflow = scrollSize > clientSize + 2;
      if (!hasOverflow || clientSize <= 0) {
        if (el.getAttribute("data-fade-start") !== "false") {
          el.setAttribute("data-fade-start", "false");
        }
        if (el.getAttribute("data-fade-end") !== "false") {
          el.setAttribute("data-fade-end", "false");
        }
        return;
      }

      const effectiveFade = Math.max(8, Math.min(fadeSize, Math.floor(clientSize * 0.22)));
      const fadeStr = `${effectiveFade}px`;
      if (el.style.getPropertyValue("--scroll-fade-size") !== fadeStr) {
        el.style.setProperty("--scroll-fade-size", fadeStr);
      }

      const startVal = scrollPos > 2 ? "true" : "false";
      const endVal = scrollPos + clientSize < scrollSize - 2 ? "true" : "false";

      if (el.getAttribute("data-fade-start") !== startVal) {
        el.setAttribute("data-fade-start", startVal);
      }
      if (el.getAttribute("data-fade-end") !== endVal) {
        el.setAttribute("data-fade-end", endVal);
      }
    };

    const hasRaf = typeof window !== "undefined" && typeof window.requestAnimationFrame === "function";
    const schedule = () => {
      if (!hasRaf) {
        update();
        return;
      }
      if (!rafId) {
        rafId = window.requestAnimationFrame(update);
      }
    };

    // Always schedule on rAF so re-enabling after tab drag never forces synchronous layout
    schedule();
    el.addEventListener("scroll", schedule, { passive: true });

    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(schedule) : null;
    ro?.observe(el);

    const observedChildren = new Set<Element>();
    const syncDirectChildren = () => {
      if (!ro) return;
      const current = new Set<Element>(Array.from(el.children));
      for (const child of observedChildren) {
        if (!current.has(child)) {
          ro.unobserve(child);
          observedChildren.delete(child);
        }
      }
      for (const child of current) {
        if (!observedChildren.has(child)) {
          ro.observe(child);
          observedChildren.add(child);
        }
      }
    };
    syncDirectChildren();

    // Direct childList only (NO subtree: true!) — avoids layout thrash on tooltips/selection/typing
    const mo = typeof MutationObserver !== "undefined"
      ? new MutationObserver(() => {
          syncDirectChildren();
          schedule();
        })
      : null;
    mo?.observe(el, { childList: true });

    return () => {
      if (rafId && typeof window !== "undefined" && typeof window.cancelAnimationFrame === "function") {
        window.cancelAnimationFrame(rafId);
      }
      el.removeEventListener("scroll", schedule);
      ro?.disconnect();
      mo?.disconnect();
    };
  }, [el, axis, fadeSize, disabled]);
}

/**
 * Callback-ref hook that safely re-binds whenever a conditionally mounted or keyed
 * scroll container swaps DOM nodes (e.g. keyed Connection Rail, toggled top tab rail).
 */
export function useScrollFadeCallback<T extends HTMLElement = HTMLDivElement>(
  axis: ScrollFadeAxis = "y",
  options?: ScrollFadeOptions,
  externalRef?: React.MutableRefObject<T | null>,
): (node: T | null) => void {
  const [el, setEl] = React.useState<T | null>(null);
  const fadeSize = options?.fadeSize ?? (axis === "x" ? 24 : 26);
  const disabled = options?.disabled ?? false;

  useBindScrollFade(el, axis, fadeSize, disabled);

  return React.useCallback(
    (node: T | null) => {
      if (externalRef) externalRef.current = node;
      setEl(node);
    },
    [externalRef],
  );
}

/**
 * Hook for an existing RefObject (for permanently mounted scroll containers).
 */
export function useScrollFade<T extends HTMLElement = HTMLDivElement>(
  ref: React.RefObject<T | null>,
  axis: ScrollFadeAxis = "y",
  options?: ScrollFadeOptions,
): void {
  const [el, setEl] = React.useState<T | null>(null);
  const fadeSize = options?.fadeSize ?? (axis === "x" ? 24 : 26);
  const disabled = options?.disabled ?? false;

  React.useEffect(() => {
    const next = ref.current;
    setEl((prev) => (prev === next ? prev : next));
  }, [ref]);

  useBindScrollFade(el, axis, fadeSize, disabled);
}

/**
 * Drop-in scrollable `<div>` with automatic dynamic fade masks on mount/unmount.
 */
export function ScrollFade({
  axis = "y",
  fadeSize,
  disabled,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  axis?: ScrollFadeAxis;
  fadeSize?: number;
  disabled?: boolean;
}) {
  const ref = useScrollFadeCallback<HTMLDivElement>(axis, { fadeSize, disabled });
  return React.createElement("div", { ref, ...props }, children);
}
