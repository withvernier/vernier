import * as React from "react";
import { AlertTriangle, RefreshCw } from "lucide-react";
import { hasUIUpdate, subscribeToUIVersion } from "@/api/mutator";
import { useDeskData, type DataMode } from "@/api/use-desk-data";
import { Button } from "@/components/ui/button";
import type { RiskLevel } from "@/data/mock-desk-types";
import { GlobalSettingsDialog } from "@/features/coordinator/global-settings-dialog";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { StreamScope } from "@/features/desk/stream-sheet";
import type { DecisionLevel } from "@/lib/color-coding";
import { DeskNavContext } from "@/lib/nav-graph";
import { buildRealityGraph, type GraphLens } from "@/lib/reality-graph";
import { buildStreamEntities, reuseUnchangedEntities, type StreamEntity } from "@/lib/stream-items";
import { dismissBootSplash } from "./app/boot-splash";
import {
  clearOverlayDeepLinkHash,
  parseInitialOverlayDeepLink,
} from "./app/deep-links";
import { NewTaskDialog, ShortcutsDialog } from "./app/desk-dialogs";
import { AppDeskView, AppWorkspaceHeader } from "./app/app-workspace";
import type { ProjectItem } from "./app/workspace-rail";
import { useDeskNavigation } from "./app/use-desk-navigation";
import { useDeskNotifications } from "./app/use-desk-notifications";
import { useDeskPalette } from "./app/use-desk-palette";
import { useDeskShortcuts } from "./app/use-desk-shortcuts";
import { useMacosBridge } from "./app/use-macos-bridge";
import { useThemePreference } from "./app/theme";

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

const DEMO_PROJECTS: ProjectItem[] = [
  { id: "vernier", name: "vernier", branch: "main" },
  { id: "core", name: "acme-core-api", branch: "release/2.4" },
];

const STORAGE_MODE = "vrn-next-ui-mode";

function initialDataMode(): DataMode {
  if (typeof window === "undefined") return "live";
  const q = new URLSearchParams(window.location.search).get("mode");
  if (q === "demo" || q === "live") return q;
  try {
    const saved = localStorage.getItem(STORAGE_MODE);
    if (saved === "demo" || saved === "live") return saved;
  } catch {}
  return "live";
}

function isHqOverlay(mode: DeskOverlayMode): boolean {
  return mode?.kind === "coordinator" || mode?.kind === "today";
}

function useOverlayState(
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>,
) {
  const [activeOverlay, setActiveOverlay] = React.useState<DeskOverlayMode>(
    parseInitialOverlayDeepLink,
  );
  const openOverlay = React.useCallback(
    (target: Exclude<DeskOverlayMode, null>) => {
      setKitOpen(false);
      setActiveOverlay(target);
    },
    [setKitOpen],
  );
  const toggleOverlay = React.useCallback(
    (target: Exclude<DeskOverlayMode, null>) => {
      setKitOpen(false);
      setActiveOverlay((cur) => {
        if (
          cur?.kind === target.kind ||
          (isHqOverlay(cur) && isHqOverlay(target))
        ) {
          clearOverlayDeepLinkHash();
          return null;
        }
        return target;
      });
    },
    [setKitOpen],
  );
  const closeOverlay = React.useCallback(() => {
    clearOverlayDeepLinkHash();
    setActiveOverlay(null);
  }, []);
  return {
    activeOverlay,
    setActiveOverlay,
    openOverlay,
    toggleOverlay,
    closeOverlay,
  };
}

export interface LiveConnectionIndicatorState {
  tone: "verified" | "degraded" | "error" | "demo";
  dotClass: string;
  showDisconnectBanner: boolean;
  label: string;
  detail: string;
}

