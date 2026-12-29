import {
  AlertCircle,
  Clock,
  GitBranch,
  PlayCircle,
  RotateCcw,
  Terminal,
} from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { t, useLocale } from "@/lib/i18n";
import { CoordinatorLogViewer } from "./coordinator-log-viewer";
import {
  canResumeDispatch,
  type Dispatch,
  formatIdleDuration,
  getDispatchStatusMeta,
  type LogsResponse,
  type ResumeRequest,
  type Waiting,
} from "./types";

const DEFAULT_RECENT_VISIBLE = 6;

export type RecentDispatchFilter = "all" | "failed" | "completed";

function dispatchSortTimestamp(d: Dispatch): number {
  const raw = d.ended_at || d.updated_at || d.started_at || d.created_at;
  if (!raw) return 0;
  const parsed = Date.parse(raw);
  return Number.isFinite(parsed) ? parsed : 0;
}

export function isFailedOrStoppedDispatch(d: Dispatch): boolean {
  const st = (d.status || "").trim().toLowerCase();
  return st === "failed" || st === "stopped" || st === "skipped";
}

export function sortRecentDispatches(dispatches: Dispatch[]): Dispatch[] {
  return [...dispatches].sort((a, b) => {
    const dt = dispatchSortTimestamp(b) - dispatchSortTimestamp(a);
    return dt !== 0 ? dt : b.id - a.id;
  });
}

export function countRecentFailures(dispatches: Dispatch[]): number {
  let count = 0;
  for (const d of dispatches) {
    if ((d.status || "").trim().toLowerCase() === "failed") {
      count += 1;
    }
  }
  return count;
}

export function DockWaitingBar({
  waiting,
  onOpenTask,
}: {
  waiting: Waiting[];
  onOpenTask?: (code: string) => void;
}) {
  if (waiting.length === 0) return null;
  return (
    <div
      data-dock-waiting-summary="true"
      className="flex flex-wrap items-center gap-1.5 px-3 py-1.5 text-[11px] text-muted-foreground"
    >
      <span className="font-medium text-foreground-secondary">
        {t("coordinator.dockWaitingHeading")}:
      </span>
      {waiting.slice(0, 6).map((w) => (
        <button
          key={`${w.task}:${w.part}`}
          type="button"
          onClick={() => onOpenTask?.(w.task)}
          title={w.reasons?.map((r) => r.message || r.code).join("; ") || undefined}
          className="inline-flex items-center gap-1 rounded border border-border-subtle bg-surface-subtle/50 px-1.5 py-0 font-mono text-[10px] text-foreground-secondary hover:border-border hover:text-foreground cursor-pointer"
        >
          <span>{w.task}</span>
          {w.part && <span className="text-muted-foreground">{w.part}</span>}
        </button>
      ))}
      {waiting.length > 6 && (
        <span className="font-mono text-[10px]">+{waiting.length - 6}</span>
      )}
    </div>
  );
}

export function DockRecentStatusChips({
  recentCount,
  failedCount,
  expanded,
}: {
  recentCount: number;
  failedCount: number;
  expanded: boolean;
}) {
  if (recentCount === 0 && failedCount === 0) return null;
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5">
      {failedCount > 0 && (
        <span
          data-chat-dock-failed-count={failedCount}
          className="inline-flex items-center gap-1 rounded-full border border-danger-border/70 bg-danger-bg/60 px-1.5 py-0.5 font-mono text-[10px] font-medium text-danger-fg"
        >
          <AlertCircle className="size-2.5 shrink-0" aria-hidden="true" />
          <span>
            {t("coordinator.dispatchFailed")}: {failedCount}
          </span>
        </span>
      )}
      {recentCount > 0 && !expanded && (
        <span
          data-chat-dock-recent-count={recentCount}
          className="hidden sm:inline-flex items-center rounded-full border border-border-subtle bg-surface-subtle/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground"
        >
          {t("coordinator.chatSettingsRecentDispatches")}: {recentCount}
        </span>
      )}
    </span>
  );
}

