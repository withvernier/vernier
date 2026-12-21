import * as React from "react";

export type ScrollFadeAxis = "x" | "y";

export interface ScrollFadeOptions {
  fadeSize?: number;
  disabled?: boolean;
}

function setAttrIfChanged(el: HTMLElement, name: string, value: string): void {
  if (el.getAttribute(name) !== value) {
    el.setAttribute(name, value);
  }
}

function readScrollMetrics(el: HTMLElement, axis: ScrollFadeAxis) {
  if (axis === "x") {
    return {
      clientSize: el.clientWidth,
      scrollSize: el.scrollWidth,
      scrollPos: el.scrollLeft,
    };
  }
  return {
    clientSize: el.clientHeight,
    scrollSize: el.scrollHeight,
    scrollPos: el.scrollTop,
  };
}

function applyScrollFadeAttributes(
  el: HTMLElement,
  axis: ScrollFadeAxis,
  fadeSize: number,
): void {
  const { clientSize, scrollSize, scrollPos } = readScrollMetrics(el, axis);
  const hasOverflow = scrollSize > clientSize + 2;
  if (!hasOverflow || clientSize <= 0) {
    setAttrIfChanged(el, "data-fade-start", "false");
    setAttrIfChanged(el, "data-fade-end", "false");
    return;
  }

  const effectiveFade = Math.max(
    8,
    Math.min(fadeSize, Math.floor(clientSize * 0.22)),
  );
  const fadeStr = `${effectiveFade}px`;
  if (el.style.getPropertyValue("--scroll-fade-size") !== fadeStr) {
    el.style.setProperty("--scroll-fade-size", fadeStr);
  }

  const startVal = scrollPos > 2 ? "true" : "false";
  const endVal = scrollPos + clientSize < scrollSize - 2 ? "true" : "false";
  setAttrIfChanged(el, "data-fade-start", startVal);
  setAttrIfChanged(el, "data-fade-end", endVal);
}

function createRafScheduler(callback: () => void) {
  let rafId = 0;
  const hasRaf =
    typeof window !== "undefined" &&
    typeof window.requestAnimationFrame === "function";

  const run = () => {
    rafId = 0;
    callback();
  };

  const schedule = () => {
    if (!hasRaf) {
      run();
      return;
    }
    if (!rafId) {
      rafId = window.requestAnimationFrame(run);
    }
  };

  const cancel = () => {
    if (
      rafId &&
      typeof window !== "undefined" &&
      typeof window.cancelAnimationFrame === "function"
    ) {
      window.cancelAnimationFrame(rafId);
    }
  };

  return { schedule, cancel };
}

function syncObservedChildren(
  el: HTMLElement,
  ro: ResizeObserver | null,
  observedChildren: Set<Element>,
): void {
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
}

function bindScrollFadeElement(
  el: HTMLElement,
  axis: ScrollFadeAxis,
  fadeSize: number,
): () => void {
  const scheduler = createRafScheduler(() =>
    applyScrollFadeAttributes(el, axis, fadeSize),
  );

  // Always schedule on rAF so re-enabling after tab drag never forces synchronous layout
  scheduler.schedule();
  el.addEventListener("scroll", scheduler.schedule, { passive: true });

  const ro =
    typeof ResizeObserver !== "undefined"
      ? new ResizeObserver(scheduler.schedule)
      : null;
  ro?.observe(el);

  const observedChildren = new Set<Element>();
  syncObservedChildren(el, ro, observedChildren);

  // Direct childList only (NO subtree: true!) — avoids layout thrash on tooltips/selection/typing
  const mo =
    typeof MutationObserver !== "undefined"
      ? new MutationObserver(() => {
          syncObservedChildren(el, ro, observedChildren);
          scheduler.schedule();
        })
      : null;
  mo?.observe(el, { childList: true });

  return () => {
    scheduler.cancel();
    el.removeEventListener("scroll", scheduler.schedule);
    ro?.disconnect();
    mo?.disconnect();
  };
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

    return bindScrollFadeElement(el, axis, fadeSize);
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
