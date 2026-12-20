import { subscribeHoveredLinkSheet } from "@/lib/hover-link-store";

const DIRECT_ATTR_FILTER = [
  "data-exiting",
  "data-dragging",
  "data-sheet-id",
  "data-collapsed",
  "data-focused",
  "data-flow-active",
  "style",
];

const TRACK_ATTR_FILTER = [
  "data-exiting",
  "data-dragging",
  "data-sheet-id",
  "data-flow-active",
  "style",
];

function isRelevantFlowScroll(e: Event, trackEl: HTMLDivElement): boolean {
  const target = e.target;
  if (target === trackEl) return true;
  if (
    target instanceof Element &&
    (target.hasAttribute("data-ghost-scroll") ||
      target.hasAttribute("data-stream-scroll") ||
      Boolean(target.closest("[data-ghost-column]")) ||
      Boolean(target.closest('[data-sheet-id="stream"]')))
  ) {
    return true;
  }
  return false;
}

export function attachDeskFlowObservers(
  containerEl: HTMLDivElement,
  trackEl: HTMLDivElement,
  scheduleSettle: (durationMs?: number) => void,
) {
  const resizeObserver = new ResizeObserver(() => {
    scheduleSettle(280);
  });
  resizeObserver.observe(containerEl);
  resizeObserver.observe(trackEl);

  const childMutationObserver = new MutationObserver(() => {
    scheduleSettle(420);
  });

  const observedChildren = new Set<Element>();
  const syncObservedChildren = () => {
    const targets = trackEl.querySelectorAll(
      "[data-sheet-id], [data-ghost-column]",
    );
    const nextSet = new Set<Element>(targets);
    for (const el of observedChildren) {
      if (!nextSet.has(el)) {
        resizeObserver.unobserve(el);
        observedChildren.delete(el);
      }
    }
    for (const el of nextSet) {
      if (!observedChildren.has(el)) {
        resizeObserver.observe(el);
        observedChildren.add(el);
      }
    }

    childMutationObserver.disconnect();
    for (const child of Array.from(trackEl.children)) {
      if (!(child instanceof HTMLElement)) continue;
      if (child.hasAttribute("data-sheet-id")) {
        childMutationObserver.observe(child, {
          attributes: true,
          attributeFilter: DIRECT_ATTR_FILTER,
        });
      } else if (child.hasAttribute("data-ghost-column")) {
        childMutationObserver.observe(child, {
          childList: true,
          attributes: true,
          attributeFilter: DIRECT_ATTR_FILTER,
        });
      }
    }
  };
  syncObservedChildren();

  const mutationObserver = new MutationObserver(() => {
    syncObservedChildren();
    scheduleSettle(420);
  });
  mutationObserver.observe(trackEl, {
    childList: true,
    attributes: true,
    attributeFilter: TRACK_ATTR_FILTER,
  });

  return () => {
    resizeObserver.disconnect();
    mutationObserver.disconnect();
    childMutationObserver.disconnect();
  };
}

type DeskFlowEvents = {
  syncNow: () => void;
  scheduleSettle: (durationMs?: number) => void;
  scheduleSingle: () => void;
  onHover: (target: string | null) => void;
};

export function attachDeskFlowEvents(
  trackEl: HTMLDivElement,
  { syncNow, scheduleSettle, scheduleSingle, onHover }: DeskFlowEvents,
) {
  // Only horizontal track scrolling or right ghost-column scrolling moves wire anchor coordinates!
  // Open-sheet wires anchor to scroll-invariant sheet headers (y = top + 24px), so vertical reading
  // inside DiffSheet / EntitySheet / StreamSheet requires 0 layout work and never drifts.
  // On relevant scroll, sync synchronously inside the scroll event (0-frame lag before paint!)
  // so ports stay physically locked to cards during fast wheel/trackpad scrolling.
  const onScroll = (e: Event) => {
    if (isRelevantFlowScroll(e, trackEl)) {
      syncNow();
    }
  };
  const onScrollEnd = (e: Event) => {
    if (isRelevantFlowScroll(e, trackEl)) scheduleSettle(90);
  };
  const onToggle = () => scheduleSettle(220);
  const onWindowResize = () => scheduleSettle(320);

  // Zero-re-render bidirectional hover resonance:
  // Highlights matching open sheet, right-rail ghost card, AND Passport chips directly via DOM attribute!
  let prevLinkedEls: Element[] = [];
  const unsubscribeHover = subscribeHoveredLinkSheet((nextId) => {
    onHover(nextId);
    for (const el of prevLinkedEls) {
      el.removeAttribute("data-linked");
    }
    prevLinkedEls = [];
    if (nextId) {
      const escaped = CSS.escape(nextId);
      const matches = trackEl.querySelectorAll(
        `[data-sheet-id="${escaped}"], [data-flow-ghost-target="${escaped}"], [data-passport-link="${escaped}"]`,
      );
      matches.forEach((el) => {
        el.setAttribute("data-linked", "true");
        prevLinkedEls.push(el);
      });
    }
    scheduleSingle();
  });

  trackEl.addEventListener("scroll", onScroll, {
    passive: true,
    capture: true,
  });
  trackEl.addEventListener("scrollend", onScrollEnd, {
    passive: true,
    capture: true,
  });
  trackEl.addEventListener("toggle", onToggle, {
    passive: true,
    capture: true,
  });
  window.addEventListener("resize", onWindowResize, { passive: true });

  return {
    detachHover() {
      unsubscribeHover();
      for (const el of prevLinkedEls) el.removeAttribute("data-linked");
    },
    detachListeners() {
      trackEl.removeEventListener("scroll", onScroll, { capture: true });
      trackEl.removeEventListener("scrollend", onScrollEnd, { capture: true });
      trackEl.removeEventListener("toggle", onToggle, { capture: true });
      window.removeEventListener("resize", onWindowResize);
    },
  };
}
