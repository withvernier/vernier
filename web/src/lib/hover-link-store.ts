import { useStore } from "zustand";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";

type Listener = (sheetId: string | null) => void;

export type HoveredSheetUpdater =
  string | null | ((cur: string | null) => string | null);

export interface HoverLinkState {
  hoveredSheetId: string | null;
  setHoveredSheetId: (next: HoveredSheetUpdater) => void;
  reset: () => void;
}

/**
 * Selective external store for cross-sheet hover linking.
 * Prevents hovering Stream rows / Connections Rail cards / top tabs from triggering
 * full React reconciliations of App, SlidingDesk, EntitySheet, or DiffSheet.
 */
export const hoverLinkStore = createStore<HoverLinkState>()(
  subscribeWithSelector((set) => ({
    hoveredSheetId: null,
    setHoveredSheetId: (next) =>
      set((state) => {
        const resolved =
          typeof next === "function" ? next(state.hoveredSheetId) : next;
        return resolved === state.hoveredSheetId
          ? state
          : { hoveredSheetId: resolved };
      }),
    reset: () =>
      set((state) =>
        state.hoveredSheetId === null ? state : { hoveredSheetId: null },
      ),
  })),
);

export function useHoverLinkStore<T>(
  selector: (state: HoverLinkState) => T,
): T {
  return useStore(hoverLinkStore, selector);
}

export function getHoveredLinkSheet(): string | null {
  return hoverLinkStore.getState().hoveredSheetId;
}

export function setHoveredLinkSheet(next: HoveredSheetUpdater): void {
  hoverLinkStore.getState().setHoveredSheetId(next);
}

export function subscribeHoveredLinkSheet(listener: Listener): () => void {
  return hoverLinkStore.subscribe(
    (state) => state.hoveredSheetId,
    (sheetId) => listener(sheetId),
  );
}

export function useHoveredLinkSheet(): string | null {
  return useHoverLinkStore((state) => state.hoveredSheetId);
}