export function deriveLiveConnectionState(params: {
  dataMode: DataMode;
  sseConnected: boolean;
  liveReady: boolean;
  liveError: boolean;
  liveLoading?: boolean;
}): LiveConnectionIndicatorState {
  if (params.dataMode !== "live") {
    return {
      tone: "demo",
      dotClass: "bg-muted-foreground",
      showDisconnectBanner: false,
      label: "Demo",
      detail: "Демо-режим",
    };
  }
  if (params.liveError) {
    return {
      tone: "error",
      dotClass: "bg-danger-fg",
      showDisconnectBanner: true,
      label: "Нет связи с vrn-desk",
      detail: "Запрос состояния завершился ошибкой · автоповтор каждые 5с",
    };
  }
  if (params.sseConnected && params.liveReady && !params.liveError) {
    return {
      tone: "verified",
      dotClass: "bg-success-fg",
      showDisconnectBanner: false,
      label: "Live",
      detail: "SSE подключён",
    };
  }
  return {
    tone: "degraded",
    dotClass: "bg-warning-fg animate-pulse",
    showDisconnectBanner: !params.liveLoading,
    label: "SSE разорван",
    detail: "Данные могут быть устаревшими · опрос каждые 5с",
  };
}

export function LiveConnectionBanner({
  state,
  onRefresh,
}: {
  state: LiveConnectionIndicatorState;
  onRefresh?: () => void;
}) {
  if (!state.showDisconnectBanner) return null;
  const isError = state.tone === "error";
  return (
    <div
      role={isError ? "alert" : "status"}
      data-live-connection-badge={isError ? "error" : "disconnected"}
      className={
        isError
          ? "shrink-0 mx-3 mt-1.5 flex items-center justify-between gap-3 rounded-xl border border-danger-border bg-danger-bg px-3.5 py-1.5 text-[12px] text-danger-fg"
          : "shrink-0 mx-3 mt-1.5 flex items-center justify-between gap-3 rounded-xl border border-warning-border bg-warning-bg px-3.5 py-1.5 text-[12px] text-warning-fg"
      }
    >
      <span className="inline-flex items-center gap-2 min-w-0">
        <AlertTriangle className="size-3.5 shrink-0" />
        <span className="font-medium shrink-0">{state.label}</span>
        <span className="truncate opacity-85">· {state.detail}</span>
      </span>
      {onRefresh && (
        <Button variant="outline" size="xs" onClick={onRefresh}>
          <RefreshCw className="size-3" />
          Обновить
        </Button>
      )}
    </div>
  );
}

function useAppWorkspace() {
  const [dataMode, setDataMode] = React.useState<DataMode>(initialDataMode);
  const theme = useThemePreference();
  const [project, setProject] = React.useState<ProjectItem>(DEMO_PROJECTS[0]);
  const [kitOpen, setKitOpen] = React.useState(() =>
    typeof window !== "undefined"
      ? new URLSearchParams(window.location.search).get("kit") === "1"
      : false,
  );
  const {
    activeOverlay,
    setActiveOverlay,
    openOverlay,
    toggleOverlay,
    closeOverlay,
  } = useOverlayState(setKitOpen);
  const [scope, setScope] = React.useState<StreamScope>("active");
  const [query, setQuery] = React.useState("");
  const [levels, setLevels] = React.useState<DecisionLevel[]>([]);
  const [risks, setRisks] = React.useState<RiskLevel[]>([]);
  const [graphLens, setGraphLens] = React.useState<GraphLens | undefined>(
    undefined,
  );
  const [newTaskOpen, setNewTaskOpen] = React.useState(false);
  const [shortcutsOpen, setShortcutsOpen] = React.useState(false);
  const [uiUpdateAvailable, setUiUpdateAvailable] = React.useState(hasUIUpdate);

  const searchInputRef = React.useRef<HTMLInputElement>(null);
  const desk = useDeskData(dataMode);

  const entitiesRef = React.useRef<StreamEntity[]>([]);
  const entities = React.useMemo(() => {
    const next = buildStreamEntities(desk.tasks, desk.inboxItems, desk.liveReviews);
    return reuseUnchangedEntities(entitiesRef.current, next);
  }, [desk.tasks, desk.inboxItems, desk.liveReviews]);
  entitiesRef.current = entities;

  const realityGraph = React.useMemo(
    () =>
      buildRealityGraph({
        entities,
        docs: desk.knowledgeDocs,
        reflexion: desk.graphInputs.reflexion,
        checklists: desk.graphInputs.checklists,
        claims: desk.graphInputs.claims,
      }),
    [entities, desk.knowledgeDocs, desk.graphInputs],
  );

  const pendingCount = React.useMemo(
    () => entities.filter((e) => e.isPending).length,
    [entities],
  );

  const navigation = useDeskNavigation({
    dataMode,
    entities,
    docs: desk.knowledgeDocs,
    liveReady: desk.liveReady,
    rev: desk.rev,
    setKitOpen,
    setActiveOverlay,
  });
  return {
    dataMode,
    setDataMode,
    themePreference: theme.preference,
    activeThemePreset: theme.preset,
    systemThemePreset: theme.systemPreset,
    dark: theme.dark,
    setThemePreference: theme.setPreference,
    toggleTheme: theme.toggleLightDark,
    project,
    setProject,
    kitOpen,
    setKitOpen,
    activeOverlay,
    setActiveOverlay,
    openOverlay,
    toggleOverlay,
    closeOverlay,
    scope,
    setScope,
    query,
    setQuery,
    levels,
    setLevels,
    risks,
    setRisks,
    graphLens,
    setGraphLens,
    newTaskOpen,
    setNewTaskOpen,
    shortcutsOpen,
    setShortcutsOpen,
    uiUpdateAvailable,
    setUiUpdateAvailable,
    searchInputRef,
    desk,
    entities,
    entitiesRef,
    realityGraph,
    pendingCount,
    navigation,
  };
}