function DockRecentDispatchActions(props: {
  dispatch: Dispatch;
  enabled: boolean;
  busyAction: string | null;
  endedAgo: string;
  logsOpen: boolean;
  onToggleLogs: () => void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
}) {
  const { dispatch, enabled, busyAction, endedAgo, logsOpen } = props;
  const statusMeta = getDispatchStatusMeta(dispatch.status);
  const dis = !enabled || Boolean(busyAction);
  const canResume = canResumeDispatch(dispatch);

  return (
    <div className="flex shrink-0 flex-nowrap items-center gap-1.5">
      {dispatch.profile_id && (
        <Badge variant="outline" mono className="h-4 px-1.5 py-0 text-[10px]">
          {dispatch.profile_id}
        </Badge>
      )}
      {dispatch.branch && (
        <span
          title={dispatch.branch}
          className="hidden md:inline-flex max-w-[140px] items-center gap-0.5 font-mono text-[10px] text-muted-foreground"
        >
          <GitBranch className="size-2.5 shrink-0" aria-hidden="true" />
          <span className="truncate">{dispatch.branch}</span>
        </span>
      )}
      {endedAgo && (
        <span className="inline-flex items-center gap-0.5 font-mono text-[10.5px] text-muted-foreground">
          <Clock className="size-2.5" aria-hidden="true" />
          {endedAgo}
        </span>
      )}
      <Button
        type="button"
        variant={logsOpen ? "secondary" : "ghost"}
        size="xs"
        data-dock-dispatch-log-toggle={dispatch.id}
        aria-expanded={logsOpen}
        onClick={props.onToggleLogs}
        className="h-6 px-1.5 text-[10.5px]"
      >
        <Terminal className="size-3" />
        <span>{logsOpen ? t("coordinator.dockLogsHide") : t("coordinator.dockLogsShow")}</span>
      </Button>
      {canResume && props.onResumeDispatch && (
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-dock-dispatch-resume={dispatch.id}
          disabled={dis}
          onClick={() => void props.onResumeDispatch?.(dispatch.id, { profile_id: dispatch.profile_id })}
          className="h-6 px-1.5 text-[10.5px]"
        >
          <PlayCircle className="size-3" />
          <span>{t("coordinator.dispatchResume")}</span>
        </Button>
      )}
      {statusMeta.canRetry && props.onRetryDispatch && (
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-dock-dispatch-retry={dispatch.id}
          disabled={dis}
          onClick={() => void props.onRetryDispatch?.(dispatch.id, dispatch.profile_id)}
          className="h-6 px-1.5 text-[10.5px]"
        >
          <RotateCcw className="size-3" />
          <span>{t("common.retry")}</span>
        </Button>
      )}
    </div>
  );
}

function DockRecentDispatchRow(props: {
  dispatch: Dispatch;
  enabled: boolean;
  busyAction: string | null;
  nowMs: number;
  logsOpen: boolean;
  initialLogs?: LogsResponse | null;
  onToggleLogs: () => void;
  onOpenTask?: (taskCode: string) => void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
}) {
  const { dispatch, enabled, busyAction, nowMs, logsOpen, initialLogs, onOpenTask } = props;
  const [locale] = useLocale();
  const statusMeta = getDispatchStatusMeta(dispatch.status);
  const endedAgo = formatIdleDuration(
    dispatch.ended_at || dispatch.updated_at || dispatch.started_at || dispatch.created_at,
    nowMs,
    locale,
  );
  const errPreview = (dispatch.error_message || "").replace(/\s+/g, " ").trim();

  return (
    <div
      data-dock-recent-dispatch={dispatch.id}
      data-dock-recent-status={dispatch.status}
      className="min-w-0 transition-colors hover:bg-surface-subtle/35"
    >
      <div className="flex flex-nowrap items-center justify-between gap-2 px-3 py-2 text-[11.5px]">
        <div className="flex min-w-0 flex-1 flex-nowrap items-center gap-1.5 overflow-hidden">
          <Status variant={statusMeta.variant} ping={false} className="shrink-0">
            {statusMeta.label}
          </Status>
          {onOpenTask ? (
            <button
              type="button"
              data-dock-recent-open-task={dispatch.task_key}
              onClick={() => onOpenTask(dispatch.task_key)}
              className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer"
            >
              {dispatch.task_key}
            </button>
          ) : (
            <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">
              {dispatch.task_key}
            </span>
          )}
          {dispatch.part_key && (
            <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
              {dispatch.part_key}
            </span>
          )}
          {dispatch.task_title && (
            <span title={dispatch.task_title} className="min-w-0 flex-1 truncate text-foreground-secondary">
              {dispatch.task_title}
            </span>
          )}
        </div>
        <DockRecentDispatchActions
          dispatch={dispatch}
          enabled={enabled}
          busyAction={busyAction}
          endedAgo={endedAgo}
          logsOpen={logsOpen}
          onToggleLogs={props.onToggleLogs}
          onRetryDispatch={props.onRetryDispatch}
          onResumeDispatch={props.onResumeDispatch}
        />
      </div>
      {errPreview && (
        <div
          data-dock-dispatch-error={dispatch.id}
          title={dispatch.error_message || undefined}
          className="mx-3 mb-2 truncate rounded-md border border-danger-border/50 bg-danger-bg/45 px-2 py-1 font-mono text-[10.5px] text-danger-fg"
        >
          {errPreview}
        </div>
      )}
      <SmoothCollapse open={logsOpen}>
        {logsOpen && (
          <div data-dock-inline-logs={dispatch.id} className="border-t border-border-subtle bg-canvas/50">
            <CoordinatorLogViewer
              dispatch={dispatch}
              enabled={enabled && !initialLogs}
              initialLogs={initialLogs && initialLogs.dispatch_id === dispatch.id ? initialLogs : null}
              busyAction={busyAction}
              onOpenTask={onOpenTask}
              onResumeDispatch={
                props.onResumeDispatch
                  ? (id, p) => props.onResumeDispatch?.(id, { profile_id: p })
                  : undefined
              }
              onRetryDispatch={props.onRetryDispatch}
              className="min-h-[200px] max-h-[260px] rounded-none border-0 shadow-none"
            />
          </div>
        )}
      </SmoothCollapse>
    </div>
  );
}

