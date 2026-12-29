import {
  AlertTriangle, ChevronUp, Clock, GitBranch, Lock, LockOpen, Play,
  PlayCircle, RefreshCw, RotateCcw, Settings, Square, Terminal,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { isRunHeld, releaseRunHold, useRunHoldStoreVersion } from "@/api/desk/hold";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { t, useLocale, useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import {
  CONTROL_LEVELS, type CoordinatorAutonomyStatus, resolveEffectiveControlLevel,
} from "./autonomy-api";
import {
  countRecentFailures,
  DockRecentDispatchesSection,
  DockRecentStatusChips,
  DockWaitingBar,
} from "./chat-live-agents-history";
import { CoordinatorLogViewer } from "./coordinator-log-viewer";
import { LiveDiffButton, LiveDiffDrawer, type LiveDiffTarget } from "./live-diff-drawer";
import {
  canResumeDispatch, type CoordinatorManualRun, type CoordinatorStatusResponse,
  type DetectedRunner, type Dispatch, formatIdleDuration, coordinatorState,
  getDispatchStatusMeta, groupDispatches, type LogsResponse,
  type ModeRequest, normalizeDispatches, normalizeManualRuns,
  normalizeRunners, normalizeWaiting, type ResumeRequest, resolveDefaultProfileId,
} from "./types";
import type { DispatchApprovalSelection } from "./use-coordinator";

export interface ChatLiveAgentsDockProps {
  status: CoordinatorStatusResponse | null;
  runners: DetectedRunner[];
  defaultProfile?: string;
  autonomy?: CoordinatorAutonomyStatus | null;
  enabled: boolean;
  isError?: boolean;
  busyAction: string | null;
  nowMs?: number;
  initialExpanded?: boolean;
  initialLogDispatchId?: number | null;
  initialLogs?: LogsResponse | null;
  onOpenSettings?: () => void;
  onOpenTask?: (taskCode: string) => void;
  onApprove?: (selections: DispatchApprovalSelection[]) => Promise<unknown> | void;
  onSkip?: (ids: number[]) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
  onRefreshPlan?: () => Promise<unknown> | void;
  onSetMode?: (req: ModeRequest) => Promise<unknown> | void;
}

function deriveDockState(props: ChatLiveAgentsDockProps) {
  const { status, runners, defaultProfile, autonomy, enabled, isError = false } = props;
  const grouped = groupDispatches(normalizeDispatches(status));
  const manualRuns = normalizeManualRuns(status);
  const waiting = normalizeWaiting(status);
  const fallbackProfile = resolveDefaultProfileId(
    normalizeRunners(runners),
    defaultProfile || status?.default_profile,
  );
  const state = coordinatorState(status, enabled, isError);
  const liveDispatches = [...grouped.stalled, ...grouped.active];
  const pendingDispatches = grouped.pending;
  const recentDispatches = grouped.recent;
  const failedRecentCount = countRecentFailures(recentDispatches);
  const controlMeta = enabled && autonomy ? CONTROL_LEVELS[resolveEffectiveControlLevel(autonomy)] : null;
  const isIdle = !state.notice && state.totalActiveRuns === 0 && pendingDispatches.length === 0;
  const hasBodyContent =
    liveDispatches.length > 0 ||
    manualRuns.length > 0 ||
    pendingDispatches.length > 0 ||
    waiting.length > 0 ||
    recentDispatches.length > 0;
  return {
    ...state, manualRuns, waiting, fallbackProfile, liveDispatches, pendingDispatches,
    recentDispatches, failedRecentCount, controlMeta, isIdle, hasBodyContent,
  };
}
type DockState = ReturnType<typeof deriveDockState>;

function DockHoldControls({
  taskCode, part, runId, enabled, disabled,
}: { taskCode: string; part: string; runId: number; enabled: boolean; disabled: boolean }) {
  const [releasing, setReleasing] = React.useState(false);
  return (
    <>
      <Badge variant="warning" mono data-dock-hold-badge={runId} className="h-4 px-1.5 py-0 text-[10px]">
        <Lock className="mr-0.5 size-2.5" aria-hidden="true" />
        {t("coordinator.holdActiveBadge")}
      </Badge>
      {enabled && (
        <Button
          type="button" variant="outline" size="xs" data-dock-hold-release={runId}
          disabled={disabled || releasing}
          onClick={() => {
            setReleasing(true);
            void releaseRunHold({ taskCode, part, runId })
              .then(() => toast.success(t("diff.hold.releasedToast")))
              .catch((err: unknown) => toast.error(err instanceof Error ? err.message : String(err)))
              .finally(() => setReleasing(false));
          }}
          className="h-6 px-1.5 text-[10.5px]"
        >
          <LockOpen className="size-2.5" aria-hidden="true" />
          <span>{t("coordinator.holdReleaseShort")}</span>
        </Button>
      )}
    </>
  );
}

function DockDispatchActions(props: {
  dispatch: Dispatch; enabled: boolean; isBusy: boolean; elapsed: string; logsOpen: boolean;
  canResume: boolean; canRetry: boolean; canStop: boolean; onToggleLogs: () => void;
  onOpenDiff: React.MouseEventHandler<HTMLButtonElement>;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
}) {
  const { dispatch, enabled, isBusy, elapsed, logsOpen, canResume, canRetry, canStop } = props;
  const dis = !enabled || isBusy;
  const runId = dispatch.work_run_id ?? 0;
  const holdActive = runId > 0 && isRunHeld(runId, Boolean((dispatch as { hold_active?: boolean }).hold_active));
  return (
    <div className="flex shrink-0 flex-nowrap items-center gap-1.5">
      {holdActive && (
        <DockHoldControls taskCode={dispatch.task_key} part={dispatch.part_key} runId={runId} enabled={enabled} disabled={dis} />
      )}
      {dispatch.profile_id && (
        <Badge variant="outline" mono className="h-4 px-1.5 py-0 text-[10px]">
          {dispatch.profile_id}
        </Badge>
      )}
      {elapsed && (
        <span className="inline-flex items-center gap-0.5 font-mono text-[10.5px] text-muted-foreground">
          <Clock className="size-2.5" />{elapsed}
        </span>
      )}
      {enabled && Boolean(dispatch.work_run_id && dispatch.branch) && (
        <LiveDiffButton compact onClick={props.onOpenDiff} />
      )}
      <Button
        type="button" variant={logsOpen ? "secondary" : "ghost"} size="xs"
        data-dock-dispatch-log-toggle={dispatch.id} aria-expanded={logsOpen}
        onClick={props.onToggleLogs} className="h-6 px-1.5 text-[10.5px]"
      >
        <Terminal className="size-3" />
        <span>{logsOpen ? t("coordinator.dockLogsHide") : t("coordinator.dockLogsShow")}</span>
      </Button>
      {canResume && props.onResumeDispatch && (
        <Button
          type="button" variant="outline" size="xs" data-dock-dispatch-resume={dispatch.id}
          disabled={dis} onClick={() => void props.onResumeDispatch?.(dispatch.id, { profile_id: dispatch.profile_id })}
          className="h-6 px-1.5 text-[10.5px]"
        >
          <PlayCircle className="size-3" /><span>{t("coordinator.dispatchResume")}</span>
        </Button>
      )}
      {canRetry && props.onRetryDispatch && (
        <Button
          type="button" variant="outline" size="xs" data-dock-dispatch-retry={dispatch.id}
          disabled={dis} onClick={() => void props.onRetryDispatch?.(dispatch.id, dispatch.profile_id)}
          className="h-6 px-1.5 text-[10.5px]"
        >
          <RotateCcw className="size-3" /><span>{t("common.retry")}</span>
        </Button>
      )}
      {canStop && props.onStopDispatch && (
        <Button
          type="button" variant="destructive-outline" size="xs" data-dock-dispatch-stop={dispatch.id}
          disabled={dis} onClick={() => void props.onStopDispatch?.(dispatch.id)}
          className="h-6 px-1.5 text-[10.5px]"
        >
          <Square className="size-2.5" /><span>{t("coordinator.dispatchStop")}</span>
        </Button>
      )}
    </div>
  );
}

function DockDispatchRow(props: {
  dispatch: Dispatch; enabled: boolean; busyAction: string | null; nowMs: number;
  logsOpen: boolean; initialLogs?: LogsResponse | null; onToggleLogs: () => void;
  onOpenDiff: React.MouseEventHandler<HTMLButtonElement>;
  onOpenTask?: (taskCode: string) => void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
}) {
  const { dispatch, enabled, busyAction, nowMs, logsOpen, initialLogs, onOpenTask } = props;
  const [locale] = useLocale();
  const statusMeta = getDispatchStatusMeta(dispatch.status);
  const elapsed = formatIdleDuration(dispatch.started_at || dispatch.created_at, nowMs, locale);
  return (
    <div data-dock-dispatch-row={dispatch.id} className="min-w-0">
      <div className="flex flex-nowrap items-center justify-between gap-2.5 px-3 py-2 text-[11.5px]">
        <div className="flex min-w-0 flex-1 flex-nowrap items-center gap-1.5 overflow-hidden">
          <Status variant={statusMeta.variant} ping={statusMeta.ping} className="shrink-0">
            {statusMeta.label}
          </Status>
          {onOpenTask ? (
            <button
              type="button" data-dock-dispatch-open-task={dispatch.task_key}
              onClick={() => onOpenTask(dispatch.task_key)}
              className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer"
            >{dispatch.task_key}</button>
          ) : (
            <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">{dispatch.task_key}</span>
          )}
          {dispatch.part_key && <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{dispatch.part_key}</span>}
          {dispatch.task_title && (
            <span title={dispatch.task_title} className="min-w-0 flex-1 truncate text-foreground-secondary">
              {dispatch.task_title}
            </span>
          )}
        </div>
        <DockDispatchActions
          dispatch={dispatch} enabled={enabled} isBusy={Boolean(busyAction)} elapsed={elapsed}
          logsOpen={logsOpen} canResume={canResumeDispatch(dispatch)} canRetry={statusMeta.canRetry}
          canStop={statusMeta.canStop} onToggleLogs={props.onToggleLogs}
          onOpenDiff={props.onOpenDiff}
          onStopDispatch={props.onStopDispatch} onRetryDispatch={props.onRetryDispatch}
          onResumeDispatch={props.onResumeDispatch}
        />
      </div>
      <SmoothCollapse open={logsOpen}>
        {logsOpen && (
          <div data-dock-inline-logs={dispatch.id} className="border-t border-border-subtle bg-canvas/50">
            <CoordinatorLogViewer
              dispatch={dispatch} enabled={enabled && !initialLogs}
              initialLogs={initialLogs && initialLogs.dispatch_id === dispatch.id ? initialLogs : null}
              busyAction={busyAction} onOpenTask={onOpenTask}
              onResumeDispatch={props.onResumeDispatch ? (id, p) => props.onResumeDispatch?.(id, { profile_id: p }) : undefined}
              onStopDispatch={props.onStopDispatch} onRetryDispatch={props.onRetryDispatch}
              className="min-h-[200px] max-h-[260px] rounded-none border-0 shadow-none"
            />
          </div>
        )}
      </SmoothCollapse>
    </div>
  );
}

function DockManualRunRow({
  run, nowMs, onOpenTask,
}: { run: CoordinatorManualRun; nowMs: number; onOpenTask?: (taskCode: string) => void }) {
  const [locale] = useLocale();
  const elapsed = formatIdleDuration(run.started_at, nowMs, locale);
  const holdActive = run.run_id > 0 && isRunHeld(run.run_id, Boolean((run as { hold_active?: boolean }).hold_active));
  return (
    <div data-dock-manual-run={run.run_id} className="flex flex-nowrap items-center justify-between gap-2.5 px-3 py-2 text-[11.5px]">
      <div className="flex min-w-0 flex-1 flex-nowrap items-center gap-1.5 overflow-hidden">
        <Status variant={holdActive ? "warning" : "info"} ping={!holdActive} className="shrink-0">
          {holdActive ? t("coordinator.holdActiveBadge") : t("coordinator.dockManualBadge")}
        </Status>
        {onOpenTask ? (
          <button
            type="button" data-dock-manual-open-task={run.task_key} onClick={() => onOpenTask(run.task_key)}
            className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer"
          >{run.task_key}</button>
        ) : (
          <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">{run.task_key}</span>
        )}
        {run.part_key && <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{run.part_key}</span>}
        {run.title && (
          <span title={run.title} className="min-w-0 flex-1 truncate text-foreground-secondary">
            {run.title}
          </span>
        )}
      </div>
      <div className="flex shrink-0 flex-nowrap items-center gap-1.5 text-[10.5px] text-muted-foreground">
        {holdActive && (
          <DockHoldControls taskCode={run.task_key} part={run.part_key ?? ""} runId={run.run_id} enabled disabled={false} />
        )}
        {run.holder && <Badge variant="outline" mono className="h-4 px-1.5 py-0 text-[10px]">{run.holder}</Badge>}
        {run.branch && (
          <span className="inline-flex max-w-[180px] items-center gap-1 font-mono text-[10.5px]">
            <GitBranch className="size-2.5 shrink-0" /><span className="truncate">{run.branch}</span>
          </span>
        )}
        {elapsed && (
          <span className="inline-flex items-center gap-0.5 font-mono text-[10.5px]">
            <Clock className="size-2.5" />{elapsed}
          </span>
        )}
      </div>
    </div>
  );
}

function DockReadyWaveList(props: {
  pendingDispatches: Dispatch[]; fallbackProfile: string; enabled: boolean; busyAction: string | null;
  showSectionHeading?: boolean;
  onApprove?: (selections: DispatchApprovalSelection[]) => Promise<unknown> | void;
  onSkip?: (ids: number[]) => Promise<unknown> | void;
  onOpenTask?: (taskCode: string) => void;
}) {
  const {
    pendingDispatches,
    fallbackProfile,
    enabled,
    busyAction,
    showSectionHeading = false,
    onApprove,
    onSkip,
    onOpenTask,
  } = props;
  if (pendingDispatches.length === 0) return null;
  const dis = !enabled || Boolean(busyAction);
  return (
    <div data-dock-ready-wave="true" className="divide-y divide-border-subtle">
      {showSectionHeading && (
        <div className="flex items-center justify-between gap-2 bg-surface-subtle/30 px-3 py-1.5 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
          <span>
            {t("coordinator.dockReadyWaveHeading")} ({pendingDispatches.length})
          </span>
        </div>
      )}
      {pendingDispatches.map((d) => (
        <div key={d.id} data-dock-pending-dispatch={d.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-[12px]">
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            {onOpenTask ? (
              <button type="button" onClick={() => onOpenTask(d.task_key)} className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer">
                {d.task_key}
              </button>
            ) : (
              <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">{d.task_key}</span>
            )}
            {d.part_key && <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{d.part_key}</span>}
            {d.task_title && <span className="truncate text-foreground-secondary">{d.task_title}</span>}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <span className="font-mono text-[11px] text-muted-foreground">
              {d.profile_id || fallbackProfile}
            </span>
            {onApprove && (
              <Button type="button" variant="outline" size="xs" disabled={dis}
                onClick={() => void onApprove([{ id: d.id, profileId: d.profile_id || fallbackProfile }])}
                className="h-6 px-2 text-[11px]"
              >
                <Play className="size-2.5" />{t("coordinator.dockStartOne")}
              </Button>
            )}
            {onSkip && (
              <Button type="button" variant="ghost" size="xs" disabled={dis}
                onClick={() => void onSkip([d.id])} className="h-6 px-2 text-[11px] text-muted-foreground"
              >
                {t("coordinator.dockSkipOne")}
              </Button>
            )}
          </div>
        </div>
      ))}
    </div>
  );
}

function DockHeaderActions({
  props, state,
}: {
  props: ChatLiveAgentsDockProps; state: DockState;
}) {
  const { enabled, busyAction, onApprove, onRefreshPlan, onOpenSettings, onSetMode } = props;
  const dis = !enabled || Boolean(busyAction);
  const quietMeta = [
    props.status ? state.modeMeta.shortLabel : "",
    state.controlMeta?.shortLabel,
    props.status && state.fallbackProfile,
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <div className="flex shrink-0 items-center gap-2">
      {quietMeta && (
        <span className="hidden sm:inline font-mono text-[11px] text-muted-foreground">
          {quietMeta}
        </span>
      )}
      {state.waveLimitReached && onSetMode && (
        <Button type="button" variant="outline" size="xs" disabled={dis} onClick={() => void onSetMode({ reset_wave: true })} className="h-6 px-2 text-[10.5px] text-warning-fg">
          <AlertTriangle className="size-3" /><span>{t("coordinator.resetWave")}</span>
        </Button>
      )}
      {state.pendingDispatches.length >= 2 && onApprove && (
        <Button
          type="button"
          variant="primary"
          size="xs"
          data-chat-dock-start-wave="true"
          disabled={dis}
          onClick={() => void onApprove(state.pendingDispatches.map((d) => ({ id: d.id, profileId: d.profile_id || state.fallbackProfile })))}
          className="h-6 px-2 text-[11px]"
        >
          <Play className="size-3" /><span>{t("coordinator.dockStartAll", { count: state.pendingDispatches.length })}</span>
        </Button>
      )}
      {state.isIdle && onRefreshPlan && (
        <Button
          type="button" variant="ghost" size="icon-sm" aria-label={t("coordinator.dockRefreshWave")}
          data-chat-dock-refresh-wave="true" disabled={Boolean(busyAction)}
          onClick={() => void onRefreshPlan()} className="size-6 text-muted-foreground hover:text-foreground"
        >
          <RefreshCw className={cn("size-3", busyAction === "refresh" && "animate-spin")} />
        </Button>
      )}
      {onOpenSettings && (
        <Button
          type="button" variant="ghost" size="icon-sm" aria-label={t("coordinator.chatSettingsOpenAria")}
          data-chat-dock-open-settings="true" onClick={onOpenSettings}
          className="size-6 text-muted-foreground hover:text-foreground"
        >
          <Settings className="size-3.5" />
        </Button>
      )}
    </div>
  );
}

function DockHeaderStrip({
  props, state, expanded, onToggleExpand,
}: {
  props: ChatLiveAgentsDockProps; state: DockState; expanded: boolean;
  onToggleExpand: () => void;
}) {
  const statusCode =
    state.notice?.code ??
    (state.hasActiveRuns ? "active" : state.readyCount > 0 ? "queued" : "idle");
  const primaryLabel =
    state.notice?.label ??
    (state.hasActiveRuns
      ? t("coordinator.dockStatusWorking", { count: state.totalActiveRuns ?? 0 })
      : state.readyCount > 0
        ? t("coordinator.dockStatusQueued", { count: state.readyCount })
        : t("coordinator.dockStatusIdleShort"));

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
      <button
        type="button" data-chat-dock-toggle="true" aria-expanded={expanded}
        aria-label={t("coordinator.dockExpandAria")} disabled={!state.hasBodyContent}
        onClick={onToggleExpand}
        className={cn("flex min-w-0 flex-1 items-center gap-2 text-left", state.hasBodyContent ? "cursor-pointer" : "cursor-default")}
      >
        {state.hasBodyContent && (
          <span className="shrink-0 text-muted-foreground">
            <ChevronUp
              className={cn(
                "size-3.5 transition-transform duration-200 motion-reduce:transition-none",
                expanded && "rotate-180",
              )}
            />
          </span>
        )}
        {state.notice ? (
          <Status
            variant={state.variant}
            ping={state.ping}
            data-chat-dock-status={statusCode}
          >
            {primaryLabel}
          </Status>
        ) : (
          <span
            data-chat-dock-status={statusCode}
            className={cn(
              "inline-flex items-center gap-1.5 text-xs",
              state.hasActiveRuns || state.readyCount > 0
                ? "font-medium text-foreground"
                : "text-muted-foreground",
            )}
          >
            <span
              aria-hidden="true"
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                state.hasActiveRuns
                  ? "bg-success-fg"
                  : state.readyCount > 0
                    ? "bg-info-fg"
                    : "bg-muted-foreground/55",
              )}
            />
            <span>{primaryLabel}</span>
          </span>
        )}
        {state.waiting.length > 0 && !expanded && (
          <span data-chat-dock-ready-summary="true" className="font-mono text-[11px] text-muted-foreground">
            · {t("coordinator.dockWaitingOnly", { waiting: state.waiting.length })}
          </span>
        )}
        <DockRecentStatusChips
          recentCount={state.recentDispatches.length}
          failedCount={state.failedRecentCount}
          expanded={expanded}
        />
      </button>
      <DockHeaderActions props={props} state={state} />
    </div>
  );
}

