import * as React from "react";
import { motion } from "motion/react";
import {
  AlertTriangle, Check, ChevronDown, Layers, MessageSquare, OctagonX, RefreshCw,
} from "lucide-react";
import type { DaySummaryResponse } from "@/api/generated/model";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import type { StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { AutonomyCalibrationBanner } from "./autonomy-calibration-banner";
import { CoordinatorShiftSummary } from "./coordinator-shift-summary";
import { CoordinatorActionCards } from "./coordinator-action-cards";
import { DispatchCardRow, ResumeInterruptedBar, WaitingTasksSection } from "./coordinator-dispatch-list";
import {
  useCoordinatorAutonomy,
  type ControlLevel,
  type CoordinatorAutonomyOverrideRequest,
  type CoordinatorAutonomyStatus, type CoordinatorAutonomyUpdateRequest,
} from "./coordinator-header-pill";
import { CoordinatorIntakePanel } from "./coordinator-intake-panel";
import {
  CoordinatorJournalPanel, type CoordinatorJournalDigestRequest,
  type CoordinatorJournalEntry, type CoordinatorJournalNoteRequest,
} from "./coordinator-journal-panel";
import { CoordinatorLogViewer } from "./coordinator-log-viewer";
import {
  CoordinatorAutonomyBar,
  CoordinatorAutonomyBarView,
  CoordinatorQuietTelemetry,
  formatVetoSecondsLeft,
} from "./coordinator-overlay-bars";
import { CoordinatorLimitsEditor, CoordinatorRunnersPanel } from "./coordinator-runners-panel";

export { CoordinatorAutonomyBar, CoordinatorAutonomyBarView, formatVetoSecondsLeft };
import { CoordinatorSuggestBarView } from "./coordinator-suggest-bar";
import {
  COORDINATOR_MODES, OPEN_COORDINATOR_TAB_EVENT, consumePendingCoordinatorTab, getCoordinatorModeMeta,
  groupDispatches, isCoordinatorWorkspaceTab, normalizeCoordinatorMode, normalizeDispatches,
  normalizeRunners, normalizeWaiting, resolveDefaultProfileId,
  type ChiefChatEntry, type CoordinatorActionCardView, type CoordinatorCardDecideRequest,
  type CoordinatorChiefStatusResponse, type CoordinatorChiefWakeRequest, type CoordinatorDisplayMode,
  type CoordinatorIntakeEnqueueRequest, type CoordinatorIntakeJobView, type CoordinatorMode,
  type CoordinatorStatusResponse, type CoordinatorWorkspaceTab, type DetectedRunner,
  type Dispatch, type DryRunResult, type LogsResponse, type ModeRequest, type ResumeRequest, type RunnersConfig,
} from "./types";
import { useChiefCoordinator } from "./use-chief-coordinator";
import { useCoordinator, type DispatchApprovalSelection } from "./use-coordinator";

export type CoordinatorOverlayTab = CoordinatorWorkspaceTab | "journal";

function isCoordinatorOverlayTab(val: unknown): val is CoordinatorOverlayTab {
  return val === "journal" || isCoordinatorWorkspaceTab(val);
}

const SWITCHABLE_MODES: CoordinatorMode[] = ["suggest", "armed", "paused"];

export interface CoordinatorOverlayViewProps {
  status: CoordinatorStatusResponse | null; runners: DetectedRunner[]; defaultProfile: string; enabled: boolean;
  isError?: boolean; busyAction: string | null; initialTab?: CoordinatorOverlayTab; initialLimitsOpen?: boolean;
  initialSelectedDispatchId?: number | null; initialLogs?: LogsResponse | null;
  initialDryRuns?: Record<string, DryRunResult>; nowMs?: number;
  onClose: () => void; onOpenTask?: (taskCode: string) => void; onOpenChat?: () => void;
  onSetMode: (req: ModeRequest) => Promise<unknown> | void; onRefreshPlan: () => Promise<unknown> | void;
  onStopAll: () => Promise<unknown> | void; onApprove: (selections: DispatchApprovalSelection[]) => Promise<unknown> | void;
  onSkip: (ids: number[]) => Promise<unknown> | void; onStopDispatch: (id: number) => Promise<unknown> | void;
  onRetryDispatch: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
  onResumeInterrupted?: (dispatches: Dispatch[]) => Promise<unknown> | void;
  onSaveRunners: (cfg: RunnersConfig) => Promise<unknown> | void; onDryRun: (id: string) => Promise<DryRunResult | null>;
  chiefStatus?: CoordinatorChiefStatusResponse | null; cards?: CoordinatorActionCardView[]; cardsStateDigest?: string;
  intakeJobs?: CoordinatorIntakeJobView[]; chatEntries?: ChiefChatEntry[]; expiredCardIds?: Record<number, string>;
  chiefProfile?: string; intakeProfile?: string;
  onChangeChiefProfile?: (profileId: string) => void; onChangeIntakeProfile?: (profileId: string) => void;
  onWakeChief?: (req: CoordinatorChiefWakeRequest) => Promise<unknown> | void;
  onResetChiefSession?: (reason?: string) => Promise<unknown> | void;
  onDecideCard?: (id: number, req: CoordinatorCardDecideRequest) => Promise<unknown> | void;
  onRebuildExpiredCard?: (card: CoordinatorActionCardView) => Promise<unknown> | void;
  onEnqueueIntake?: (req: CoordinatorIntakeEnqueueRequest) => Promise<unknown> | void;
  onMarkChiefRead?: () => void;
  journalEntries?: CoordinatorJournalEntry[]; journalLoading?: boolean; journalError?: string | null;
  onCreateJournalNote?: (req: CoordinatorJournalNoteRequest) => Promise<unknown> | void;
  onToggleJournalPin?: (entry: CoordinatorJournalEntry, pinned: boolean) => Promise<unknown> | void;
  onTriggerJournalDigest?: (req?: CoordinatorJournalDigestRequest) => Promise<unknown> | void;
  onRefreshJournal?: () => Promise<unknown> | void;
  autonomy?: CoordinatorAutonomyStatus | null;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
  onOverrideGateDecision?: (req: CoordinatorAutonomyOverrideRequest) => Promise<unknown> | void;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  daySummary?: DaySummaryResponse; entities?: StreamEntity[]; isInboxZero?: boolean;
  onRefreshSummary?: () => void; onSwitchToThreads?: () => void; onOpenZones?: () => void;
}

function CoordinatorHeaderBar({
  status, enabled, isError = false, busyAction, tab, pendingCardsCount,
  onTabChange, onSetMode, onRefreshPlan, onStopAll, onOpenChat, onClose,
}: {
  status: CoordinatorStatusResponse | null; enabled: boolean; isError?: boolean; busyAction: string | null;
  tab: CoordinatorOverlayTab; pendingCardsCount: number;
  onTabChange: (next: CoordinatorOverlayTab) => void;
  onSetMode: (req: ModeRequest) => Promise<unknown> | void;
  onRefreshPlan: () => Promise<unknown> | void;
  onStopAll: () => Promise<unknown> | void;
  onOpenChat?: () => void;
  onClose: () => void;
}) {
  const t = useT();
  const currentMode: CoordinatorDisplayMode = enabled && status ? normalizeCoordinatorMode(status.mode) : "off";
  const modeMeta = getCoordinatorModeMeta(currentMode);
  const activeCount = status?.active_count ?? 0;
  const stalledCount = status?.stalled_count ?? 0;
  const hasFetchError = Boolean(enabled && isError);
  const hasConfigError = Boolean(enabled && status?.config_error?.trim());
  const hasError = hasFetchError || hasConfigError;
  const isBreakerPaused = Boolean(enabled && status?.paused_by_breaker);
  const waveLimitReached = currentMode === "armed" && Boolean(status) && !status!.paused_by_breaker && status!.wave_budget > 0 && status!.wave_used >= status!.wave_budget;
  const isBusy = Boolean(busyAction);
  const overlayStatusCode = hasFetchError ? "error" : hasConfigError ? "config-error" : isBreakerPaused ? "breaker" : waveLimitReached ? "wave-limit" : currentMode;
  const overlayStatusLabel = hasFetchError ? t("coordinator.statusConnectionError") : hasConfigError ? t("coordinator.statusConfigError") : isBreakerPaused ? t("coordinator.statusBreakerPaused") : waveLimitReached && status ? t("coordinator.statusWaveLimit", { used: status.wave_used, budget: status.wave_budget }) : modeMeta.label;

  const tabItems: Array<{ id: CoordinatorOverlayTab; label: string; badge?: number }> = [
    { id: "dispatches", label: t("coordinator.dispatches") },
    { id: "chief", label: t("coordinator.tabCards"), badge: pendingCardsCount > 0 ? pendingCardsCount : undefined },
    { id: "intake", label: t("coordinator.tabIntake") },
    { id: "journal", label: t("coordinator.tabJournal") },
    { id: "runners", label: t("coordinator.tabSettings") },
  ];

  return (
    <OverlayHeader
      icon={<Layers className="size-4 text-foreground" />}
      title={t("coordinator.title")}
      meta={
        <>
          <span className="sr-only">{t("nav.today")}</span>
          <Status
            variant={hasError ? "danger" : isBreakerPaused || stalledCount > 0 || waveLimitReached ? "warning" : modeMeta.variant}
            ping={hasError || isBreakerPaused || activeCount > 0 || stalledCount > 0}
            data-coordinator-overlay-status={overlayStatusCode}
          >
            {overlayStatusLabel}
          </Status>
        </>
      }
      tabs={
        <SegmentedTrack role="tablist" aria-label={t("coordinator.tabsAria")} className="max-w-full overflow-x-auto no-scrollbar">
          {tabItems.map((item) => (
            <SegmentedItem
              key={item.id}
              active={tab === item.id}
              role="tab"
              aria-selected={tab === item.id}
              data-coordinator-tab={item.id}
              onClick={() => onTabChange(item.id)}
            >
              {item.label}
              {item.badge !== undefined && (
                <span className="font-mono text-[10px] text-info-fg">{item.badge}</span>
              )}
            </SegmentedItem>
          ))}
        </SegmentedTrack>
      }
      actions={
        <>
          <Menu>
            <MenuTrigger
              render={
                <Button variant="outline" size="xs" disabled={!enabled || isBusy} data-coordinator-mode-menu="true">
                  <span className={cn("size-1.5 rounded-full", modeMeta.dotClass)} />
                  <span>{modeMeta.shortLabel}</span>
                  <ChevronDown className="size-3 text-muted-foreground" />
                </Button>
              }
            />
            <MenuContent align="end" className="min-w-[200px]">
              {SWITCHABLE_MODES.map((mode) => {
                const meta = COORDINATOR_MODES[mode];
                return (
                  <MenuItem key={mode} data-overlay-mode={mode} disabled={!enabled || isBusy} onClick={() => void onSetMode({ mode })}>
                    <span className={cn("size-1.5 rounded-full", meta.dotClass)} />
                    <span className="flex-1">{meta.label}</span>
                    {currentMode === mode && <Check className="size-3.5 text-foreground" />}
                  </MenuItem>
                );
              })}
              <MenuSeparator />
              <MenuItem disabled={!enabled || isBusy} onClick={() => void onRefreshPlan()}>
                <RefreshCw className={cn("size-3.5", busyAction === "refresh" && "animate-spin")} />
                <span className="flex-1">{t("coordinator.refreshPlan")}</span>
              </MenuItem>
              {activeCount > 0 && (
                <MenuItem variant="destructive" disabled={!enabled || isBusy} onClick={() => void onStopAll()}>
                  <OctagonX className="size-3.5" />
                  <span className="flex-1">{t("coordinator.stopAllCount", { count: activeCount })}</span>
                </MenuItem>
              )}
            </MenuContent>
          </Menu>
          {onOpenChat && (
            <Button variant="outline" size="xs" aria-label={t("coordinator.openChat")} data-coordinator-open-chat="true" onClick={onOpenChat}>
              <MessageSquare className="size-3" />
              <span className="hidden sm:inline">{t("coordinator.openChat")}</span>
            </Button>
          )}
        </>
      }
      onClose={onClose}
    />
  );
}

function CoordinatorDispatchesWorkspace(props: {
  summary?: React.ReactNode;
  status: CoordinatorStatusResponse | null; runners: DetectedRunner[]; defaultProfile: string; enabled: boolean;
  busyAction: string | null; selectedId: number | null; onSelectId: (id: number) => void; initialLogs?: LogsResponse | null;
  nowMs: number; onOpenTask?: (taskCode: string) => void; onSetMode: (req: ModeRequest) => Promise<unknown> | void;
  onApprove: (selections: DispatchApprovalSelection[]) => Promise<unknown> | void; onSkip: (ids: number[]) => Promise<unknown> | void;
  onStopDispatch: (id: number) => Promise<unknown> | void; onRetryDispatch: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void; onResumeInterrupted?: (dispatches: Dispatch[]) => Promise<unknown> | void;
}) {
  const t = useT();
  const {
    status, runners, defaultProfile, enabled, busyAction, selectedId, onSelectId, initialLogs, nowMs,
    onOpenTask, onSetMode, onApprove, onSkip, onStopDispatch, onRetryDispatch, onResumeDispatch, onResumeInterrupted,
  } = props;
  if (!enabled) {
    return (
      <div className="rounded-xl border border-dashed border-border bg-surface/75 px-5 py-10 text-center text-[12.5px] text-muted-foreground">
        {t("coordinator.liveModeRequired")}
      </div>
    );
  }
  const dispatches = normalizeDispatches(status);
  const waiting = normalizeWaiting(status);
  const grouped = groupDispatches(dispatches);
  const fallbackProfile = resolveDefaultProfileId(runners, defaultProfile || status?.default_profile);
  const nonPendingDispatches = [...grouped.stalled, ...grouped.active, ...grouped.recent];
  const selectedDispatch = dispatches.find((d) => d.id === selectedId) ?? null;

  return (
    <div data-coordinator-two-col="true" className="flex min-h-0 flex-col gap-3.5 overflow-y-auto lg:overflow-visible lg:grid lg:flex-1 lg:grid-cols-[minmax(320px,380px)_1fr]">
      <ScrollFade data-coordinator-left-col="true" className="min-w-0 space-y-2.5 pb-4 lg:min-h-0 lg:overflow-y-auto no-scrollbar lg:pr-0.5">
        <CoordinatorSuggestBarView status={status} runners={runners} defaultProfile={defaultProfile} busyAction={busyAction} onApprove={onApprove} onSkip={onSkip} onResumeSuggest={() => onSetMode({ mode: "suggest" })} onOpenTask={onOpenTask} />
        <ResumeInterruptedBar dispatches={dispatches} enabled={enabled} busyAction={busyAction} onResumeAll={onResumeInterrupted} />
        {nonPendingDispatches.length === 0 && grouped.pending.length === 0 ? (
          <div className="rounded-xl border border-dashed border-border bg-surface/70 px-4 py-8 text-center text-[12px] text-muted-foreground">
            {t("coordinator.noDispatches")}
          </div>
        ) : (
          <div className="space-y-2">
            {nonPendingDispatches.map((dispatch) => (
              <DispatchCardRow
                key={dispatch.id} dispatch={dispatch} selected={dispatch.id === selectedId} runners={runners}
                fallbackProfile={fallbackProfile} busyAction={busyAction} enabled={enabled} nowMs={nowMs}
                onSelect={() => onSelectId(dispatch.id)} onOpenTask={onOpenTask}
                onApproveOne={(profileId) => void onApprove([{ id: dispatch.id, profileId }])}
                onSkipOne={() => void onSkip([dispatch.id])}
                onResumeOne={onResumeDispatch ? () => void onResumeDispatch(dispatch.id, { profile_id: dispatch.profile_id }) : undefined}
                onStopOne={() => void onStopDispatch(dispatch.id)} onRetryOne={() => void onRetryDispatch(dispatch.id, dispatch.profile_id)}
              />
            ))}
          </div>
        )}
        <WaitingTasksSection waiting={waiting} onOpenTask={onOpenTask} />
      </ScrollFade>
      <div data-coordinator-right-col="true" className="flex min-w-0 flex-col pb-2 lg:min-h-0">
        {!selectedDispatch && props.summary ? props.summary : (
          <CoordinatorLogViewer
            dispatch={selectedDispatch} enabled={enabled && !initialLogs} initialLogs={initialLogs} busyAction={busyAction}
            onOpenTask={onOpenTask} onResumeDispatch={onResumeDispatch ? (id, profileId) => onResumeDispatch(id, { profile_id: profileId }) : undefined}
            onStopDispatch={onStopDispatch} onRetryDispatch={onRetryDispatch} className="h-full min-h-[380px] lg:min-h-0"
          />
        )}
      </div>
    </div>
  );
}

function useCoordinatorOverlayState(
  status: CoordinatorStatusResponse | null,
  initialTab: CoordinatorOverlayTab | undefined,
  initialSelectedDispatchId: number | null,
) {
  const [tab, setTab] = React.useState<CoordinatorOverlayTab>(() => initialTab ?? consumePendingCoordinatorTab() ?? "dispatches");
  React.useEffect(() => { if (initialTab) setTab(initialTab); }, [initialTab]);
  React.useEffect(() => {
    if (typeof window === "undefined") return;
    const onTabEvent = (ev: Event) => {
      const detail = (ev as CustomEvent<CoordinatorOverlayTab>).detail;
      if (isCoordinatorOverlayTab(detail)) setTab(detail);
    };
    window.addEventListener(OPEN_COORDINATOR_TAB_EVENT, onTabEvent);
    return () => window.removeEventListener(OPEN_COORDINATOR_TAB_EVENT, onTabEvent);
  }, []);
  const dispatches = React.useMemo(() => normalizeDispatches(status), [status]);
  const grouped = React.useMemo(() => groupDispatches(dispatches), [dispatches]);
  const [selectedId, setSelectedId] = React.useState<number | null>(() => initialSelectedDispatchId ?? dispatches[0]?.id ?? null);
  React.useEffect(() => {
    if (selectedId && dispatches.some((d) => d.id === selectedId)) return;
    const preferred = grouped.stalled[0] ?? grouped.active[0] ?? grouped.pending[0] ?? grouped.recent[0];
    setSelectedId(preferred?.id ?? null);
  }, [dispatches, grouped, selectedId]);
  return { tab, setTab, selectedId, setSelectedId };
}

function CoordinatorActiveTabBody({
  props, tab, runnerList, selectedId, setSelectedId, handleOpenTask,
}: {
  props: CoordinatorOverlayViewProps; tab: CoordinatorOverlayTab; runnerList: DetectedRunner[];
  selectedId: number | null; setSelectedId: (id: number) => void; handleOpenTask: (code: string) => void;
}) {
  const t = useT();
  const {
    status, defaultProfile, enabled, busyAction, initialLogs = null, initialDryRuns, nowMs = Date.now(),
    onOpenTask, onOpenChat, onSetMode, onApprove, onSkip, onStopDispatch, onRetryDispatch, onResumeDispatch,
    onResumeInterrupted, onSaveRunners, onDryRun, cards = [], cardsStateDigest,
    intakeJobs = [], expiredCardIds, chiefProfile = "", intakeProfile = "",
    onChangeChiefProfile, onChangeIntakeProfile, onDecideCard, onRebuildExpiredCard, onEnqueueIntake,
    journalEntries, journalLoading, journalError,
    onCreateJournalNote, onToggleJournalPin, onTriggerJournalDigest, onRefreshJournal,
    autonomy = null, onUpdateAutonomy, onOverrideGateDecision, onVetoMerge, onUndoMerge,
  } = props;
  const openTaskCb = onOpenTask ? handleOpenTask : undefined;

  if (tab === "dispatches") {
    return (
      <CoordinatorDispatchesWorkspace
        summary={props.daySummary && (
          <CoordinatorShiftSummary
            daySummary={props.daySummary} entities={props.entities ?? []} isInboxZero={props.isInboxZero}
            onOpenTask={openTaskCb} onRefresh={props.onRefreshSummary} onSwitchToThreads={props.onSwitchToThreads}
            onOpenZones={props.onOpenZones}
          />
        )}
        status={status} runners={runnerList} defaultProfile={defaultProfile} enabled={enabled}
        busyAction={busyAction} selectedId={selectedId} onSelectId={setSelectedId} initialLogs={initialLogs}
        nowMs={nowMs} onOpenTask={openTaskCb} onSetMode={onSetMode} onApprove={onApprove} onSkip={onSkip}
        onStopDispatch={onStopDispatch} onRetryDispatch={onRetryDispatch}
        onResumeDispatch={onResumeDispatch} onResumeInterrupted={onResumeInterrupted}
      />
    );
  }
  if (tab === "chief") {
    return (
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar pb-8 space-y-3">
        {onOpenChat && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-surface px-3.5 py-2.5 coss-panel">
            <span className="text-[12px] text-foreground-secondary">
              {t("coordinator.chatBannerHint")}
            </span>
            <Button variant="primary" size="xs" onClick={onOpenChat}>
              <MessageSquare className="size-3" />
              {t("coordinator.openChat")}
            </Button>
          </div>
        )}
        <CoordinatorActionCards
          cards={cards} stateDigest={cardsStateDigest} expiredCardIds={expiredCardIds}
          enabled={enabled} busyAction={busyAction} autonomy={autonomy}
          onDecide={onDecideCard ?? (() => {})} onOverrideGateDecision={onOverrideGateDecision}
          onVetoMerge={onVetoMerge} onUndoMerge={onUndoMerge}
          onRebuildExpired={onRebuildExpiredCard} onOpenTask={openTaskCb}
        />
      </ScrollFade>
    );
  }
  if (tab === "intake") {
    return (
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar pb-8">
        <CoordinatorIntakePanel jobs={intakeJobs} enabled={enabled} busyAction={busyAction} onEnqueue={onEnqueueIntake ?? (() => {})} onOpenTask={openTaskCb} />
      </ScrollFade>
    );
  }
  if (tab === "journal") {
    return (
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar pb-8">
        <CoordinatorJournalPanel entries={journalEntries} enabled={enabled} loading={journalLoading} error={journalError} busyAction={busyAction} onCreateNote={onCreateJournalNote} onTogglePin={onToggleJournalPin} onTriggerDigest={onTriggerJournalDigest} onRefresh={onRefreshJournal} onOpenTask={openTaskCb} />
      </ScrollFade>
    );
  }
  return (
    <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar pb-8">
      {!enabled ? (
        <div className="rounded-xl border border-dashed border-border bg-surface/75 px-5 py-10 text-center text-[12.5px] text-muted-foreground">
          {t("coordinator.runnersLiveOnly")}
        </div>
      ) : (
        <CoordinatorRunnersPanel
          runners={runnerList} defaultProfile={defaultProfile} chiefProfile={chiefProfile} intakeProfile={intakeProfile}
          enabled={enabled} busyAction={busyAction} status={status} autonomy={autonomy} initialDryRuns={initialDryRuns}
          onSaveRunners={onSaveRunners} onChangeChiefProfile={onChangeChiefProfile} onChangeIntakeProfile={onChangeIntakeProfile}
          onDryRun={onDryRun} onUpdateLimits={onSetMode} onUpdateAutonomy={onUpdateAutonomy}
        />
      )}
    </ScrollFade>
  );
}

