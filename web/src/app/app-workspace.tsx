import * as React from "react";
import { FloatingChatFab } from "@/features/coordinator/floating-chat-fab";
import { DeskOverlayStage } from "@/features/desk/desk-overlay-stage";
import { SlidingDesk } from "@/features/desk/sliding-desk";
import { DeskStreamRuntimeContext } from "@/features/desk/stream-sheet";
import type { FrictionTaskDraft } from "@/features/desk/today-shift-friction";
import { useOnboardingUIStore } from "@/features/onboarding/onboarding-store";
import { setHoveredLinkSheet } from "@/lib/hover-link-store";
import { useT } from "@/lib/i18n";

import type { AppWorkspace, AppWorkspaceControls } from "./use-app-workspace";
import { AuthLoginScreen } from "./auth-login-screen";
import { DeskCommands } from "./desk-commands";
import { LiveConnectionFallback } from "./live-connection-fallback";
import {
  setStreamLevels,
  setStreamQuery,
  setStreamRisks,
  useStreamFilterStore,
} from "./stream-filter-store";
import {
  toggleDeskNotifications,
  useDeskNotifyEnabled,
} from "./use-desk-notifications";
import { WorkspaceRail } from "./workspace-rail";

const LazyDesignSystemView = React.lazy(() =>
  import("@/features/design-system/design-system-view").then((m) => ({
    default: m.DesignSystemView,
  })),
);
const LazyOnboardingController = React.lazy(() =>
  import("@/features/onboarding/onboarding-dialog").then((m) => ({
    default: m.OnboardingController,
  })),
);

type WorkspaceViewProps = {
  workspace: AppWorkspace;
  controls: AppWorkspaceControls;
};

export function AppWorkspaceHeader({
  workspace,
  controls,
}: WorkspaceViewProps) {
  const {
    setProject,
    dataMode,
    setDataMode,
    kitOpen,
    setKitOpen,
    desk,
    pendingCount,
    setActiveOverlay,
    navigation,
    activeOverlay,
    closeOverlay,
    toggleOverlay,
    openOverlay,
    themePreference,
    activeThemePreset,
    systemThemePreset,
    dark,
    setThemePreference,
    toggleTheme,
    setNewTaskOpen,
    setShortcutsOpen,
    workspaceMaturity,
  } = workspace;
  const {
    availableProjects,
    displayProject,
    activeBranch,
    baseBranch,
    checkoutBranch,
    checkoutDirty,
    onBranchChanged,
    statusDotClass,
  } = controls;
  const effectiveNotifyEnabled = useDeskNotifyEnabled();
  return (
    <header
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && e.button === 0) {
          window.webkit?.messageHandlers?.vernierWindow?.postMessage("drag");
        }
      }}
      onDoubleClick={(e) => {
        if (e.target === e.currentTarget) {
          window.webkit?.messageHandlers?.vernierWindow?.postMessage("zoom");
        }
      }}
      className="vrn-macos-titlebar shrink-0 z-30 flex items-center justify-between gap-1.5 sm:gap-2 px-3 sm:px-4 pt-2 sm:pt-2.5 pb-0.5 pointer-events-none"
    >
      <WorkspaceRail
        availableProjects={availableProjects}
        project={controls.activeProject}
        setProject={setProject}
        displayProject={displayProject}
        activeBranch={activeBranch}
        baseBranch={baseBranch}
        checkoutBranch={checkoutBranch}
        checkoutDirty={checkoutDirty}
        onBranchChanged={onBranchChanged}
        statusDotClass={statusDotClass}
        dataMode={dataMode}
        liveReady={dataMode === "live" && desk.liveReady}
        setDataMode={setDataMode}
        kitOpen={kitOpen}
        setKitOpen={setKitOpen}
        rev={desk.rev}
        pendingCount={pendingCount}
        setLinkedSheetId={setHoveredLinkSheet}
        activeOverlay={activeOverlay}
        setActiveOverlay={setActiveOverlay}
        navigation={navigation}
      />
      <DeskCommands
        activeOverlay={activeOverlay}
        closeOverlay={closeOverlay}
        toggleOverlay={toggleOverlay}
        openOverlay={openOverlay}
        activeRunsCount={desk.activeRunsCount}
        dark={dark}
        themePreference={themePreference}
        activeThemePreset={activeThemePreset}
        systemThemePreset={systemThemePreset}
        setThemePreference={setThemePreference}
        toggleTheme={toggleTheme}
        notifyEnabled={effectiveNotifyEnabled}
        toggleNotifications={toggleDeskNotifications}
        setNewTaskOpen={setNewTaskOpen}
        setShortcutsOpen={setShortcutsOpen}
        workspaceMaturity={workspaceMaturity}
        hideChatButton
      />
    </header>
  );
}