export function ChatLiveAgentsDock(props: ChatLiveAgentsDockProps) {
  useT();
  useRunHoldStoreVersion();
  const state = deriveDockState(props);
  const [expanded, setExpanded] = React.useState(Boolean(props.initialExpanded));
  const [logDispatchId, setLogDispatchId] = React.useState<number | null>(props.initialLogDispatchId ?? null);
  const [diffTarget, setDiffTarget] = React.useState<LiveDiffTarget | null>(null);
  const listScrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 22 });
  const nowMs = props.nowMs ?? Date.now();

  return (
    <section
      aria-label={t("coordinator.dockTitle")}
      data-chat-live-dock="true"
      data-chat-dock-placement="bottom"
      data-chat-dock-expanded={expanded && state.hasBodyContent ? "true" : "false"}
      data-chat-dock-idle={state.isIdle ? "true" : "false"}
      data-chat-dock-active-count={state.totalActiveRuns}
      className="overflow-hidden rounded-xl border border-border/70 bg-surface"
    >
      <SmoothCollapse open={expanded && state.hasBodyContent}>
        {expanded && state.hasBodyContent && (
          <div
            ref={listScrollRef} data-chat-dock-scroll="true"
            className="max-h-[38vh] overflow-y-auto no-scrollbar border-b border-border-subtle divide-y divide-border-subtle"
          >
            {state.liveDispatches.map((dispatch) => (
              <DockDispatchRow
                key={dispatch.id} dispatch={dispatch} enabled={props.enabled} busyAction={props.busyAction}
                nowMs={nowMs} logsOpen={logDispatchId === dispatch.id} initialLogs={props.initialLogs}
                onToggleLogs={() => setLogDispatchId((cur) => (cur === dispatch.id ? null : dispatch.id))}
                onOpenDiff={() => setDiffTarget({
                  dispatchId: dispatch.id,
                  label: `${dispatch.task_key} ${dispatch.part_key}`.trim(),
                  taskCode: dispatch.task_key,
                  partKey: dispatch.part_key,
                  runId: dispatch.work_run_id,
                })}
                onOpenTask={props.onOpenTask} onStopDispatch={props.onStopDispatch}
                onRetryDispatch={props.onRetryDispatch} onResumeDispatch={props.onResumeDispatch}
              />
            ))}
            {state.manualRuns.map((run) => (
              <DockManualRunRow key={`manual-${run.run_id}-${run.task_key}`} run={run} nowMs={nowMs} onOpenTask={props.onOpenTask} />
            ))}
            <DockReadyWaveList
              pendingDispatches={state.pendingDispatches} fallbackProfile={state.fallbackProfile}
              enabled={props.enabled} busyAction={props.busyAction}
              showSectionHeading={state.liveDispatches.length > 0 || state.manualRuns.length > 0}
              onApprove={props.onApprove} onSkip={props.onSkip} onOpenTask={props.onOpenTask}
            />
            <DockWaitingBar waiting={state.waiting} onOpenTask={props.onOpenTask} />
            <DockRecentDispatchesSection
              recentDispatches={state.recentDispatches}
              enabled={props.enabled}
              busyAction={props.busyAction}
              nowMs={nowMs}
              logDispatchId={logDispatchId}
              initialLogs={props.initialLogs}
              onToggleLogs={(id) => setLogDispatchId((cur) => (cur === id ? null : id))}
              onOpenTask={props.onOpenTask}
              onRetryDispatch={props.onRetryDispatch}
              onResumeDispatch={props.onResumeDispatch}
            />
          </div>
        )}
      </SmoothCollapse>
      <DockHeaderStrip
        props={props} state={state} expanded={expanded}
        onToggleExpand={() => {
          if (state.hasBodyContent) {
            setExpanded((v) => !v);
          }
        }}
      />
      <LiveDiffDrawer target={props.enabled ? diffTarget : null} onClose={() => setDiffTarget(null)} />
    </section>
  );
}
