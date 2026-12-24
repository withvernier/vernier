import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { getActionabilityCommand, type BoundActionabilityCommand } from "@/api/desk/actionability";
import { makeCommand } from "@/api/desk/commands";
import { responseRev } from "@/api/desk/decide-runner";
import { getDeskApiError } from "@/api/desk/http-helpers";
import { getGetStateQueryKey, postAction } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/input";
import {
  ActionabilityWorkbench,
  type WorkbenchActionPanel,
} from "@/features/desk/actionability-workbench";
import { DeskOverlayStage } from "@/features/desk/desk-overlay-stage";
import { SlidingDesk } from "@/features/desk/sliding-desk";
import { DeskStreamRuntimeContext } from "@/features/desk/stream-sheet";
import type { FrictionTaskDraft } from "@/features/desk/today-shift-friction";
import { useOnboardingUIStore } from "@/features/onboarding/onboarding-store";
import { setHoveredLinkSheet } from "@/lib/hover-link-store";
import { useLocale, useT } from "@/lib/i18n";

import type { AppWorkspace, AppWorkspaceControls } from "./use-app-workspace";
import { AuthLoginScreen } from "./auth-login-screen";
import { DeskCommands } from "./desk-commands";
import { LiveConnectionFallback } from "./live-connection-fallback";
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

const QUEUE_LABELS = {
  en: "Queue",
  ru: "Очередь",
  "zh-CN": "队列",
  ja: "キュー",
  de: "Warteschlange",
  es: "Cola",
  fr: "File d’attente",
  ko: "대기열",
  "pt-BR": "Fila",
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
    effectiveNotifyEnabled,
    toggleNotifications,
  } = controls;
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
        setActiveOverlay={setActiveOverlay}
        navigation={navigation}
      />
      <DeskCommands
        activeOverlay={activeOverlay}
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
        toggleNotifications={toggleNotifications}
        setNewTaskOpen={setNewTaskOpen}
        setShortcutsOpen={setShortcutsOpen}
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
  const [locale] = useLocale();
  const t = useT();
  const [queueFocus, setQueueFocus] = React.useState<number>();
  const { desk, dataMode, navigation, activeOverlay } = workspace;
  const canOpenQueue = dataMode === "live" && desk.liveReady;
  const queueOpen = canOpenQueue && queueFocus === navigation.focusSeq;
  const queueLabel = QUEUE_LABELS[locale];

  function openTask(code: string) {
    setQueueFocus(undefined);
    navigation.openPrimaryEntity(code);
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      {canOpenQueue && (
        <div className="flex shrink-0 gap-1 px-3 pt-2 sm:px-4" inert={!!activeOverlay}>
          <Button size="sm" variant={queueOpen ? "ghost" : "outline"} aria-pressed={!queueOpen}
            onClick={() => setQueueFocus(undefined)}>
            {t("nav.stream")}
          </Button>
          <Button size="sm" variant={queueOpen ? "outline" : "ghost"} aria-pressed={queueOpen}
            onClick={() => setQueueFocus(navigation.focusSeq)}>
            {queueLabel}
          </Button>
        </div>
      )}
      <div className="relative min-h-0 flex-1">
        <div className="h-full" hidden={queueOpen}>
          <AppDeskCanvas workspace={workspace} controls={controls} />
        </div>
        {queueOpen && (
          <section aria-label={queueLabel} inert={!!activeOverlay}
            className="h-full overflow-y-auto px-3 py-4 sm:px-4">
            <WorkspaceActionability workspace={workspace} openTask={openTask} />
          </section>
        )}
        <AppDeskOverlay workspace={workspace} controls={controls} />
      </div>
    </div>
  );
}

