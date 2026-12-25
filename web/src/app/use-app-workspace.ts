import * as React from "react";
import { useAuthRequired } from "@/api/desk/auth-session";
import { useCurrentUser, useServerCapabilities } from "@/api/desk/capabilities";
import { hasUIUpdate, subscribeToUIVersion } from "@/api/mutator";
import { useDeskData, type DataMode } from "@/api/use-desk-data";
import type { RiskLevel } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { StreamScope } from "@/features/desk/stream-sheet";
import type { DecisionLevel } from "@/lib/color-coding";
import { t, useLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";
import { setActiveStorageProjectKey } from "@/lib/scoped-storage";
import {
  buildStreamEntities,
  reuseUnchangedEntities,
  type StreamEntity,
} from "@/lib/stream-items";
import { dismissBootSplash } from "./boot-splash";
import {
  clearOverlayDeepLinkHash,
  parseInitialOverlayDeepLink,
} from "./deep-links";
import { deriveLiveConnectionState } from "./live-connection-fallback";
import { useThemePreference } from "./theme";
import { useDeskNavigation } from "./use-desk-navigation";
import { useDeskNotifications } from "./use-desk-notifications";
import { useDeskPalette } from "./use-desk-palette";
import { useDeskShortcuts } from "./use-desk-shortcuts";
import { useMacosBridge } from "./use-macos-bridge";
import { buildLiveProjectItems, type ProjectItem } from "./workspace-rail";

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

export function buildDeskNavigationOptions(params: {
  dataMode: DataMode;
  project: ProjectItem;
  desk: Pick<
    ReturnType<typeof useDeskData>,
    "projectId" | "projectName" | "knowledgeDocs" | "liveReady" | "rev"
  >;
  entities: StreamEntity[];
  activeOverlay: DeskOverlayMode;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  setActiveOverlay: React.Dispatch<React.SetStateAction<DeskOverlayMode>>;
}) {
  const {
    dataMode,
    project,
    desk,
    entities,
    activeOverlay,
    setKitOpen,
    setActiveOverlay,
  } = params;
  return {
    dataMode,
    projectKey:
      dataMode === "live"
        ? desk.projectId || desk.projectName || undefined
        : project.id,
    entities,
    docs: desk.knowledgeDocs,
    liveReady: desk.liveReady,
    rev: desk.rev,
    activeOverlay,
    setKitOpen,
    setActiveOverlay,
  };
}

export function useAppWorkspace() {
  const [dataMode, setDataMode] = React.useState<DataMode>(initialDataMode);
  const theme = useThemePreference();
  const [project, setProject] = React.useState<ProjectItem>(DEMO_PROJECTS[0]);
  const [kitOpen, setKitOpen] = React.useState(() => {
    if (typeof window === "undefined") return false;
    const params = new URLSearchParams(window.location.search);
    if (params.get("kit") === "1") return true;
    return /^#(?:cards|layout|design-system)$/i.test(window.location.hash.trim());
  });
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
  const [newTaskOpen, setNewTaskOpen] = React.useState(false);
  const [shortcutsOpen, setShortcutsOpen] = React.useState(false);
  const [uiUpdateAvailable, setUiUpdateAvailable] = React.useState(hasUIUpdate);

  const searchInputRef = React.useRef<HTMLInputElement>(null);
  const { authRequired, detail: authDetail } = useAuthRequired();
  const { capabilities, refetch: refetchCapabilities } = useServerCapabilities(
    dataMode === "live",
  );
  const { user: currentUser, refetch: refetchUser } = useCurrentUser(
    dataMode === "live" && !authRequired,
  );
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

  const navigation = useDeskNavigation(
    buildDeskNavigationOptions({
      dataMode,
      project,
      desk,
      entities,
      activeOverlay,
      setKitOpen,
      setActiveOverlay,
    }),
  );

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
    newTaskOpen,
    setNewTaskOpen,
    shortcutsOpen,
    setShortcutsOpen,
    uiUpdateAvailable,
    setUiUpdateAvailable,
    searchInputRef,
    authRequired,
    authDetail,
    capabilities,
    refetchCapabilities,
    currentUser,
    refetchUser,
    desk,
    entities,
    entitiesRef,
    realityGraph,
    pendingCount,
    navigation,
  };
}

export type AppWorkspace = ReturnType<typeof useAppWorkspace>;

export function useWorkspaceEffects({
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
        desk.rev > 0 ? t("app.bootRevision", { rev: desk.rev }) : t("app.bootReady"),
      );
      return;
    }
    const fallback = window.setTimeout(
      () => dismissBootSplash(t("app.bootReady")),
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

function useLiveProjectSelection(workspace: AppWorkspace) {
  const { dataMode, project, desk, capabilities } = workspace;
  const liveBranch = desk.activeBranch || desk.baseBranch || "";
  const isRemote = capabilities.mode === "remote";
  const availableProjects = React.useMemo<ProjectItem[]>(() => {
    if (dataMode === "demo") return DEMO_PROJECTS;
    return buildLiveProjectItems({
      projects: desk.projects,
      currentProjectId: desk.projectId,
      currentProjectName: desk.projectName,
      liveBranch,
      isRemote,
    });
  }, [dataMode, desk.projects, desk.projectId, desk.projectName, liveBranch, isRemote]);

  const activeLiveProject = React.useMemo(
    () =>
      availableProjects.find(
        (p) => p.id === desk.projectId || p.name === desk.projectName,
      ) ?? availableProjects[0],
    [availableProjects, desk.projectId, desk.projectName],
  );

  const displayProject =
    dataMode === "live" ? activeLiveProject.name : project.name;
  React.useEffect(() => {
    setActiveStorageProjectKey(
      dataMode === "live" ? desk.projectId || displayProject : project.id,
    );
  }, [dataMode, desk.projectId, displayProject, project.id]);

  return {
    availableProjects,
    activeProject: dataMode === "live" ? activeLiveProject : project,
    displayProject,
  };
}

export function useWorkspaceControls(workspace: AppWorkspace) {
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
  const { availableProjects, activeProject, displayProject } =
    useLiveProjectSelection(workspace);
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

  useDeskPalette({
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

  const [locale] = useLocale();
  const liveConnection = deriveLiveConnectionState({
    dataMode,
    sseConnected: desk.sseConnected,
    liveReady: desk.liveReady,
    liveError: desk.liveError,
    liveLoading: desk.liveLoading,
    locale,
  });
  const statusDotClass = liveConnection.dotClass;
  return {
    availableProjects,
    activeProject,
    displayProject,
    activeBranch,
    baseBranch,
    checkoutBranch,
    checkoutDirty,
    onBranchChanged: desk.refresh,
    effectiveNotifyEnabled,
    toggleNotifications,
    handleScopeChange,
    liveConnection,
    statusDotClass,
  };
}

export type AppWorkspaceControls = ReturnType<typeof useWorkspaceControls>;