export function CoordinatorOverlayView(props: CoordinatorOverlayViewProps) {
  const t = useT();
  const {
    status, runners, enabled, isError = false, busyAction, initialTab, initialLimitsOpen = false, initialSelectedDispatchId = null,
    nowMs, onClose, onOpenTask, onOpenChat, onSetMode, onRefreshPlan, onStopAll, chiefStatus = null, cards = [], onMarkChiefRead,
    autonomy = null, onVetoMerge, onUndoMerge, daySummary,
  } = props;
  const runnerList = React.useMemo(() => normalizeRunners(runners), [runners]);
  const { tab, setTab, selectedId, setSelectedId } = useCoordinatorOverlayState(status, initialTab, initialSelectedDispatchId);
  const [limitsOpen, setLimitsOpen] = React.useState(initialLimitsOpen);
  const showInlineLimits = limitsOpen && enabled && Boolean(status) && tab !== "runners";
  const pendingCardsCount = chiefStatus?.pending_cards ?? cards.filter((c) => c.status === "pending").length;
  React.useEffect(() => { if (tab === "chief") onMarkChiefRead?.(); }, [tab, onMarkChiefRead]);
  const handleOpenTask = React.useCallback((code: string) => { onClose(); onOpenTask?.(code); }, [onClose, onOpenTask]);

  return (
    <motion.div
      key="overlay-coordinator" role="dialog" aria-modal="true" aria-label={t("coordinator.title")} data-coordinator-overlay="true"
      variants={OVERLAY_PANEL_VARIANTS} initial="hidden" animate="visible" exit="exit"
      onClick={(e) => e.stopPropagation()} className="flex h-full w-full max-w-[1040px] flex-col overflow-hidden"
    >
      <CoordinatorHeaderBar
        status={status} enabled={enabled} isError={isError} busyAction={busyAction}
        tab={tab} pendingCardsCount={pendingCardsCount}
        onTabChange={(next) => { setTab(next); if (next === "runners") setLimitsOpen(false); }}
        onSetMode={onSetMode} onRefreshPlan={onRefreshPlan} onStopAll={onStopAll}
        onOpenChat={onOpenChat} onClose={onClose}
      />

      <div className="flex min-h-0 flex-1 flex-col gap-2.5 overflow-hidden px-1">
        {enabled && isError && (
          <div role="alert" data-coordinator-fetch-error="true" className="shrink-0 rounded-xl border border-danger-border bg-danger-bg/75 px-3.5 py-2 text-[12px] text-danger-fg">
            {t("coordinator.fetchErrorOverlay")}
          </div>
        )}
        {status?.config_error && (
          <div role="alert" data-coordinator-config-error="true" className="shrink-0 rounded-xl border border-danger-border bg-danger-bg/75 px-3.5 py-2 text-[12px] text-danger-fg">
            {t("coordinator.configErrorPrefix", { error: status.config_error })}
          </div>
        )}
        {enabled && status?.paused_by_breaker && (
          <div role="alert" data-coordinator-overlay-breaker="true" className="shrink-0 flex items-center gap-2 rounded-xl border border-warning-border bg-warning-bg/75 px-3.5 py-2 text-[12px] text-warning-fg">
            <AlertTriangle className="size-3.5 shrink-0" />
            <span>{status.pause_reason || t("coordinator.breakerOverlayDefault")}</span>
          </div>
        )}

        <CoordinatorQuietTelemetry
          status={status} daySummary={daySummary} autonomy={autonomy} enabled={enabled}
          limitsOpen={showInlineLimits} busyAction={busyAction}
          onToggleLimits={() => { if (tab === "runners") setTab("dispatches"); setLimitsOpen((prev) => (tab === "runners" ? true : !prev)); }}
          onResetWave={() => onSetMode({ reset_wave: true })}
          onOpenAutonomySettings={() => setTab("runners")}
        />

        <CoordinatorAutonomyBar
          autonomy={autonomy} enabled={enabled} busyAction={busyAction} nowMs={nowMs}
          onVetoMerge={onVetoMerge} onUndoMerge={onUndoMerge}
          onOpenTask={onOpenTask ? handleOpenTask : undefined}
        />

        {props.onUpdateAutonomy && tab !== "runners" && (
          <AutonomyCalibrationBanner
            autonomy={autonomy}
            enabled={enabled}
            busyAction={busyAction}
            onApplyLevel={(level: ControlLevel) => props.onUpdateAutonomy?.({ control_level: level })}
            className="shrink-0"
          />
        )}

        <SmoothCollapse open={showInlineLimits} className="shrink-0">
          {showInlineLimits && status && (
            <CoordinatorLimitsEditor status={status} enabled={enabled} busyAction={busyAction} variant="inline" onSaveLimits={onSetMode} onCancel={() => setLimitsOpen(false)} />
          )}
        </SmoothCollapse>

        <CoordinatorActiveTabBody
          props={props} tab={tab} runnerList={runnerList}
          selectedId={selectedId} setSelectedId={setSelectedId} handleOpenTask={handleOpenTask}
        />
      </div>
    </motion.div>
  );
}

