import * as React from "react";
import { toast } from "sonner";
import { useStore } from "zustand";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";
import type { DeskInboxItem } from "@/api/desk/types";
import type { DataMode } from "@/api/use-desk-data";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import {
  createCoordinatorNotificationTracker,
  type CoordinatorNotificationTracker,
} from "@/features/coordinator/coordinator-notifications";
import { requestOpenAgentChat } from "@/features/coordinator/coordinator-events";
import { useCoordinator } from "@/features/coordinator/use-coordinator";
import {
  createBrowserNotificationTracker,
  extractPendingNotificationCandidates,
  getNotificationPermission,
  isEffectiveNotifyEnabled,
  readNotifyPreference,
  subscribeNotificationPermissionChanges,
  toggleBrowserNotifications,
  type BrowserNotificationPermission,
  type BrowserNotificationTracker,
  type PendingNotificationCandidate,
} from "@/lib/browser-notifications";
import type { StreamEntity } from "@/lib/stream-items";

export interface DeskNotificationsOptions {
  dataMode: DataMode;
  displayProject: string;
  activeBranch?: string;
  notificationsReady: boolean;
  inboxItems: DeskInboxItem[];
  entities: StreamEntity[];
  entitiesRef: React.MutableRefObject<StreamEntity[]>;
  isNativeMacApp: boolean;
  nativeNotifyEnabled: boolean;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  setActiveOverlay: React.Dispatch<React.SetStateAction<DeskOverlayMode>>;
  openPrimaryEntity: (code: string) => void;
  openStreamSheet: () => void;
}

interface DeskNotificationsUIState {
  preference: boolean;
  permission: BrowserNotificationPermission;
  isNativeMacApp: boolean;
  nativeNotifyEnabled: boolean;
  effectiveNotifyEnabled: boolean;
  setBrowserState: (preference: boolean, permission: BrowserNotificationPermission) => void;
  setPermission: (permission: BrowserNotificationPermission) => void;
  setNativeState: (isNativeMacApp: boolean, nativeNotifyEnabled: boolean) => void;
  reset: () => void;
}

function detectNativeMacApp(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.webkit?.messageHandlers?.vernierNotifyControl?.postMessage === "function"
  );
}

function computeEffectiveNotifyEnabled(params: {
  preference: boolean;
  permission: BrowserNotificationPermission;
  isNativeMacApp: boolean;
  nativeNotifyEnabled: boolean;
}): boolean {
  return params.isNativeMacApp
    ? params.nativeNotifyEnabled
    : isEffectiveNotifyEnabled(params.preference, params.permission);
}

function createInitialNotificationsState() {
  const preference = readNotifyPreference();
  const permission = getNotificationPermission();
  const isNativeMacApp = detectNativeMacApp();
  const nativeNotifyEnabled = false;
  return {
    preference,
    permission,
    isNativeMacApp,
    nativeNotifyEnabled,
    effectiveNotifyEnabled: computeEffectiveNotifyEnabled({
      preference,
      permission,
      isNativeMacApp,
      nativeNotifyEnabled,
    }),
  };
}

export const deskNotificationsStore = createStore<DeskNotificationsUIState>()(
  subscribeWithSelector((set) => ({
    ...createInitialNotificationsState(),
    setBrowserState: (preference, permission) =>
      set((state) => {
        const effectiveNotifyEnabled = computeEffectiveNotifyEnabled({
          ...state,
          preference,
          permission,
        });
        if (
          state.preference === preference &&
          state.permission === permission &&
          state.effectiveNotifyEnabled === effectiveNotifyEnabled
        ) {
          return state;
        }
        return { preference, permission, effectiveNotifyEnabled };
      }),
    setPermission: (permission) =>
      set((state) => {
        const effectiveNotifyEnabled = computeEffectiveNotifyEnabled({
          ...state,
          permission,
        });
        if (
          state.permission === permission &&
          state.effectiveNotifyEnabled === effectiveNotifyEnabled
        ) {
          return state;
        }
        return { permission, effectiveNotifyEnabled };
      }),
    setNativeState: (isNativeMacApp, nativeNotifyEnabled) =>
      set((state) => {
        const effectiveNotifyEnabled = computeEffectiveNotifyEnabled({
          ...state,
          isNativeMacApp,
          nativeNotifyEnabled,
        });
        if (
          state.isNativeMacApp === isNativeMacApp &&
          state.nativeNotifyEnabled === nativeNotifyEnabled &&
          state.effectiveNotifyEnabled === effectiveNotifyEnabled
        ) {
          return state;
        }
        return { isNativeMacApp, nativeNotifyEnabled, effectiveNotifyEnabled };
      }),
    reset: () => set(createInitialNotificationsState()),
  })),
);

export function useDeskNotifyEnabled(): boolean {
  return useStore(deskNotificationsStore, (state) => state.effectiveNotifyEnabled);
}

export async function toggleDeskNotifications(): Promise<void> {
  const { isNativeMacApp, preference } = deskNotificationsStore.getState();
  if (isNativeMacApp) {
    window.webkit?.messageHandlers?.vernierNotifyControl?.postMessage("toggle");
    return;
  }
  const outcome = await toggleBrowserNotifications({
    preferenceEnabled: preference,
  });
  deskNotificationsStore
    .getState()
    .setBrowserState(outcome.preferenceEnabled, outcome.permission);
  showToggleToast(outcome.toastKind, outcome.toastMessage);
}