export function AppDeskView({ workspace, controls }: WorkspaceViewProps) {
  const t = useT();
  const {
    kitOpen,
    setKitOpen,
    dataMode,
    setDataMode,
    themePreference,
    activeThemePreset,
    setThemePreference,
    authRequired,
    authDetail,
    capabilities,
    refetchCapabilities,
    currentUser,
    refetchUser,
    desk,
    navigation,
  } = workspace;
  const { sheets } = navigation;
  const onboardingManualOpen = useOnboardingUIStore((s) => s.manualOpen);
  const shouldMountOnboarding =
    onboardingManualOpen || (dataMode === "live" && desk.liveReady);
  const needsAuthScreen =
    dataMode === "live" &&
    (authRequired ||
      (capabilities.auth_required &&
        !currentUser?.authenticated &&
        !desk.liveReady));
  const { refresh: refreshDesk } = desk;
  const handleAuthenticated = React.useCallback(() => {
    void refetchCapabilities();
    void refetchUser();
    void refreshDesk();
  }, [refetchCapabilities, refetchUser, refreshDesk]);
  return (
    <main className="relative min-h-0 flex-1 w-full overflow-hidden">
      {kitOpen ? (
        <React.Suspense
          fallback={
            <div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">
              {t("header.loadingDesignSystem")}
            </div>
          }
        >
          <LazyDesignSystemView
            activeThemePreset={activeThemePreset}
            onSelectTheme={workspace.setThemePreference}
            onClose={() => setKitOpen(false)}
          />
        </React.Suspense>
      ) : needsAuthScreen ? (
        <AuthLoginScreen
          capabilities={capabilities}
          detail={authDetail}
          onAuthenticated={handleAuthenticated}
          onOpenDemo={() => setDataMode("demo")}
        />
      ) : dataMode === "live" && desk.liveError && sheets.length === 0 ? (
        <LiveConnectionFallback
          isRemote={capabilities.mode === "remote"}
          onRetry={() => desk.refresh()}
          onOpenDemo={() => setDataMode("demo")}
        />
      ) : (
        <AppDeskContent workspace={workspace} controls={controls} />
      )}
      {shouldMountOnboarding && (
        <React.Suspense fallback={null}>
          <LazyOnboardingController
            dataMode={dataMode}
            liveReady={desk.liveReady}
            themePreference={themePreference}
            activeThemePreset={activeThemePreset}
            setThemePreference={setThemePreference}
            onOpenDemo={() => setDataMode("demo")}
            onOpenTask={(taskKey) => navigation.openPrimaryEntity(taskKey)}
            onRefreshDesk={desk.refresh}
          />
        </React.Suspense>
      )}
    </main>
  );
}

function AppDeskContent({ workspace, controls }: WorkspaceViewProps) {
  const [chatMinimized, setChatMinimized] = React.useState(false);
  const [chatStreaming, setChatStreaming] = React.useState(false);
  const isChatOpen =
    workspace.activeOverlay?.kind === "chat" ||
    workspace.activeOverlay?.kind === "coordinator";

  React.useEffect(() => {
    if (!isChatOpen && chatMinimized) setChatMinimized(false);
    if (!isChatOpen && chatStreaming) setChatStreaming(false);
  }, [isChatOpen, chatMinimized, chatStreaming]);

  const handleOpenOrRestoreChat = React.useCallback(() => {
    if (isChatOpen && chatMinimized) {
      setChatMinimized(false);
      return;
    }
    setChatMinimized(false);
    workspace.openOverlay({ kind: "chat" });
  }, [isChatOpen, chatMinimized, workspace.openOverlay]);

  return (
    <div className="relative h-full">
      <AppDeskCanvas
        workspace={workspace}
        controls={controls}
        chatMinimized={chatMinimized}
      />
      <AppDeskOverlay
        workspace={workspace}
        controls={controls}
        chatMinimized={chatMinimized}
        onMinimizeChat={() => setChatMinimized(true)}
        onChatStreamingChange={setChatStreaming}
      />
      <FloatingChatFab
        isLive={workspace.dataMode === "live" && workspace.desk.liveReady}
        activeRunsCount={workspace.desk.activeRunsCount}
        isOpen={isChatOpen}
        minimized={chatMinimized}
        isStreaming={chatStreaming}
        onOpen={handleOpenOrRestoreChat}
      />
    </div>
  );
}