function findQueueReview(command: BoundActionabilityCommand, desk: AppWorkspace["desk"]) {
  const descriptor = typeof command.action === "string" ? undefined : command.action;
  const kind = typeof command.action === "string" ? command.action : command.action.kind;
  if (desk.rev !== command.rev) return undefined;
  return desk.inboxItems.find(({ status, liveRef, part }) => {
    if (status !== "pending" || liveRef?.taskId !== command.taskId) return false;
    if (kind === "review_critical") {
      return !!liveRef.letterId && !liveRef.options?.length && !liveRef.critical?.verdict &&
        liveRef.critical?.part === command.part &&
        !!liveRef.critical?.page_sha256 &&
        (descriptor?.letter_id == null || descriptor.letter_id === liveRef.letterId);
    }
    return (kind === "review_plan" || kind === "review_result") &&
      !!liveRef.requestId && (part || undefined) === command.part &&
      (kind === "review_result" ? !!command.part : !command.part) &&
      (descriptor?.request_id == null || descriptor.request_id === liveRef.requestId);
  });
}

function WorkspaceActionability({ workspace, openTask }: {
  workspace: AppWorkspace;
  openTask: (code: string) => void;
}) {
  const client = useQueryClient();
  const snapshot = client.getQueryData<StateSnapshot>(getGetStateQueryKey());
  const { desk, currentUser, capabilities } = workspace;
  const mayClose = capabilities.mode === "local" ||
    (currentUser?.authenticated && ["admin", "maintainer"].includes(currentUser.role ?? ""));
  const renderActionPanel: WorkbenchActionPanel = (props) => {
    const { command, projection } = props;
    const task = desk.tasks.find(({ id }) => id === command.taskId);
    const review = findQueueReview(command, desk);
    const canClose = Boolean(mayClose && desk.rev === command.rev && task &&
      task.kind !== "group" && !task.closedStatus && task.runs.length === 0 &&
      (review || task.state === "needs_plan"));
    if (!review && !canClose) return null;
    const canReturn = !!projection.available_actions?.some((action) => {
      if ((typeof action === "string" ? action : action.kind) !== "return") return false;
      const target = getActionabilityCommand({ ...projection, primary_action: action }, command.rev);
      return target && target.part === command.part && target.projectId === command.projectId;
    });
    return <QueueActionPanel {...props} disabled={props.disabled || desk.isMutating}
      review={review} canClose={canClose}
      canReturn={canReturn}
      code={task?.code ?? review?.task ?? command.taskId}
      openTask={openTask} refresh={desk.refresh} />;
  };
  return (
    <ActionabilityWorkbench snapshot={snapshot} renderActionPanel={renderActionPanel}
      onAction={({ taskId }) => {
        const task = desk.tasks.find(({ id }) => id === taskId);
        openTask(task?.code ?? taskId);
      }} />
  );
}

