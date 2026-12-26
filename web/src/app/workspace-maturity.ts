import * as React from "react";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";

/**
 * Organic progressive disclosure layers for the Vernier workspace.
 * Strictly follows ADR-0048 (No Human Surveillance): computed exclusively from
 * objective project artifacts and workspace/agent state — never from human
 * click timing, reading duration, approval streaks, or behavioral metrics.
 */
export type WorkspaceMaturityLayer =
  | "day1_pair"
  | "parallel_waves"
  | "team_specs";

export type WorkspaceConnectionMode = "local" | "remote" | "demo";

export interface WorkspaceMaturitySignals {
  hasSpecs: boolean;
  hasWaves: boolean;
  isTeamMode: boolean;
  hasExternalSignals: boolean;
  showAllPanels?: boolean;
}

export interface WorkspaceMaturityTaskFact {
  parts?: ReadonlyArray<unknown> | null;
}

export interface WorkspaceMaturityInput {
  /** Number of OpenSpec / ADR / C4 architecture documents in the project. */
  specDocsCount?: number;
  /** Explicit artifact presence flags from repository/onboarding inspection. */
  hasOpenspec?: boolean;
  hasAdrs?: boolean;
  hasC4Architecture?: boolean;
  /** Active/open project tasks inspected solely for multi-part decomposition. */
  tasks?: ReadonlyArray<WorkspaceMaturityTaskFact> | null;
  /** Number of concurrently running agent work runs. */
  activeRunsCount?: number;
  /** Coordinator operating mode ("off" | "observe" | "suggest" | "armed"). */
  coordinatorMode?: string | null;
  /** Workspace connection mode ("local" | "remote" | "demo"). */
  mode?: WorkspaceConnectionMode | string | null;
  /** Number of distinct human actors / collaborators configured in the workspace. */
  humanActorsCount?: number;
  /** Number of external intake signals (GitHub, Jira, Sentry, webhooks, etc.). */
  externalSignalsCount?: number;
  /** Operator escape hatch that reveals all secondary contours regardless of layer. */
  showAllPanels?: boolean;
}

export interface WorkspaceMaturityVisibility {
  showBatchControls: boolean;
  showTerritorySpecs: boolean;
  showExternalSignals: boolean;
  showTeamReview: boolean;
  showAdvancedAutonomy: boolean;
}

export interface WorkspaceMaturityState extends WorkspaceMaturityVisibility {
  layer: WorkspaceMaturityLayer;
  signals: WorkspaceMaturitySignals;
}

export const WORKSPACE_MATURITY_SIGNAL_KEYS = [
  "hasSpecs",
  "hasWaves",
  "isTeamMode",
  "hasExternalSignals",
  "showAllPanels",
] as const;

const SHOW_ALL_STORAGE_KEY = "vrn-workspace-show-all-panels";