export type AppWorkspace = ReturnType<typeof useAppWorkspace>;

function useWorkspaceEffects({
  setUiUpdateAvailable,
  dataMode,
  desk,
  entities,
}: AppWorkspace) {
  React.useEffect(
    () => subscribeToUIVersion(() => setUiUpdateAvailable(true)),
    [setUiUpdateAvailable],
  );

  // Dismiss pre-React Vernier calibration splash smoothly once data is hydrated (with a 2.2s safety cap).
  React.useEffect(() => {
    const ready = dataMode === "demo" || desk.liveReady || entities.length > 0;
    if (ready) {
      dismissBootSplash(
        desk.rev > 0 ? `ревизия r${desk.rev}` : "готов к работе",
      );
      return;
    }
    const fallback = window.setTimeout(
      () => dismissBootSplash("готов к работе"),
      2200,
    );
    return () => window.clearTimeout(fallback);
  }, [dataMode, desk.liveReady, desk.rev, entities.length]);

  React.useEffect(() => {
    try {
      localStorage.setItem(STORAGE_MODE, dataMode);
    } catch {}
  }, [dataMode]);
}

function useWorkspaceNotifications(
  {
    dataMode,
    desk,
    entities,
    pendingCount,
    setKitOpen,
    setActiveOverlay,
    toggleOverlay,
    setNewTaskOpen,
    toggleTheme,
    entitiesRef,
    navigation,
  }: AppWorkspace,
  displayProject: string,
  activeBranch: string,
) {
  const { openPrimaryEntity, openStreamSheet } = navigation;
  const notificationsReady =
    dataMode === "live"
      ? desk.liveReady
      : desk.inboxItems.length > 0 || entities.length > 0;

  const { isNativeMacApp, nativeNotifyEnabled } = useMacosBridge({
    displayProject,
    activeBranch,
    pendingCount,
    entities,
    notificationsReady,
    setKitOpen,
    setActiveOverlay,
    toggleOverlay,
    openPrimaryEntity,
    openStreamSheet,
    setNewTaskOpen,
    toggleTheme,
    refresh: desk.refresh,
  });

  const { effectiveNotifyEnabled, toggleNotifications } = useDeskNotifications({
    dataMode,
    displayProject,
    activeBranch,
    notificationsReady,
    inboxItems: desk.inboxItems,
    entities,
    entitiesRef,
    isNativeMacApp,
    nativeNotifyEnabled,
    setKitOpen,
    setActiveOverlay,
    openPrimaryEntity,
    openStreamSheet,
  });

  return { effectiveNotifyEnabled, toggleNotifications };
}

