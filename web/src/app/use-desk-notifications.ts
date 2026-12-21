import * as React from "react";
import { toast } from "sonner";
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

interface DeskNotificationsOptions {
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
  const [notifyPreference, setNotifyPreference] = React.useState<boolean>(() =>
    readNotifyPreference(),
  );
  const [notifyPermission, setNotifyPermission] =
    React.useState<BrowserNotificationPermission>(() => getNotificationPermission());
  const effectiveNotifyEnabled = isNativeMacApp
    ? nativeNotifyEnabled
    : isEffectiveNotifyEnabled(notifyPreference, notifyPermission);
  const notifyTrackerRef = React.useRef<BrowserNotificationTracker | null>(null);
  if (!notifyTrackerRef.current) {
    notifyTrackerRef.current = createBrowserNotificationTracker();
  }

  React.useEffect(
    () => subscribeNotificationPermissionChanges(setNotifyPermission),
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
      setNotifyPermission(res.permission);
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

  const toggleNotifications = async () => {
    if (isNativeMacApp) {
      window.webkit?.messageHandlers?.vernierNotifyControl?.postMessage("toggle");
      return;
    }
    const outcome = await toggleBrowserNotifications({
      preferenceEnabled: notifyPreference,
    });
    setNotifyPreference(outcome.preferenceEnabled);
    setNotifyPermission(outcome.permission);
    showToggleToast(outcome.toastKind, outcome.toastMessage);
  };

  return { effectiveNotifyEnabled, toggleNotifications };
}
