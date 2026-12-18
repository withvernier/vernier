import {
  ChevronDown,
  Clock,
  GitBranch,
  Play,
  PlayCircle,
  RotateCcw,
  SkipForward,
  Square,
} from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { plural, t } from "@/lib/i18n";
import { parsePriorityPrefix } from "@/lib/stream-items";
import {
  canResumeDispatch,
  type DetectedRunner,
  type Dispatch,
  formatIdleDuration,
  getDispatchStatusMeta,
  getResumableDispatches,
  resolveDefaultProfileId,
  type Waiting,
} from "./types";

function formatPathsChipLabel(paths: string[]): string {
  const n = paths.length;
  const unit = plural(n, {
    one: t("coordinator.dispatchFileOne"),
    few: t("coordinator.dispatchFileFew"),
    many: t("coordinator.dispatchFileMany"),
    other: t("coordinator.dispatchFileMany"),
  });
  const raw = paths[0] ?? "";
  const trimmed = raw.replace(/\/+$/, "");
  const slash = trimmed.lastIndexOf("/");
  const base = trimmed ? (slash >= 0 ? trimmed.slice(slash + 1) : trimmed) : raw;
  const first = raw.endsWith("/") && trimmed ? `${base}/` : base;
  return n > 1 ? `${n} ${unit} · ${first} +${n - 1}` : `${n} ${unit} · ${first}`;
}

function resolveDispatchTitle(dispatch: Dispatch) {
  const raw = dispatch.task_title || "";
  const parsed = parsePriorityPrefix(raw);
  if (parsed.priority === "P0") return { isP0: true, title: parsed.cleanTitle };
  return { isP0: dispatch.priority === 0, title: raw };
}

function formatRunDuration(
  startedAt?: string | null,
  endedAt?: string | null,
): string {
  if (!startedAt || !endedAt) return "";
  const sec = Math.floor((Date.parse(endedAt) - Date.parse(startedAt)) / 1000);
  if (!Number.isFinite(sec) || sec < 0) return "";
  if (sec < 60) return `${sec}с`;
  const mins = Math.floor(sec / 60);
  if (mins < 60) return sec % 60 ? `${mins}м ${sec % 60}с` : `${mins}м`;
  return mins % 60
    ? `${Math.floor(mins / 60)}ч ${mins % 60}м`
    : `${Math.floor(mins / 60)}ч`;
}

function buildDispatchMetaSummary(dispatch: Dispatch) {
  const visible = [
    dispatch.profile_id,
    dispatch.work_run_id
      ? `#${dispatch.work_run_id}`
      : dispatch.pid
        ? `PID ${dispatch.pid}`
        : "",
  ].filter(Boolean);
  const tooltip = [
    dispatch.profile_id,
    dispatch.work_run_id ? `run #${dispatch.work_run_id}` : "",
    dispatch.pid ? `PID ${dispatch.pid}` : "",
    dispatch.provider_session_id
      ? t("coordinator.dispatchSessionId", { id: dispatch.provider_session_id })
      : "",
  ].filter(Boolean);
  return { label: visible.join(" · "), title: tooltip.join(" · ") };
}

export interface DispatchCardRowProps {
  dispatch: Dispatch;
  selected: boolean;
  runners: DetectedRunner[];
  fallbackProfile: string;
  busyAction: string | null;
  enabled: boolean;
  nowMs: number;
  initialPathsOpen?: boolean;
  onSelect: () => void;
  onOpenTask?: (code: string) => void;
  onApproveOne: (profileId: string) => void;
  onSkipOne: () => void;
  onResumeOne?: () => void;
  onStopOne: () => void;
  onRetryOne: () => void;
}

function PendingConfirmControls(props: {
  row: DispatchCardRowProps;
  chosenProfile: string;
  disabled: boolean;
  onChangeProfile: (next: string) => void;
}) {
  const { row, chosenProfile, disabled, onChangeProfile } = props;
  return (
    <>
      <span className="relative inline-flex items-center">
        <select
          aria-label={t("coordinator.dispatchProfileAria", { task: row.dispatch.task_key })}
          value={chosenProfile}
          onChange={(e) => onChangeProfile(e.target.value)}
          disabled={disabled}
          className="h-6 appearance-none rounded-lg border border-border-subtle bg-surface pl-2 pr-6 font-mono text-[10.5px] text-foreground outline-none hover:border-border focus:border-border-strong cursor-pointer"
        >
          {row.runners.map((r) => (
            <option key={r.id} value={r.id}>
              {r.id}
              {!r.available ? t("coordinator.dispatchRunnerMissing") : ""}
            </option>
          ))}
        </select>
        <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
      </span>
      <Button
        variant="success"
        size="xs"
        data-dispatch-approve={row.dispatch.id}
        disabled={disabled}
        onClick={() => row.onApproveOne(chosenProfile)}
        className="h-6 px-2 text-[11px]"
      >
        <Play className="size-3" />
        {t("coordinator.dispatchStart")}
      </Button>
      <Button
        variant="ghost"
        size="xs"
        data-dispatch-skip={row.dispatch.id}
        disabled={disabled}
        onClick={row.onSkipOne}
        className="h-6 px-1.5 text-[11px]"
      >
        <SkipForward className="size-3" />
        {t("coordinator.dispatchSkip")}
      </Button>
    </>
  );
}