function useWorkspaceControls(workspace: AppWorkspace) {
  const {
    dataMode,
    setDataMode,
    themePreference,
    activeThemePreset,
    dark,
    setThemePreference,
    toggleTheme,
    project,
    desk,
    entities,
    realityGraph,
    pendingCount,
    setKitOpen,
    activeOverlay,
    setActiveOverlay,
    toggleOverlay,
    closeOverlay,
    newTaskOpen,
    setNewTaskOpen,
    shortcutsOpen,
    setShortcutsOpen,
    searchInputRef,
    setScope,
    navigation,
  } = workspace;
  const {
    openPrimaryEntity,
    openStreamSheet,
    openTodaySheet,
    stackC4Sheet,
    stackDocSheet,
  } = navigation;
  const liveBranch = desk.activeBranch || desk.baseBranch || "";
  const availableProjects = React.useMemo<ProjectItem[]>(() => {
    if (dataMode === "demo") return DEMO_PROJECTS;
    const liveName = desk.projectName?.trim() || "Vernier Desk";
    return [{ id: "live", name: liveName, branch: liveBranch }];
  }, [dataMode, desk.projectName, liveBranch]);

  const displayProject =
    dataMode === "live" ? availableProjects[0].name : project.name;
  const activeBranch = dataMode === "live" ? desk.activeBranch : project.branch;
  const baseBranch = dataMode === "live" ? desk.baseBranch : project.branch;
  const checkoutBranch = dataMode === "live" ? desk.checkoutBranch : "";
  const checkoutDirty = dataMode === "live" ? desk.checkoutDirty : false;

  const { effectiveNotifyEnabled, toggleNotifications } =
    useWorkspaceNotifications(workspace, displayProject, activeBranch);

  const handleScopeChange = React.useCallback(
    (next: StreamScope) => {
      setScope(next);
      if (next === "pending" && pendingCount === 0) {
        openTodaySheet();
      }
    },
    [pendingCount, openTodaySheet, setScope],
  );

  useDeskShortcuts({
    activeOverlay,
    closeOverlay,
    toggleOverlay,
    openStreamSheet,
    searchInputRef,
    newTaskOpen,
    setNewTaskOpen,
    shortcutsOpen,
    setShortcutsOpen,
    toggleTheme,
  });

  const paletteActions = useDeskPalette({
    openFile: navigation.navigator.openFile,
    entities,
    c4Nodes: realityGraph.c4Nodes,
    docs: desk.knowledgeDocs,
    dataMode,
    dark,
    themePreference,
    activeThemePreset,
    setActiveOverlay,
    setNewTaskOpen,
    setDataMode,
    setThemePreference,
    toggleTheme,
    setKitOpen,
    openStreamSheet,
    openPrimaryEntity,
    stackC4Sheet,
    stackDocSheet,
  });

  const liveConnection = deriveLiveConnectionState({
    dataMode,
    sseConnected: desk.sseConnected,
    liveReady: desk.liveReady,
    liveError: desk.liveError,
    liveLoading: desk.liveLoading,
  });
  const statusDotClass = liveConnection.dotClass;
  return {
    availableProjects,
    displayProject,
    activeBranch,
    baseBranch,
    checkoutBranch,
    checkoutDirty,
    onBranchChanged: desk.refresh,
    effectiveNotifyEnabled,
    toggleNotifications,
    handleScopeChange,
    paletteActions,
    liveConnection,
    statusDotClass,
  };
}

export type AppWorkspaceControls = ReturnType<typeof useWorkspaceControls>;

export function App() {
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
            <span>Сервер vrn-desk обновил сборку интерфейса.</span>
            <Button
              variant="outline"
              size="xs"
              onClick={() => window.location.reload()}
            >
              <RefreshCw className="size-3" />
              Обновить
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
        <GlobalSettingsDialog
          isLive={workspace.dataMode === "live" && desk.liveReady}
          onOpenTask={(code) => {
            workspace.closeOverlay();
            navigation.openPrimaryEntity(code);
          }}
        />
      </div>
    </DeskNavContext.Provider>
  );
}
