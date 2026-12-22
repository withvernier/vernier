import { RefreshCw } from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { useCoordinatorUIStore } from "@/features/coordinator/ui-store";
import { useT } from "@/lib/i18n";
import { DeskNavContext } from "@/lib/nav-graph";
import { AppDeskView, AppWorkspaceHeader } from "./app/app-workspace";
import { NewTaskDialog, ShortcutsDialog } from "./app/desk-dialogs";
import {
  deriveLiveConnectionState,
  LiveConnectionBanner,
  type LiveConnectionIndicatorState,
} from "./app/live-connection-fallback";
import {
  useAppWorkspace,
  useWorkspaceControls,
  useWorkspaceEffects,
  type AppWorkspace,
  type AppWorkspaceControls,
} from "./app/use-app-workspace";

export {
  parseHashDeepLink,
  resolveHashDeepLinkEntity,
  serializeSheetToOpenParam,
  type HashDeepLinkTarget,
} from "./app/deep-links";
export {
  hasTrailUpdates,
  pruneStaleTrails,
  TRAIL_TTL_MS,
  type PersistedTrails,
  type SavedTrail,
} from "./app/trail-storage";
export {
  deriveLiveConnectionState,
  LiveConnectionBanner,
  type AppWorkspace,
  type AppWorkspaceControls,
  type LiveConnectionIndicatorState,
};

const LazyGlobalSettingsDialog = React.lazy(() =>
  import("@/features/coordinator/global-settings-dialog").then((m) => ({
    default: m.GlobalSettingsDialog,
  })),
);

export function App() {
  const t = useT();
  const settingsOpen = useCoordinatorUIStore((s) => s.settingsOpen);
  const workspace = useAppWorkspace();
  useWorkspaceEffects(workspace);
  const controls = useWorkspaceControls(workspace);
  const {
    desk,
    navigation,
    uiUpdateAvailable,
    newTaskOpen,
    setNewTaskOpen,
    shortcutsOpen,
    setShortcutsOpen,
  } = workspace;
  const { displayProject, liveConnection } = controls;

  return (
    <DeskNavContext.Provider value={navigation.navigator}>
      <div className="relative flex h-dvh w-full flex-col overflow-hidden bg-dot-grid text-foreground">
        <AppWorkspaceHeader workspace={workspace} controls={controls} />

        <LiveConnectionBanner state={liveConnection} onRefresh={desk.refresh} />

        {uiUpdateAvailable && (
          <div className="shrink-0 mx-3 mt-1.5 flex items-center justify-between gap-3 rounded-xl border border-info-border bg-info-bg px-3.5 py-1.5 text-[12px] text-info-fg">
            <span>{t("header.uiUpdateBanner")}</span>
            <Button
              variant="outline"
              size="xs"
              onClick={() => window.location.reload()}
            >
              <RefreshCw className="size-3" />
              {t("header.uiUpdateRefresh")}
            </Button>
          </div>
        )}

        <AppDeskView workspace={workspace} controls={controls} />

        <NewTaskDialog
          open={newTaskOpen}
          onOpenChange={setNewTaskOpen}
          displayProject={displayProject}
          isMutating={desk.isMutating}
          canCreate={workspace.dataMode === "demo" || desk.liveReady}
          createTask={desk.createTask}
        />
        <ShortcutsDialog open={shortcutsOpen} onOpenChange={setShortcutsOpen} />
        {settingsOpen && (
          <React.Suspense fallback={null}>
            <LazyGlobalSettingsDialog
              isLive={workspace.dataMode === "live" && desk.liveReady}
              onOpenTask={(code) => {
                workspace.closeOverlay();
                navigation.openPrimaryEntity(code);
              }}
            />
          </React.Suspense>
        )}
      </div>
    </DeskNavContext.Provider>
  );
}