export function CoordinatorOverlay({
  isLive, initialTab, daySummary, entities, isInboxZero, onRefreshSummary, onSwitchToThreads, onOpenZones, onOpenChat, onClose, onOpenEntity,
}: {
  isLive: boolean; initialTab?: CoordinatorOverlayTab; daySummary?: DaySummaryResponse; entities?: StreamEntity[];
  isInboxZero?: boolean; onRefreshSummary?: () => void; onSwitchToThreads?: () => void; onOpenZones?: () => void;
  onOpenChat?: () => void; onClose: () => void; onOpenEntity: (code: string) => void;
}) {
  const coord = useCoordinator(isLive);
  const chief = useChiefCoordinator(isLive);
  const autonomyCtl = useCoordinatorAutonomy(isLive);

  return (
    <CoordinatorOverlayView
      status={coord.status} runners={coord.runners} defaultProfile={coord.defaultProfile}
      enabled={isLive} isError={coord.isError} busyAction={coord.busyAction || chief.busyAction || autonomyCtl.busyAction}
      initialTab={initialTab} daySummary={daySummary} entities={entities} isInboxZero={isInboxZero}
      onRefreshSummary={onRefreshSummary} onSwitchToThreads={onSwitchToThreads} onOpenZones={onOpenZones}
      onOpenChat={onOpenChat} onClose={onClose} onOpenTask={onOpenEntity} onSetMode={coord.setMode}
      onRefreshPlan={coord.refreshPlan} onStopAll={coord.stopAll} onApprove={coord.approveSelections}
      onSkip={coord.skipDispatches} onStopDispatch={coord.stopDispatch} onRetryDispatch={coord.retryDispatch}
      onResumeDispatch={chief.resumeDispatch} onResumeInterrupted={chief.resumeInterrupted}
      onSaveRunners={coord.saveRunners} onDryRun={coord.dryRunRunner}
      chiefStatus={chief.chiefStatus} cards={chief.cards} cardsStateDigest={chief.cardsStateDigest}
      intakeJobs={chief.intakeJobs} chatEntries={chief.chatEntries} expiredCardIds={chief.expiredCardIds}
      chiefProfile={chief.chiefProfile} intakeProfile={chief.intakeProfile}
      onChangeChiefProfile={chief.setChiefProfile} onChangeIntakeProfile={chief.setIntakeProfile}
      onWakeChief={chief.wakeChief} onResetChiefSession={chief.resetSession}
      onDecideCard={chief.decideCard} onRebuildExpiredCard={chief.rebuildExpiredCard}
      onEnqueueIntake={chief.enqueueIntake} onMarkChiefRead={chief.markRead}
      autonomy={autonomyCtl.autonomy} onUpdateAutonomy={autonomyCtl.updateAutonomy}
      onOverrideGateDecision={autonomyCtl.overrideDecision}
      onVetoMerge={autonomyCtl.vetoMerge} onUndoMerge={autonomyCtl.undoMerge}
    />
  );
}