function DispatchCardActions(props: {
  row: DispatchCardRowProps;
  chosenProfile: string;
  isActive: boolean;
  canResume: boolean;
  canRetry: boolean;
  canStop: boolean;
  onChangeProfile: (next: string) => void;
}) {
  const { row, chosenProfile, isActive, canResume, canRetry, canStop } = props;
  const { dispatch } = row;
  const disabled = !row.enabled || Boolean(row.busyAction);
  const isPending = dispatch.status === "pending_confirm";
  const hasResume = Boolean(canResume && row.onResumeOne);
  const showLog =
    !isPending &&
    (isActive ||
      (!hasResume &&
        !canRetry &&
        Boolean(dispatch.log_path || dispatch.work_run_id)));
  const durationText =
    !isPending && !isActive && !hasResume && !canRetry
      ? formatRunDuration(dispatch.started_at, dispatch.ended_at)
      : "";

  return (
    <div
      className="flex items-center gap-1 shrink-0"
      onClick={(e) => e.stopPropagation()}
    >
      {isPending && (
        <PendingConfirmControls
          row={row}
          chosenProfile={chosenProfile}
          disabled={disabled}
          onChangeProfile={props.onChangeProfile}
        />
      )}
      {durationText && (
        <span className="font-mono text-[10.5px] text-muted-foreground">
          {durationText}
        </span>
      )}
      {hasResume && row.onResumeOne && (
        <Button
          variant="primary"
          size="xs"
          data-dispatch-resume={dispatch.id}
          disabled={disabled}
          onClick={row.onResumeOne}
          className="h-6 px-2 text-[11px]"
        >
          <PlayCircle className="size-3" />
          {t("coordinator.dispatchResume")}
        </Button>
      )}
      {showLog && (
        <Button
          variant="outline"
          size="xs"
          data-dispatch-log={dispatch.id}
          onClick={row.onSelect}
          className="h-6 px-2 text-[11px]"
        >
          {t("coordinator.dispatchLog")}
        </Button>
      )}
      {canRetry && (
        <Button
          variant={hasResume ? "ghost" : "outline"}
          size="xs"
          data-dispatch-retry={dispatch.id}
          title={t("common.retry")}
          aria-label={t("common.retry")}
          disabled={disabled}
          onClick={row.onRetryOne}
          className={cn("h-6 text-[11px]", hasResume ? "px-1.5" : "px-2")}
        >
          <RotateCcw className="size-3" />
          {hasResume ? <span className="sr-only">{t("common.retry")}</span> : t("common.retry")}
        </Button>
      )}
      {canStop && (
        <Button
          variant="destructive-outline"
          size="xs"
          data-dispatch-stop={dispatch.id}
          title={t("coordinator.dispatchStop")}
          aria-label={t("coordinator.dispatchStop")}
          disabled={disabled}
          onClick={row.onStopOne}
          className="h-6 px-1.5 text-[11px]"
        >
          <Square className="size-3" />
          <span className="sr-only">{t("coordinator.dispatchStop")}</span>
        </Button>
      )}
    </div>
  );
}