function QueueActionPanel({
  disabled, execute, close, review, canClose, canReturn, code, openTask, refresh,
}: Parameters<WorkbenchActionPanel>[0] & {
  review?: AppWorkspace["desk"]["inboxItems"][number];
  canClose: boolean;
  canReturn: boolean;
  code: string;
  openTask: (code: string) => void;
  refresh: AppWorkspace["desk"]["refresh"];
}) {
  const t = useT();
  const [reason, setReason] = React.useState("");
  const [closing, setClosing] = React.useState(false);
  const ref = review?.liveRef;
  const critical = ref?.critical;

  function submit(verdict: "approve" | "return" | "cancel") {
    void execute(async ({ taskId, part, rev }, signal) => {
      const mutation = verdict === "cancel"
        ? { Action: "close_task", status: "cancelled", reason: reason.trim() }
        : critical
          ? {
              Action: "decide_critical", ID: ref?.letterId, Plan: critical.plan ?? 1,
              page_sha256: critical.page_sha256, confirm_l3: true, Verdict: verdict,
            }
          : { Action: verdict, ID: ref?.requestId };
      const payload = makeCommand({
        ...mutation, Task: taskId, Part: verdict === "cancel" ? undefined : part,
        Rev: rev, Body: verdict === "cancel" ? undefined : reason.trim(),
      });
      const result = await postAction(payload, { signal }).catch((error: unknown) => {
        if (getDeskApiError(error)?.status === 409) void refresh();
        throw error;
      });
      void refresh(responseRev(result));
      if (!signal.aborted) close();
    });
  }

  return (
    <div className="space-y-2 rounded-lg border border-border p-3">
      {closing ? (
        <>
          <h3 className="font-medium">{t("sheet.closeTaskTitle", { code })}</h3>
          <p className="text-sm text-muted-foreground">{t("sheet.closeTaskDesc")}</p>
        </>
      ) : review && (
        <p className="whitespace-pre-wrap wrap-anywhere text-sm">{review.summary}</p>
      )}
      {!closing && critical && (
        <dl className="whitespace-pre-wrap wrap-anywhere text-sm">
          <dt className="font-medium">{t("sheet.criticalBefore")}</dt>
          <dd>{critical.before}</dd>
          <dt className="mt-2 font-medium">{t("sheet.criticalChange")}</dt>
          <dd>{critical.change}</dd>
        </dl>
      )}
      {(closing || review) && (
        <Textarea value={reason} onInput={(event) => setReason(event.currentTarget.value)}
          disabled={disabled} maxLength={closing ? 2000 : undefined}
          aria-label={t(closing ? "sheet.closeTaskPlaceholder" : "sheet.returnPlaceholder")} />
      )}
      <div className="flex flex-wrap gap-2">
        {closing ? (
          <Button size="sm" variant="destructive" disabled={disabled || !canClose}
            onClick={() => submit("cancel")}>{t("sheet.closeTaskSubmit")}</Button>
        ) : (
          <>
            {review && (
              <>
                <Button size="sm" disabled={disabled} onClick={() => submit("approve")}>
                  {t(critical ? "sheet.confirmApprove" : "sheet.approve")}
                </Button>
                {canReturn && (
                  <Button size="sm" variant="outline" disabled={disabled || !reason.trim()}
                    onClick={() => submit("return")}>{t("sheet.returnSubmit")}</Button>
                )}
              </>
            )}
            {canClose && (
              <Button size="sm" variant="outline" disabled={disabled}
                onClick={() => { setReason(""); setClosing(true); }}>
                {t("sheet.closeTaskTitle", { code })}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => openTask(code)}>
              {t("common.open")} {code}
            </Button>
          </>
        )}
        <Button size="sm" variant="ghost" disabled={disabled} onClick={close}>{t("common.cancel")}</Button>
      </div>
    </div>
  );
}

function AppDeskCanvas({ workspace, controls }: WorkspaceViewProps) {
  const {
    navigation, desk, activeOverlay, setActiveOverlay, setNewTaskOpen, entities,
    realityGraph, scope, query, levels, risks,
    setQuery, setLevels, setRisks, pendingCount, searchInputRef,
  } = workspace;
  const { displayProject, activeBranch, baseBranch, handleScopeChange } = controls;
  const streamRuntime = React.useMemo(
    () => ({
      targetBranch: activeBranch || baseBranch || undefined,
      loadError: workspace.dataMode === "live" && desk.liveError,
    }),
    [activeBranch, baseBranch, workspace.dataMode, desk.liveError],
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
          activeOverlay?.kind === "coordinator" || activeOverlay?.kind === "today"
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
        onQueryChange={setQuery}
        onLevelsChange={setLevels}
        onRisksChange={setRisks}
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

function AppDeskOverlay({ workspace, controls }: WorkspaceViewProps) {
  const {
    activeOverlay,
    closeOverlay,
    setActiveOverlay,
    setNewTaskOpen,
    desk,
    scope,
    pendingCount,
    entities,
    realityGraph,
    navigation,
  } = workspace;
  const { handleScopeChange } = controls;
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
      isInboxZero={scope === "pending" && pendingCount === 0}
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
    />
  );
}