function showToggleToast(kind: "info" | "success" | "warning" | "error", message: string) {
  if (kind === "success") toast.success(message);
  else if (kind === "error") toast.error(message);
  else if (kind === "warning") toast.warning(message);
  else toast.info(message);
}

function useCoordinatorNotificationsSync(params: {
  dataMode: DataMode;
  notificationScopeKey: string;
  displayProject: string;
  trimmedBranch: string;
  effectiveNotifyEnabled: boolean;
  isNativeMacApp: boolean;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  setActiveOverlay: React.Dispatch<React.SetStateAction<DeskOverlayMode>>;
}) {
  const {
    dataMode,
    notificationScopeKey,
    displayProject,
    trimmedBranch,
    effectiveNotifyEnabled,
    isNativeMacApp,
    setKitOpen,
    setActiveOverlay,
  } = params;
  const trackerRef = React.useRef<CoordinatorNotificationTracker | null>(null);
  if (!trackerRef.current) {
    trackerRef.current = createCoordinatorNotificationTracker();
  }
  const coordinator = useCoordinator(dataMode === "live", { loadRunners: false });

  React.useEffect(() => {
    trackerRef.current!.sync({
      ready: dataMode === "live" && Boolean(coordinator.status),
      scopeKey: notificationScopeKey,
      projectLabel: displayProject,
      branch: trimmedBranch || undefined,
      status: coordinator.status,
      enabled: effectiveNotifyEnabled,
      isNativeMacApp,
      onSelect: () => {
        setKitOpen(false);
        setActiveOverlay(null);
        requestOpenAgentChat();
      },
    });
  }, [
    dataMode,
    coordinator.status,
    notificationScopeKey,
    displayProject,
    trimmedBranch,
    effectiveNotifyEnabled,
    isNativeMacApp,
    setKitOpen,
    setActiveOverlay,
  ]);
}

export function useDeskNotifications({
  dataMode,
  displayProject,
  activeBranch,
  notificationsReady,
  inboxItems,
  entities,
  entitiesRef,
  isNativeMacApp,
  nativeNotifyEnabled,
  setKitOpen,
  setActiveOverlay,
  openPrimaryEntity,
  openStreamSheet,
}: DeskNotificationsOptions) {
  const notifyPreference = useStore(
    deskNotificationsStore,
    (state) => state.preference,
  );
  const notifyPermission = useStore(
    deskNotificationsStore,
    (state) => state.permission,
  );
  const effectiveNotifyEnabled = isNativeMacApp
    ? nativeNotifyEnabled
    : isEffectiveNotifyEnabled(notifyPreference, notifyPermission);
  const notifyTrackerRef = React.useRef<BrowserNotificationTracker | null>(null);
  if (!notifyTrackerRef.current) {
    notifyTrackerRef.current = createBrowserNotificationTracker();
  }

  React.useEffect(() => {
    deskNotificationsStore
      .getState()
      .setNativeState(isNativeMacApp, nativeNotifyEnabled);
  }, [isNativeMacApp, nativeNotifyEnabled]);

  React.useEffect(
    () =>
      subscribeNotificationPermissionChanges((permission) =>
        deskNotificationsStore.getState().setPermission(permission),
      ),
    [],
  );

  const pendingNotificationCandidates = React.useMemo(
    () => extractPendingNotificationCandidates(inboxItems, entities),
    [inboxItems, entities],
  );

  const handleOpenNotificationCandidate = React.useCallback(
    (candidate: PendingNotificationCandidate) => {
      setKitOpen(false);
      setActiveOverlay(null);
      if (entitiesRef.current.some((e) => e.code === candidate.code)) {
        openPrimaryEntity(candidate.code);
      } else {
        openStreamSheet();
      }
    },
    [entitiesRef, openPrimaryEntity, openStreamSheet, setActiveOverlay, setKitOpen],
  );

  const trimmedBranch = activeBranch?.trim() ?? "";
  const notificationScopeKey = `${dataMode}:${displayProject}:${trimmedBranch}`;

  React.useEffect(() => {
    const res = notifyTrackerRef.current!.sync({
      ready: notificationsReady,
      scopeKey: notificationScopeKey,
      projectLabel: displayProject,
      branch: trimmedBranch || undefined,
      candidates: pendingNotificationCandidates,
      enabled: effectiveNotifyEnabled,
      onSelect: handleOpenNotificationCandidate,
    });
    if (res.permission !== notifyPermission) {
      deskNotificationsStore.getState().setPermission(res.permission);
    }
  }, [
    notificationsReady,
    notificationScopeKey,
    displayProject,
    trimmedBranch,
    pendingNotificationCandidates,
    effectiveNotifyEnabled,
    notifyPermission,
    handleOpenNotificationCandidate,
  ]);

  useCoordinatorNotificationsSync({
    dataMode,
    notificationScopeKey,
    displayProject,
    trimmedBranch,
    effectiveNotifyEnabled,
    isNativeMacApp,
    setKitOpen,
    setActiveOverlay,
  });

  return {
    effectiveNotifyEnabled,
    toggleNotifications: toggleDeskNotifications,
  };
}

/**
 * Isolated leaf bridge that hosts browser and coordinator notification subscriptions
 * without bubbling useCoordinator updates into the root App component.
 */
export const DeskNotificationsBridge = React.memo(
  function DeskNotificationsBridge(props: DeskNotificationsOptions): null {
    useDeskNotifications(props);
    return null;
  },
);