function DispatchCardMeta({
  dispatch,
  idleText,
  onOpenTask,
}: {
  dispatch: Dispatch;
  idleText: string;
  onOpenTask?: (code: string) => void;
}) {
  const statusMeta = getDispatchStatusMeta(dispatch.status);
  const metaSummary = buildDispatchMetaSummary(dispatch);
  return (
    <div className="flex flex-wrap items-center gap-1.5 min-w-0">
      <Status
        variant={statusMeta.variant}
        ping={statusMeta.ping}
        className="px-1.5 py-0 text-[10.5px]"
      >
        {statusMeta.label}
      </Status>
      {dispatch.status === "stalled" && idleText && (
        <Badge
          variant="warning"
          mono
          data-dispatch-idle={dispatch.id}
          className="px-1.5 py-0 text-[10px]"
        >
          <Clock className="size-2.5" />
          {t("coordinator.dispatchIdle", { idle: idleText })}
        </Badge>
      )}
      {onOpenTask ? (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onOpenTask(dispatch.task_key);
          }}
          className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer"
        >
          {dispatch.task_key}
        </button>
      ) : (
        <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">
          {dispatch.task_key}
        </span>
      )}
      <Badge variant="neutral" mono className="px-1.5 py-0 text-[10px]">
        {dispatch.part_key}
      </Badge>
      {(metaSummary.label || metaSummary.title) && (
        <span
          data-dispatch-meta={dispatch.id}
          data-dispatch-session={dispatch.provider_session_id || undefined}
          title={metaSummary.title || undefined}
          className="truncate font-mono text-[10.5px] text-muted-foreground"
        >
          {metaSummary.label || t("coordinator.dispatchSession")}
        </span>
      )}
    </div>
  );
}

function DispatchCardBranchPaths(props: {
  dispatch: Dispatch;
  paths: string[];
  pathsOpen: boolean;
  isActiveNormal: boolean;
  onTogglePaths: () => void;
}) {
  const { dispatch, paths, pathsOpen, isActiveNormal, onTogglePaths } = props;
  if (!dispatch.branch && paths.length === 0) return null;
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[10.5px] text-muted-foreground">
        {dispatch.branch && (
          <span
            title={dispatch.branch}
            className={cn(
              "inline-flex min-w-0 max-w-full items-center gap-1 font-mono",
              isActiveNormal && "text-info-fg",
            )}
          >
            <GitBranch className="size-3 shrink-0" />
            <span className="truncate">{dispatch.branch}</span>
          </span>
        )}
        {paths.length > 0 && (
          <button
            type="button"
            data-dispatch-paths-toggle={dispatch.id}
            aria-expanded={pathsOpen}
            title={paths.join("\n")}
            onClick={(e) => {
              e.stopPropagation();
              onTogglePaths();
            }}
            className="inline-flex max-w-full items-center gap-1 rounded-md border border-border bg-surface px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-foreground-secondary hover:bg-surface-hover hover:text-foreground cursor-pointer transition-colors"
          >
            <span className="truncate">{formatPathsChipLabel(paths)}</span>
            <ChevronDown
              className={cn(
                "size-3 shrink-0 transition-transform",
                pathsOpen && "rotate-180",
              )}
            />
          </button>
        )}
      </div>
      {pathsOpen && paths.length > 0 && (
        <div
          data-dispatch-paths-list={dispatch.id}
          onClick={(e) => e.stopPropagation()}
          className="flex flex-wrap items-center gap-1 pt-0.5"
        >
          {paths.map((p) => (
            <code
              key={p}
              className="rounded border border-border-subtle bg-surface-subtle/75 px-1.5 py-0.5 font-mono text-[10px] text-foreground-secondary [overflow-wrap:anywhere]"
            >
              {p}
            </code>
          ))}
        </div>
      )}
    </>
  );
}

export function DispatchCardRow(props: DispatchCardRowProps) {
  const { dispatch, selected, runners, fallbackProfile, nowMs } = props;
  const [chosenProfile, setChosenProfile] = React.useState(() =>
    resolveDefaultProfileId(runners, dispatch.profile_id || fallbackProfile),
  );
  const [pathsOpen, setPathsOpen] = React.useState(
    Boolean(props.initialPathsOpen),
  );
  const statusMeta = getDispatchStatusMeta(dispatch.status);
  const isStalled = dispatch.status === "stalled";
  const idleText = isStalled
    ? formatIdleDuration(
        dispatch.last_activity_at || dispatch.started_at,
        nowMs,
      )
    : "";
  const paths = Array.isArray(dispatch.paths) ? dispatch.paths : [];
  const { isP0, title } = resolveDispatchTitle(dispatch);

  return (
    <Card
      data-coordinator-dispatch={dispatch.id}
      data-dispatch-status={dispatch.status}
      onClick={props.onSelect}
      className={cn(
        "px-2.5 py-2 text-[12px] cursor-pointer space-y-1.5",
        isStalled
          ? "border-warning-border bg-warning-bg/30"
          : selected
            ? "border-border-strong bg-surface-subtle/55"
            : statusMeta.isActive
              ? "border-info-border/75 hover:border-info-border"
              : "hover:border-border-strong/70",
      )}
    >
      <div
        className={cn(
          "flex items-center justify-between gap-2",
          dispatch.status === "pending_confirm" && "flex-wrap",
        )}
      >
        <DispatchCardMeta
          dispatch={dispatch}
          idleText={idleText}
          onOpenTask={props.onOpenTask}
        />
        <DispatchCardActions
          row={props}
          chosenProfile={chosenProfile}
          isActive={statusMeta.isActive}
          canResume={canResumeDispatch(dispatch)}
          canRetry={statusMeta.canRetry}
          canStop={statusMeta.canStop}
          onChangeProfile={setChosenProfile}
        />
      </div>

      <div
        className="flex items-center gap-1.5 min-w-0 text-[12px] font-medium text-foreground"
        title={dispatch.task_title}
      >
        {isP0 && (
          <span
            data-dispatch-priority="P0"
            className="shrink-0 rounded border border-danger-border/80 bg-danger-bg/70 px-1 py-0 font-mono text-[9.5px] font-bold leading-[15px] text-danger-fg"
          >
            P0
          </span>
        )}
        <span className="truncate">{title}</span>
      </div>

      <DispatchCardBranchPaths
        dispatch={dispatch}
        paths={paths}
        pathsOpen={pathsOpen}
        isActiveNormal={statusMeta.isActive && !isStalled}
        onTogglePaths={() => setPathsOpen((v) => !v)}
      />

      {dispatch.error_message && (
        <div
          data-dispatch-error={dispatch.id}
          title={dispatch.error_message}
          className="rounded-md border border-danger-border/70 bg-danger-bg/50 px-2 py-1 text-[11px] text-danger-fg truncate"
        >
          {dispatch.error_message}
        </div>
      )}
    </Card>
  );
}