export function DockRecentDispatchesSection(props: {
  recentDispatches: Dispatch[];
  enabled: boolean;
  busyAction: string | null;
  nowMs: number;
  logDispatchId: number | null;
  initialLogs?: LogsResponse | null;
  onToggleLogs: (id: number) => void;
  onOpenTask?: (taskCode: string) => void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
}) {
  const { recentDispatches } = props;
  const [filter, setFilter] = React.useState<RecentDispatchFilter>("all");
  const [showAll, setShowAll] = React.useState(false);

  const sorted = React.useMemo(() => sortRecentDispatches(recentDispatches), [recentDispatches]);
  if (sorted.length === 0) return null;

  const failedList = sorted.filter(isFailedOrStoppedDispatch);
  const completedList = sorted.filter((d) => (d.status || "").trim().toLowerCase() === "completed");
  const activeFilter: RecentDispatchFilter =
    filter === "failed" && failedList.length === 0
      ? "all"
      : filter === "completed" && completedList.length === 0
        ? "all"
        : filter;
  const filtered =
    activeFilter === "failed"
      ? failedList
      : activeFilter === "completed"
        ? completedList
        : sorted;
  const visible = showAll ? filtered : filtered.slice(0, DEFAULT_RECENT_VISIBLE);
  const hiddenCount = Math.max(0, filtered.length - visible.length);

  const pillCls = (selected: boolean) =>
    cn(
      "rounded-md px-1.5 py-0.5 text-[10px] font-medium transition-colors cursor-pointer",
      selected
        ? "bg-surface text-foreground shadow-xs border border-border-subtle"
        : "text-muted-foreground hover:text-foreground",
    );

  return (
    <div data-dock-recent-section="true" className="divide-y divide-border-subtle">
      <div className="flex flex-wrap items-center justify-between gap-2 bg-surface-subtle/35 px-3 py-1.5">
        <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
          {t("coordinator.chatSettingsRecentDispatches")} ({sorted.length})
        </span>
        {(failedList.length > 0 || completedList.length > 0) && (
          <div role="group" data-dock-recent-filters="true" className="inline-flex items-center gap-1">
            <button
              type="button"
              data-dock-recent-filter="all"
              aria-pressed={activeFilter === "all"}
              onClick={() => setFilter("all")}
              className={pillCls(activeFilter === "all")}
            >
              {t("common.all")} ({sorted.length})
            </button>
            {failedList.length > 0 && (
              <button
                type="button"
                data-dock-recent-filter="failed"
                aria-pressed={activeFilter === "failed"}
                onClick={() => setFilter("failed")}
                className={pillCls(activeFilter === "failed")}
              >
                {t("coordinator.dispatchFailed")} ({failedList.length})
              </button>
            )}
            {completedList.length > 0 && (
              <button
                type="button"
                data-dock-recent-filter="completed"
                aria-pressed={activeFilter === "completed"}
                onClick={() => setFilter("completed")}
                className={pillCls(activeFilter === "completed")}
              >
                {t("coordinator.dispatchCompleted")} ({completedList.length})
              </button>
            )}
          </div>
        )}
      </div>
      {visible.map((dispatch) => (
        <DockRecentDispatchRow
          key={dispatch.id}
          dispatch={dispatch}
          enabled={props.enabled}
          busyAction={props.busyAction}
          nowMs={props.nowMs}
          logsOpen={props.logDispatchId === dispatch.id}
          initialLogs={props.initialLogs}
          onToggleLogs={() => props.onToggleLogs(dispatch.id)}
          onOpenTask={props.onOpenTask}
          onRetryDispatch={props.onRetryDispatch}
          onResumeDispatch={props.onResumeDispatch}
        />
      ))}
      {(hiddenCount > 0 || (showAll && filtered.length > DEFAULT_RECENT_VISIBLE)) && (
        <button
          type="button"
          data-dock-recent-toggle-more="true"
          onClick={() => setShowAll((v) => !v)}
          className="flex w-full items-center justify-center px-3 py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle/50 hover:text-foreground cursor-pointer"
        >
          {showAll ? t("common.collapse") : t("sheet.showAllPlus", { count: hiddenCount })}
        </button>
      )}
    </div>
  );
}