function AppDeskCanvas({
  workspace,
  controls,
  chatMinimized,
}: WorkspaceViewProps & { chatMinimized: boolean }) {
  const {
    navigation, desk, activeOverlay, setActiveOverlay, setNewTaskOpen, entities,
    realityGraph, pendingCount, searchInputRef, workspaceMaturity,
  } = workspace;
  const { displayProject, activeBranch, baseBranch, handleScopeChange } = controls;
  const scope = useStreamFilterStore((s) => s.scope);
  const query = useStreamFilterStore((s) => s.query);
  const levels = useStreamFilterStore((s) => s.levels);
  const risks = useStreamFilterStore((s) => s.risks);
  const streamRuntime = React.useMemo(
    () => ({
      targetBranch: activeBranch || baseBranch || undefined,
      loadError: workspace.dataMode === "live" && desk.liveError,
      showBatchControls: workspaceMaturity.showBatchControls,
      showExternalSignals: workspaceMaturity.showExternalSignals,
    }),
    [
      activeBranch,
      baseBranch,
      workspace.dataMode,
      desk.liveError,
      workspaceMaturity.showBatchControls,
      workspaceMaturity.showExternalSignals,
    ],
  );
  const {
    sheets, focusedSheetId, focusSeq, activeTrailRoot, savedTrailCounts,
    navigator, focusAndUnfold, focusSheetSilent, openPrimaryEntity,
    stackEntitySheet, stackDiffSheet, stackSpecSheet, stackDocSheet,
    stackC4Sheet, closeSheet, reorderSheet,
  } = navigation;
  return (
    <DeskStreamRuntimeContext.Provider value={streamRuntime}>
      <SlidingDesk
        projectKey={displayProject}
        entities={entities}
        docs={desk.knowledgeDocs}
        realityGraph={realityGraph}
        onOpenGraph={() => setActiveOverlay({ kind: "graph" })}
        sheets={sheets}
        focusedSheetId={focusedSheetId}
        focusSeq={focusSeq}
        activeTrailRoot={activeTrailRoot}
        savedTrailCounts={savedTrailCounts}
        overlayMode={
          chatMinimized && (activeOverlay?.kind === "chat" || activeOverlay?.kind === "coordinator")
            ? null
            : activeOverlay?.kind === "coordinator" || activeOverlay?.kind === "today"
              ? "chat"
              : (activeOverlay?.kind ?? null)
        }
        linkedSheetId={null}
        scope={scope}
        query={query}
        levels={levels}
        risks={risks}
        isLive={desk.liveReady}
        isInboxZero={scope === "pending" && pendingCount === 0}
        isMutating={desk.isMutating}
        mergingTaskKeys={desk.mergingTaskKeys}
        mergeErrorsByCode={desk.mergeErrorsByCode}
        onClearMergeError={desk.clearMergeError}
        nav={navigator}
        searchInputRef={searchInputRef}
        onScopeChange={handleScopeChange}
        onQueryChange={setStreamQuery}
        onLevelsChange={setStreamLevels}
        onRisksChange={setStreamRisks}
        onFocusSheet={focusAndUnfold}
        onFocusSheetSilent={focusSheetSilent}
        onExposeChange={(open) =>
          setActiveOverlay(open ? { kind: "expose" } : null)
        }
        onHoverLinkSheet={setHoveredLinkSheet}
        onReorderSheet={reorderSheet}
        onOpenEntitySheet={openPrimaryEntity}
        onStackEntitySheet={stackEntitySheet}
        onStackDiffSheet={stackDiffSheet}
        onStackSpecSheet={stackSpecSheet}
        onStackDocSheet={stackDocSheet}
        onStackC4Sheet={stackC4Sheet}
        onCloseSheet={closeSheet}
        onSwitchToActive={() => handleScopeChange("active")}
        onDecide={desk.decideItems}
        onDecideCritical={desk.decideCritical}
        onAnswerQuestion={desk.answerQuestion}
        onReplyInbox={desk.sendReply}
        onReplyTask={desk.sendTaskReply}
        onCloseTask={desk.closeTask}
        onBulkCloseTasks={desk.bulkCloseTasks}
        onRefresh={desk.refresh}
        onOpenZones={() =>
          setActiveOverlay({ kind: "knowledge", tab: "catalog" })
        }
        onOpenNewTask={() => setNewTaskOpen(true)}
      />
    </DeskStreamRuntimeContext.Provider>
  );
}

