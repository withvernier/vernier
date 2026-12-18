import * as React from "react";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";

interface UseTabDragReorderOptions<TSheet extends { id: string }> {
  sheetsRef: React.MutableRefObject<TSheet[]>;
  tabItemRefs: React.MutableRefObject<Map<string, HTMLDivElement>>;
  reorderSheet: (fromIdx: number, toIdx: number) => void;
  focusAndUnfold: (sheetId: string) => void;
  setActiveOverlay: (overlay: DeskOverlayMode) => void;
}

export function useTabDragReorder<TSheet extends { id: string }>({
  sheetsRef,
  tabItemRefs,
  reorderSheet,
  focusAndUnfold,
  setActiveOverlay,
}: UseTabDragReorderOptions<TSheet>) {
  const [draggingTab, setDraggingTab] = React.useState<{ id: string; dx: number } | null>(null);
  const tabDragCleanupRef = React.useRef<(() => void) | null>(null);
  const pointerFocusedTabRef = React.useRef<string | null>(null);

  React.useEffect(() => () => tabDragCleanupRef.current?.(), []);

  // Rock-solid pointer drag-and-reorder for tabs in the top glass rail:
  // <5px movement = instant click-to-focus; >=5px = lifts tab and live-swaps order on midpoint cross!
  const handleTabPointerDown = React.useCallback(
    (e: React.PointerEvent, sheetId: string) => {
      if (e.button !== 0) return;
      const target = e.target as HTMLElement | null;
      if (target?.closest('[data-tab-close="true"]')) return;

      e.preventDefault();
      let anchorX = e.clientX;
      let started = false;

      const teardown = () => {
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
        window.removeEventListener("pointercancel", onUp);
        tabDragCleanupRef.current = null;
        setDraggingTab(null);
      };

      const onMove = (ev: PointerEvent) => {
        const list = sheetsRef.current;
        const curIdx = list.findIndex((s) => s.id === sheetId);
        if (curIdx < 0) {
          teardown();
          return;
        }
        const dx = ev.clientX - anchorX;
        if (!started) {
          if (Math.abs(dx) < 5) return;
          started = true;
        }
        setDraggingTab({ id: sheetId, dx });

        if (curIdx > 0) {
          const prevEl = tabItemRefs.current.get(list[curIdx - 1].id);
          if (prevEl) {
            const pr = prevEl.getBoundingClientRect();
            if (ev.clientX < pr.left + pr.width * 0.55) {
              reorderSheet(curIdx, curIdx - 1);
              anchorX = ev.clientX;
              setDraggingTab({ id: sheetId, dx: 0 });
              return;
            }
          }
        }
        if (curIdx < list.length - 1) {
          const nextEl = tabItemRefs.current.get(list[curIdx + 1].id);
          if (nextEl) {
            const nr = nextEl.getBoundingClientRect();
            if (ev.clientX > nr.left + nr.width * 0.45) {
              reorderSheet(curIdx, curIdx + 1);
              anchorX = ev.clientX;
              setDraggingTab({ id: sheetId, dx: 0 });
            }
          }
        }
      };

      const onUp = () => {
        teardown();
        if (!started) {
          pointerFocusedTabRef.current = sheetId;
          setActiveOverlay(null);
          focusAndUnfold(sheetId);
        }
      };

      tabDragCleanupRef.current?.();
      tabDragCleanupRef.current = teardown;
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
      window.addEventListener("pointercancel", onUp);
    },
    [sheetsRef, tabItemRefs, reorderSheet, focusAndUnfold, setActiveOverlay],
  );

  return { draggingTab, pointerFocusedTabRef, handleTabPointerDown };
}