function readStoredShowAllPreference(): boolean {
  if (typeof window === "undefined") return false;
  try {
    return window.localStorage.getItem(SHOW_ALL_STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

function writeStoredShowAllPreference(normalized: boolean): void {
  if (typeof window === "undefined") return;
  try {
    if (normalized) {
      window.localStorage.setItem(SHOW_ALL_STORAGE_KEY, "1");
    } else {
      window.localStorage.removeItem(SHOW_ALL_STORAGE_KEY);
    }
  } catch {
    // Ignore storage quota / privacy mode errors.
  }
}

export interface WorkspaceMaturityStoreState {
  showAllPanels: boolean;
  setShowAllPanels: (next: boolean) => void;
}

export const workspaceMaturityStore =
  createStore<WorkspaceMaturityStoreState>()(
    subscribeWithSelector((set) => ({
      showAllPanels: readStoredShowAllPreference(),
      setShowAllPanels: (next) => {
        const normalized = Boolean(next);
        set((state) => {
          if (state.showAllPanels === normalized) return state;
          writeStoredShowAllPreference(normalized);
          return { showAllPanels: normalized };
        });
      },
    })),
  );

export function getShowAllPanelsPreference(): boolean {
  return workspaceMaturityStore.getState().showAllPanels;
}

export function setShowAllPanelsPreference(next: boolean): void {
  workspaceMaturityStore.getState().setShowAllPanels(next);
}

function toNonNegativeCount(raw: number | undefined): number {
  if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) return 0;
  return Math.floor(raw);
}

function isWaveCoordinatorMode(mode?: string | null): boolean {
  const normalized = (mode ?? "").trim().toLowerCase();
  return normalized === "suggest" || normalized === "armed";
}

function isRemoteMode(mode?: string | null): boolean {
  return (mode ?? "").trim().toLowerCase() === "remote";
}

export function extractWorkspaceMaturitySignals(
  input: WorkspaceMaturityInput = {},
): WorkspaceMaturitySignals {
  const hasSpecs =
    toNonNegativeCount(input.specDocsCount) > 0 ||
    Boolean(input.hasOpenspec) ||
    Boolean(input.hasAdrs) ||
    Boolean(input.hasC4Architecture);

  const hasMultiPartTask = Boolean(
    input.tasks?.some((task) => Array.isArray(task.parts) && task.parts.length > 1),
  );
  const hasWaves =
    hasMultiPartTask ||
    toNonNegativeCount(input.activeRunsCount) > 1 ||
    isWaveCoordinatorMode(input.coordinatorMode);

  const isTeamMode =
    isRemoteMode(input.mode) || toNonNegativeCount(input.humanActorsCount) > 1;

  const hasExternalSignals = toNonNegativeCount(input.externalSignalsCount) > 0;

  return {
    hasSpecs,
    hasWaves,
    isTeamMode,
    hasExternalSignals,
    showAllPanels: Boolean(input.showAllPanels),
  };
}

export function resolveWorkspaceMaturityFromSignals(
  signals: WorkspaceMaturitySignals,
): WorkspaceMaturityState {
  const layer: WorkspaceMaturityLayer =
    signals.hasSpecs || signals.isTeamMode
      ? "team_specs"
      : signals.hasWaves
        ? "parallel_waves"
        : "day1_pair";

  const showAll = Boolean(signals.showAllPanels);

  return {
    layer,
    signals: {
      hasSpecs: Boolean(signals.hasSpecs),
      hasWaves: Boolean(signals.hasWaves),
      isTeamMode: Boolean(signals.isTeamMode),
      hasExternalSignals: Boolean(signals.hasExternalSignals),
      showAllPanels: showAll,
    },
    showBatchControls: showAll || signals.hasWaves,
    showTerritorySpecs: showAll || signals.hasSpecs,
    showExternalSignals: showAll || signals.hasExternalSignals,
    showTeamReview: showAll || signals.isTeamMode,
    showAdvancedAutonomy: showAll || layer !== "day1_pair",
  };
}

/**
 * Pure deterministic computation of workspace maturity layer and secondary
 * contour visibility from objective project artifacts and state.
 */
export function computeWorkspaceMaturity(
  input: WorkspaceMaturityInput = {},
): WorkspaceMaturityState {
  return resolveWorkspaceMaturityFromSignals(
    extractWorkspaceMaturitySignals(input),
  );
}

export interface UseWorkspaceMaturityResult extends WorkspaceMaturityState {
  showAllPanels: boolean;
  setShowAllPanels: (next: boolean) => void;
  toggleShowAllPanels: () => void;
}

/**
 * React hook for organic progressive disclosure across the workspace.
 * If `input.showAllPanels` is explicitly passed, it overrides the local preference.
 */
export function useWorkspaceMaturity(
  input: WorkspaceMaturityInput = {},
): UseWorkspaceMaturityResult {
  const storedShowAll = React.useSyncExternalStore(
    workspaceMaturityStore.subscribe,
    getShowAllPanelsPreference,
    getShowAllPanelsPreference,
  );
  const effectiveShowAll =
    input.showAllPanels !== undefined ? Boolean(input.showAllPanels) : storedShowAll;

  const specDocsCount = input.specDocsCount;
  const hasOpenspec = input.hasOpenspec;
  const hasAdrs = input.hasAdrs;
  const hasC4Architecture = input.hasC4Architecture;
  const tasks = input.tasks;
  const activeRunsCount = input.activeRunsCount;
  const coordinatorMode = input.coordinatorMode;
  const mode = input.mode;
  const humanActorsCount = input.humanActorsCount;
  const externalSignalsCount = input.externalSignalsCount;

  const maturity = React.useMemo(
    () =>
      computeWorkspaceMaturity({
        specDocsCount,
        hasOpenspec,
        hasAdrs,
        hasC4Architecture,
        tasks,
        activeRunsCount,
        coordinatorMode,
        mode,
        humanActorsCount,
        externalSignalsCount,
        showAllPanels: effectiveShowAll,
      }),
    [
      specDocsCount,
      hasOpenspec,
      hasAdrs,
      hasC4Architecture,
      tasks,
      activeRunsCount,
      coordinatorMode,
      mode,
      humanActorsCount,
      externalSignalsCount,
      effectiveShowAll,
    ],
  );

  const toggleShowAllPanels = React.useCallback(() => {
    setShowAllPanelsPreference(!getShowAllPanelsPreference());
  }, []);

  return {
    ...maturity,
    showAllPanels: effectiveShowAll,
    setShowAllPanels: setShowAllPanelsPreference,
    toggleShowAllPanels,
  };
}
