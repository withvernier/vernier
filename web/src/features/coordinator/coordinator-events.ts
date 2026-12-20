import {
  type CoordinatorSettingsSection,
  type CoordinatorWorkspaceTab,
  coordinatorUIStore,
} from "./ui-store";

export const OPEN_COORDINATOR_EVENT = "vrn:open-coordinator";
export const OPEN_COORDINATOR_TAB_EVENT = "vrn:coordinator-tab";
export const OPEN_AGENT_CHAT_EVENT = "vrn:open-agent-chat";
export const OPEN_COORDINATOR_SETTINGS_EVENT = "vrn:open-coordinator-settings";

export type CoordinatorOpenTab = "dispatches" | "runners";

export function consumePendingCoordinatorTab(): CoordinatorWorkspaceTab | null {
  return coordinatorUIStore.getState().consumePendingTab();
}

export function setPendingCoordinatorWorkspaceTab(
  tab: CoordinatorWorkspaceTab,
): void {
  coordinatorUIStore.getState().setPendingTab(tab);
  if (typeof window !== "undefined") {
    window.dispatchEvent(
      new CustomEvent<CoordinatorWorkspaceTab>(OPEN_COORDINATOR_TAB_EVENT, {
        detail: tab,
      }),
    );
  }
}

export function requestOpenCoordinatorOverlay(tab?: CoordinatorOpenTab): void {
  if (tab) {
    coordinatorUIStore.getState().setPendingTab(tab);
  }
  if (typeof window === "undefined") return;
  const targetHash = tab === "runners" ? "#coordinator/runners" : "#coordinator";
  try {
    if (window.location.hash !== targetHash) {
      window.history.replaceState(
        window.history.state,
        "",
        `${window.location.pathname}${window.location.search}${targetHash}`,
      );
    }
  } catch {}
  window.dispatchEvent(
    new CustomEvent<CoordinatorOpenTab | undefined>(OPEN_COORDINATOR_EVENT, {
      detail: tab,
    }),
  );
  if (tab) {
    window.dispatchEvent(
      new CustomEvent<CoordinatorOpenTab>(OPEN_COORDINATOR_TAB_EVENT, {
        detail: tab,
      }),
    );
  }
}

export function requestOpenAgentChat(): void {
  if (typeof window === "undefined") return;
  try {
    if (window.location.hash !== "#chat") {
      window.history.replaceState(
        window.history.state,
        "",
        `${window.location.pathname}${window.location.search}#chat`,
      );
    }
  } catch {}
  window.dispatchEvent(new CustomEvent(OPEN_AGENT_CHAT_EVENT));
}

export function requestOpenCoordinatorSettings(
  section: CoordinatorSettingsSection = "settings",
): void {
  coordinatorUIStore.getState().openSettings(section);
  if (typeof window !== "undefined") {
    window.dispatchEvent(
      new CustomEvent<CoordinatorSettingsSection>(OPEN_COORDINATOR_SETTINGS_EVENT, {
        detail: section,
      }),
    );
  }
}

export function setCoordinatorLiveMode(live: boolean): void {
  coordinatorUIStore.getState().setLiveMode(live);
}

export function getCoordinatorLiveMode(): boolean {
  return coordinatorUIStore.getState().liveMode;
}

export function subscribeCoordinatorLiveMode(listener: () => void): () => void {
  return coordinatorUIStore.subscribe(
    (state) => state.liveMode,
    () => listener(),
  );
}
