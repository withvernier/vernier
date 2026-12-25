import { useStore } from "zustand";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";
import type { RiskLevel } from "@/data/mock-desk-types";
import type { StreamScope } from "@/features/desk/stream-sheet";
import type { DecisionLevel } from "@/lib/color-coding";

export type StreamFilterUpdater<T> = T | ((current: T) => T);

export interface StreamFilterValues {
  scope: StreamScope;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
}

export interface StreamFilterState extends StreamFilterValues {
  setScope: (next: StreamFilterUpdater<StreamScope>) => void;
  setQuery: (next: StreamFilterUpdater<string>) => void;
  setLevels: (next: StreamFilterUpdater<DecisionLevel[]>) => void;
  setRisks: (next: StreamFilterUpdater<RiskLevel[]>) => void;
  reset: () => void;
}

const EMPTY_LEVELS: DecisionLevel[] = [];
const EMPTY_RISKS: RiskLevel[] = [];

export const INITIAL_STREAM_FILTERS: StreamFilterValues = {
  scope: "active",
  query: "",
  levels: EMPTY_LEVELS,
  risks: EMPTY_RISKS,
};

function arraysEqual<T>(a: readonly T[], b: readonly T[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

/**
 * Isolated external store for stream search and filter controls.
 * Prevents typing in the stream search input or toggling filter chips from
 * triggering root App, header, or unrelated overlay/sheet reconciliations.
 */
export const streamFilterStore = createStore<StreamFilterState>()(
  subscribeWithSelector((set) => ({
    ...INITIAL_STREAM_FILTERS,
    setScope: (next) =>
      set((state) => {
        const resolved = typeof next === "function" ? next(state.scope) : next;
        return resolved === state.scope ? state : { scope: resolved };
      }),
    setQuery: (next) =>
      set((state) => {
        const resolved = typeof next === "function" ? next(state.query) : next;
        return resolved === state.query ? state : { query: resolved };
      }),
    setLevels: (next) =>
      set((state) => {
        const resolved = typeof next === "function" ? next(state.levels) : next;
        return arraysEqual(resolved, state.levels) ? state : { levels: resolved };
      }),
    setRisks: (next) =>
      set((state) => {
        const resolved = typeof next === "function" ? next(state.risks) : next;
        return arraysEqual(resolved, state.risks) ? state : { risks: resolved };
      }),
    reset: () =>
      set((state) =>
        state.scope === INITIAL_STREAM_FILTERS.scope &&
        state.query === INITIAL_STREAM_FILTERS.query &&
        state.levels.length === 0 &&
        state.risks.length === 0
          ? state
          : {
              scope: INITIAL_STREAM_FILTERS.scope,
              query: INITIAL_STREAM_FILTERS.query,
              levels: EMPTY_LEVELS,
              risks: EMPTY_RISKS,
            },
      ),
  })),
);

export function useStreamFilterStore<T>(
  selector: (state: StreamFilterState) => T,
): T {
  return useStore(streamFilterStore, selector);
}

export function getStreamFilterState(): StreamFilterState {
  return streamFilterStore.getState();
}

export function setStreamScope(next: StreamFilterUpdater<StreamScope>): void {
  streamFilterStore.getState().setScope(next);
}

export function setStreamQuery(next: StreamFilterUpdater<string>): void {
  streamFilterStore.getState().setQuery(next);
}

export function setStreamLevels(
  next: StreamFilterUpdater<DecisionLevel[]>,
): void {
  streamFilterStore.getState().setLevels(next);
}

export function setStreamRisks(next: StreamFilterUpdater<RiskLevel[]>): void {
  streamFilterStore.getState().setRisks(next);
}

export function resetStreamFilters(): void {
  streamFilterStore.getState().reset();
}