export function ResumeInterruptedBar({
  dispatches,
  enabled,
  busyAction,
  onResumeAll,
}: {
  dispatches: Dispatch[];
  enabled: boolean;
  busyAction: string | null;
  onResumeAll?: (dispatches: Dispatch[]) => Promise<unknown> | void;
}) {
  const resumable = React.useMemo(
    () => getResumableDispatches(dispatches),
    [dispatches],
  );
  if (resumable.length === 0 || !onResumeAll) return null;

  return (
    <Card
      data-coordinator-resume-bar="true"
      className="flex flex-wrap items-center justify-between gap-2 border-info-border/70 bg-info-bg/25 px-3 py-2 text-[11.5px]"
    >
      <div className="min-w-0 text-foreground-secondary">
        {t("coordinator.dispatchResumableCount")}{" "}
        <span className="font-mono font-semibold text-foreground">
          {resumable.length}
        </span>
      </div>
      <Button
        variant="primary"
        size="xs"
        data-dispatch-resume-all="true"
        disabled={!enabled || Boolean(busyAction)}
        onClick={() => void onResumeAll(resumable)}
      >
        <PlayCircle className="size-3" />
        {busyAction === "resume-all"
          ? t("coordinator.dispatchResuming")
          : t("coordinator.dispatchResumeAll", { count: resumable.length })}
      </Button>
    </Card>
  );
}

export function WaitingTasksSection({
  waiting,
  onOpenTask,
}: {
  waiting: Waiting[];
  onOpenTask?: (code: string) => void;
}) {
  const [open, setOpen] = React.useState(false);
  if (waiting.length === 0) return null;

  return (
    <Card className="overflow-hidden bg-surface-subtle/35">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-[11.5px] font-medium text-foreground-secondary hover:text-foreground cursor-pointer"
      >
        <span>{t("coordinator.dispatchWaitingHeader", { count: waiting.length })}</span>
        <ChevronDown
          className={cn("size-3.5 transition-transform", open && "rotate-180")}
        />
      </button>
      <SmoothCollapse open={open}>
        <div className="space-y-1 border-t border-border-subtle px-3 py-2">
          {waiting.map((w, idx) => (
            <div
              key={`${w.task}-${w.part}-${idx}`}
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border-subtle/80 bg-surface px-2.5 py-1.5 text-[11.5px]"
            >
              <div className="flex items-center gap-1.5 min-w-0">
                {onOpenTask ? (
                  <button
                    type="button"
                    onClick={() => onOpenTask(w.task)}
                    className="font-mono font-semibold text-foreground hover:underline cursor-pointer"
                  >
                    {w.task}
                  </button>
                ) : (
                  <span className="font-mono font-semibold text-foreground">
                    {w.task}
                  </span>
                )}
                {w.part && (
                  <Badge variant="neutral" mono>
                    {w.part}
                  </Badge>
                )}
              </div>
              <span className="text-[11px] text-muted-foreground">
                {w.reason}
              </span>
            </div>
          ))}
        </div>
      </SmoothCollapse>
    </Card>
  );
}