function AppDeskOverlay({
  workspace,
  controls,
  chatMinimized,
  onMinimizeChat,
  onChatStreamingChange,
}: WorkspaceViewProps & {
  chatMinimized: boolean;
  onMinimizeChat: () => void;
  onChatStreamingChange: (streaming: boolean) => void;
}) {
  const {
    activeOverlay,
    closeOverlay,
    setActiveOverlay,
    setNewTaskOpen,
    desk,
    pendingCount,
    entities,
    realityGraph,
    navigation,
  } = workspace;
  const { handleScopeChange } = controls;
  const isPendingScope = useStreamFilterStore((s) => s.scope === "pending");
  const {
    sheets,
    focusedSheetId,
    focusAndUnfold,
    closeSheet,
    reorderSheet,
    handleSelectGraphNode,
    openPrimaryEntity,
    openKnowledgeSheet,
    openStreamSheet,
  } = navigation;
  const { currentUser, capabilities, authRequired } = workspace;
  const canCreateRetrospectiveTask = !authRequired && (
    currentUser?.authenticated
      ? ["admin", "maintainer", "member", "operator"].includes(currentUser.role ?? "")
      : !capabilities.auth_required
  );
  const handleCreateFrictionTask = React.useCallback(
    (draft: FrictionTaskDraft) => {
      closeOverlay();
      if (typeof window !== "undefined") {
        const event = new CustomEvent("vernier:compose", {
          cancelable: true,
          detail: { title: draft.title, body: draft.body, files: [] },
        });
        window.dispatchEvent(event);
        if (!event.defaultPrevented) {
          setNewTaskOpen(true);
        }
        return;
      }
      setNewTaskOpen(true);
    },
    [closeOverlay, setNewTaskOpen],
  );
  return (
    <DeskOverlayStage
      mode={activeOverlay}
      onClose={closeOverlay}
      onSwitchMode={setActiveOverlay}
      sheets={sheets}
      focusedSheetId={focusedSheetId}
      entities={entities}
      docs={desk.knowledgeDocs}
      isLive={desk.liveReady}
      isInboxZero={isPendingScope && pendingCount === 0}
      realityGraph={realityGraph}
      onFocusSheet={focusAndUnfold}
      onCloseSheet={closeSheet}
      onReorderSheet={reorderSheet}
      onSelectGraphNode={handleSelectGraphNode}
      onOpenEntityFromOverlay={openPrimaryEntity}
      onOpenDocFromOverlay={(q) => openKnowledgeSheet("catalog", q)}
      onSwitchToThreads={() => {
        handleScopeChange("active");
        openStreamSheet();
      }}
      onRefresh={desk.refresh}
      onCreateFrictionTask={handleCreateFrictionTask}
      retrospectiveTask={canCreateRetrospectiveTask ? desk.retrospectiveTask : undefined}
      chiefChatDraft={navigation.persistedChiefChatDraft}
      onChiefChatDraftChange={navigation.persistChiefChatDraft}
      chatMinimized={chatMinimized}
      onMinimizeChat={onMinimizeChat}
      onChatStreamingChange={onChatStreamingChange}
    />
  );
}
