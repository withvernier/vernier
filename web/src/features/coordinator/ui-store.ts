import { useStore } from "zustand";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";

export type CoordinatorWorkspaceTab =
  "chief" | "dispatches" | "intake" | "runners";
export type CoordinatorAutonomyMode =
  "strict" | "semi_auto" | "green_autopilot";
export type CoordinatorSettingsSection = "settings" | "runners" | "journal" | "plugins";

export interface CoordinatorUIState {
  liveMode: boolean;
  autonomy: CoordinatorAutonomyMode | null;
  chiefUnreadCount: number;
  pendingTab: CoordinatorWorkspaceTab | null;
  settingsOpen: boolean;
  settingsSection: CoordinatorSettingsSection;
  setLiveMode: (live: boolean) => void;
  setAutonomy: (mode: CoordinatorAutonomyMode | null) => void;
  incrementChiefUnread: (delta?: number) => void;
  resetChiefUnread: () => void;
  setPendingTab: (tab: CoordinatorWorkspaceTab | null) => void;
  consumePendingTab: () => CoordinatorWorkspaceTab | null;
  openSettings: (section?: CoordinatorSettingsSection) => void;
  closeSettings: () => void;
  setSettingsOpen: (open: boolean) => void;
  setSettingsSection: (section: CoordinatorSettingsSection) => void;
  reset: () => void;
}

const INITIAL_UI_STATE = {
  liveMode: true,
  autonomy: null as CoordinatorAutonomyMode | null,
  chiefUnreadCount: 0,
  pendingTab: null as CoordinatorWorkspaceTab | null,
  settingsOpen: false,
  settingsSection: "settings" as CoordinatorSettingsSection,
};

/**
 * Shared client UI store for the coordinator feature (live mode, autonomy mode,
 * chief unread counter, global settings modal, and pending workspace tab selection).
 */
export const coordinatorUIStore = createStore<CoordinatorUIState>()(
  subscribeWithSelector((set, get) => ({
    ...INITIAL_UI_STATE,
    setLiveMode: (live) =>
      set((state) => (state.liveMode === live ? state : { liveMode: live })),
    setAutonomy: (mode) =>
      set((state) => (state.autonomy === mode ? state : { autonomy: mode })),
    incrementChiefUnread: (delta = 1) =>
      set((state) => {
        if (!Number.isFinite(delta)) return state;
        const next = Math.max(0, state.chiefUnreadCount + delta);
        return next === state.chiefUnreadCount
          ? state
          : { chiefUnreadCount: next };
      }),
    resetChiefUnread: () =>
      set((state) =>
        state.chiefUnreadCount === 0 ? state : { chiefUnreadCount: 0 },
      ),
    setPendingTab: (tab) =>
      set((state) => (state.pendingTab === tab ? state : { pendingTab: tab })),
    consumePendingTab: () => {
      const next = get().pendingTab;
      if (next !== null) {
        set({ pendingTab: null });
      }
      return next;
    },
    openSettings: (section) =>
      set((state) => ({
        settingsOpen: true,
        settingsSection: section ?? state.settingsSection,
      })),
    closeSettings: () =>
      set((state) => (state.settingsOpen ? { settingsOpen: false } : state)),
    setSettingsOpen: (open) =>
      set((state) => (state.settingsOpen === open ? state : { settingsOpen: open })),
    setSettingsSection: (section) =>
      set((state) => (state.settingsSection === section ? state : { settingsSection: section })),
    reset: () =>
      set((state) =>
        state.liveMode === INITIAL_UI_STATE.liveMode &&
        state.autonomy === INITIAL_UI_STATE.autonomy &&
        state.chiefUnreadCount === INITIAL_UI_STATE.chiefUnreadCount &&
        state.pendingTab === INITIAL_UI_STATE.pendingTab &&
        state.settingsOpen === INITIAL_UI_STATE.settingsOpen &&
        state.settingsSection === INITIAL_UI_STATE.settingsSection
          ? state
          : { ...INITIAL_UI_STATE },
      ),
  })),
);

export function useCoordinatorUIStore<T>(
  selector: (state: CoordinatorUIState) => T,
): T {
  return useStore(coordinatorUIStore, selector);
}
