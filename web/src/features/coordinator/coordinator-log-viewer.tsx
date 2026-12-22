import * as React from "react";
import {
  ArrowDownToLine,
  Check,
  Copy,
  GitBranch,
  PlayCircle,
  RefreshCw,
  RotateCcw,
  Square,
  Terminal,
} from "lucide-react";
import { toast } from "sonner";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { CopyChip } from "@/components/ui/copy-chip";
import { EmptyState } from "@/components/ui/empty-state";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { useClipboard } from "@/components/ui/use-clipboard";
import { cn } from "@/lib/cn";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { parseStreamJsonLogEntry, type ReadableStreamLogEntry } from "./coordinator-log-parser";
import {
  canResumeDispatch,
  getDispatchStatusMeta,
  parseCoordinatorLogLines,
  type Dispatch,
  type LogLineTone,
  type LogsResponse,
  type ParsedLogLine,
} from "./types";
import { useCoordinatorDispatchLogs } from "./use-coordinator";

export { parseStreamJsonLogEntry, type ReadableStreamLogEntry };
export type LogViewMode = "readable" | "raw";

const LOG_TONE_CLASS: Record<LogLineTone, string> = {
  error: "text-danger-fg bg-danger-bg/30",
  warn: "text-warning-fg bg-warning-bg/25",
  info: "text-info-fg",
  muted: "text-muted-foreground/75",
  default: "text-foreground-secondary",
};

export interface CoordinatorLogViewerProps {
  dispatch: Dispatch | null;
  enabled: boolean;
  initialLogs?: LogsResponse | null;
  busyAction?: string | null;
  className?: string;
  onOpenTask?: (taskCode: string) => void;
  onResumeDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
}

function LogViewerActionButtons(props: {
  dispatch: Dispatch; canResume: boolean; canRetry: boolean; canStop: boolean;
  hasLines: boolean; copied: boolean; autoScroll: boolean; viewMode: LogViewMode;
  loading: boolean; isBusy: boolean; onChangeViewMode: (mode: LogViewMode) => void;
  onCopyLogs: () => void; onToggleAutoScroll: () => void; onReload: () => void;
  onResumeDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
}) {
  const {
    dispatch, canResume, canRetry, canStop, hasLines, copied, autoScroll, viewMode, loading, isBusy,
    onChangeViewMode, onCopyLogs, onToggleAutoScroll, onReload, onResumeDispatch, onStopDispatch, onRetryDispatch,
  } = props;
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-1">
      <SegmentedTrack role="radiogroup" aria-label="Формат логов">
        <SegmentedItem active={viewMode === "readable"} role="radio" aria-checked={viewMode === "readable"} data-log-view-mode="readable" onClick={() => onChangeViewMode("readable")} className="px-2">
          Читаемый
        </SegmentedItem>
        <SegmentedItem active={viewMode === "raw"} role="radio" aria-checked={viewMode === "raw"} data-log-view-mode="raw" onClick={() => onChangeViewMode("raw")} className="px-2">
          Raw JSON
        </SegmentedItem>
      </SegmentedTrack>
      {canResume && onResumeDispatch && (
        <Button variant="primary" size="xs" data-log-resume={dispatch.id} disabled={isBusy} onClick={() => void onResumeDispatch(dispatch.id, dispatch.profile_id)} className="h-6 px-2 text-[10.5px]">
          <PlayCircle className="size-3" />Продолжить
        </Button>
      )}
      {canRetry && onRetryDispatch && (
        <Button variant="outline" size="xs" data-log-retry={dispatch.id} disabled={isBusy} onClick={() => void onRetryDispatch(dispatch.id, dispatch.profile_id)} className="h-6 px-2 text-[10.5px]">
          <RotateCcw className="size-3" />Повторить
        </Button>
      )}
      {canStop && onStopDispatch && (
        <Button variant="destructive-outline" size="xs" data-log-stop={dispatch.id} disabled={isBusy} onClick={() => void onStopDispatch(dispatch.id)} className="h-6 px-2 text-[10.5px]">
          <Square className="size-3" />Стоп
        </Button>
      )}
      <Button variant="ghost" size="xs" data-log-copy="true" disabled={!hasLines} onClick={onCopyLogs} className="h-6 px-1.5 text-[10.5px]" title="Копировать логи">
        {copied ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
        <span className="hidden sm:inline">{copied ? "Скопировано" : "Копировать"}</span>
      </Button>
      <Button variant={autoScroll ? "secondary" : "ghost"} size="xs" data-log-autoscroll={autoScroll ? "true" : "false"} onClick={onToggleAutoScroll} className="h-6 px-1.5 text-[10.5px]" title="Автопрокрутка">
        <ArrowDownToLine className="size-3" />
        <span className="hidden xl:inline">Автопрокрутка</span>
      </Button>
      <Button variant="ghost" size="icon-sm" aria-label="Обновить логи" disabled={loading} onClick={onReload} className="size-6">
        <RefreshCw className={cn("size-3", loading && "animate-spin")} />
      </Button>
    </div>
  );
}

function LogViewerToolbar(props: {
  dispatch: Dispatch; status?: string; logPath?: string; hasLines: boolean; copied: boolean;
  autoScroll: boolean; viewMode: LogViewMode; loading: boolean; isBusy: boolean; isRemote?: boolean;
  onOpenTask?: (taskCode: string) => void; onChangeViewMode: (mode: LogViewMode) => void;
  onCopyLogs: () => void; onToggleAutoScroll: () => void; onReload: () => void;
  onResumeDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
}) {
  const { dispatch, status, logPath, onOpenTask, isRemote = false } = props;
  const statusMeta = getDispatchStatusMeta(status || dispatch.status);
  const hasMeta = Boolean(dispatch.branch || dispatch.worktree_path || logPath || dispatch.work_run_id || dispatch.pid);

  return (
    <div className="sticky top-0 z-10 shrink-0 space-y-1.5 border-b border-border-subtle bg-surface px-3.5 py-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5 min-w-0">
          <Terminal className="size-3.5 text-muted-foreground shrink-0" />
          {onOpenTask ? (
            <button
              type="button"
              data-log-open-task={dispatch.task_key}
              onClick={() => onOpenTask(dispatch.task_key)}
              className="font-mono text-[12px] font-semibold text-foreground hover:underline cursor-pointer"
            >
              {dispatch.task_key}
            </button>
          ) : (
            <span className="font-mono text-[12px] font-semibold text-foreground">
              {dispatch.task_key}
            </span>
          )}
          <span className="font-mono text-[11px] text-muted-foreground">{dispatch.part_key}</span>
          {dispatch.profile_id && (
            <span className="font-mono text-[10.5px] text-muted-foreground">· {dispatch.profile_id}</span>
          )}
          <span className="font-mono text-[10.5px] text-muted-foreground/75">#{dispatch.id}</span>
          <Status variant={statusMeta.variant} ping={statusMeta.ping}>{statusMeta.label}</Status>
        </div>
        <LogViewerActionButtons
          {...props}
          canResume={canResumeDispatch(dispatch)}
          canRetry={statusMeta.canRetry}
          canStop={statusMeta.canStop}
        />
      </div>

      {hasMeta && (
        <div className="flex flex-wrap items-center gap-1.5 text-[10.5px] text-muted-foreground">
          {dispatch.branch && (
            <span className="inline-flex items-center gap-1">
              <GitBranch className="size-3 shrink-0 text-muted-foreground/80" />
              <CopyChip value={dispatch.branch} display={dispatch.branch} />
            </span>
          )}
          {dispatch.worktree_path &&
            (isRemote ? (
              <span
                data-server-path-readonly="worktree"
                title="Серверный путь (только чтение)"
                className="inline-flex items-center rounded border border-border-subtle bg-surface-subtle/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground select-none"
              >
                Worktree (сервер)
              </span>
            ) : (
              <CopyChip value={dispatch.worktree_path} display="Worktree" />
            ))}
          {logPath &&
            (isRemote ? (
              <span
                data-server-path-readonly="log"
                title="Серверный путь лога (только чтение)"
                className="inline-flex items-center rounded border border-border-subtle bg-surface-subtle/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground select-none"
              >
                Лог (сервер)
              </span>
            ) : (
              <CopyChip value={logPath} display="Лог" />
            ))}
          {dispatch.work_run_id ? (
            <span className="font-mono text-[10px] text-muted-foreground">run #{dispatch.work_run_id}</span>
          ) : null}
          {dispatch.pid ? (
            <span className="font-mono text-[10px] text-muted-foreground">PID {dispatch.pid}</span>
          ) : null}
        </div>
      )}
    </div>
  );
}

function LogLinesViewport({
  scrollRef,
  parsedLines,
  viewMode,
  loading,
}: {
  scrollRef: React.RefObject<HTMLDivElement | null>;
  parsedLines: ParsedLogLine[];
  viewMode: LogViewMode;
  loading: boolean;
}) {
  const scrollFadeRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 20 }, scrollRef);
  return (
    <div
      ref={scrollFadeRef}
      data-coordinator-log-lines="true"
      data-log-active-mode={viewMode}
      className="min-h-[260px] flex-1 overflow-auto bg-canvas/70 px-3 py-2.5 font-mono text-[11.5px] leading-[1.6]"
    >
      {parsedLines.length === 0 ? (
        <div className="flex h-full min-h-[200px] items-center justify-center text-center text-[12px] text-muted-foreground">
          {loading
            ? "Загрузка лога…"
            : "Логи пока пусты — новые строки появятся автоматически по SSE."}
        </div>
      ) : (
        parsedLines.map((line) => {
          const readable = viewMode === "readable" ? parseStreamJsonLogEntry(line.text) : null;
          const tone = readable ? readable.tone : line.tone;
          return (
            <div
              key={line.index}
              data-log-tone={tone}
              data-log-stream-json={readable ? "true" : undefined}
              className={cn(
                "flex items-start gap-3 rounded px-1.5 py-0.5 whitespace-pre-wrap [overflow-wrap:anywhere]",
                LOG_TONE_CLASS[tone],
              )}
            >
              <span className="w-8 shrink-0 select-none text-right text-[10px] text-muted-foreground/60">
                {line.index}
              </span>
              {readable ? (
                <span className="flex min-w-0 flex-1 flex-wrap items-baseline gap-1.5 font-sans text-[12px]">
                  {readable.badge && (
                    <Badge
                      variant={tone === "error" ? "danger" : tone === "info" ? "info" : "neutral"}
                      mono
                      className="h-4 px-1 py-0 text-[9.5px]"
                    >
                      {readable.badge}
                    </Badge>
                  )}
                  <span className="min-w-0 font-medium text-foreground [overflow-wrap:anywhere]">
                    {readable.summary}
                  </span>
                  {readable.detail && (
                    <span className="font-mono text-[11px] text-muted-foreground [overflow-wrap:anywhere]">
                      {readable.detail}
                    </span>
                  )}
                </span>
              ) : (
                <span className="min-w-0 flex-1">{line.text}</span>
              )}
            </div>
          );
        })
      )}
    </div>
  );
}

export function CoordinatorLogViewerView({
  dispatch, logData, loading, error, busyAction, initialViewMode = "readable", className, isRemote,
  onReload, onOpenTask, onResumeDispatch, onStopDispatch, onRetryDispatch,
}: {
  dispatch: Dispatch | null; logData: LogsResponse | null; loading: boolean; error: string | null;
  busyAction?: string | null; initialViewMode?: LogViewMode; className?: string; isRemote?: boolean; onReload: () => void;
  onOpenTask?: (taskCode: string) => void;
  onResumeDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
}) {
  const capabilities = useServerCapabilitiesSnapshot();
  const effectiveIsRemote =
    isRemote ?? (capabilities.mode === "remote" || !capabilities.local_workspace_tools);
  const [autoScroll, setAutoScroll] = React.useState(true);
  const [viewMode, setViewMode] = React.useState<LogViewMode>(initialViewMode);
  const scrollRef = React.useRef<HTMLDivElement | null>(null);
  const rawLines = logData?.lines ?? "";
  const { copied, copy } = useClipboard(rawLines, 1600);
  const parsedLines = React.useMemo(() => parseCoordinatorLogLines(rawLines), [rawLines]);

  React.useEffect(() => {
    if (!autoScroll || !scrollRef.current) return;
    scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
  }, [parsedLines.length, autoScroll]);

  const handleCopyLogs = React.useCallback(async () => {
    if (await copy()) toast.success("Логи запуска скопированы");
  }, [copy]);

  if (!dispatch) {
    return (
      <EmptyState
        data-coordinator-log-empty="true"
        size="lg"
        icon={<Terminal className="size-5" />}
        description="Выберите запуск в списке слева, чтобы просмотреть живые логи SSE."
        className={cn("flex min-h-[340px] flex-1 flex-col items-center justify-center rounded-xl", className)}
      />
    );
  }

  return (
    <Card
      data-coordinator-log-viewer={dispatch.id}
      className={cn(
        "flex min-h-[380px] flex-1 flex-col overflow-hidden bg-surface/95 dark:bg-canvas/95",
        className,
      )}
    >
      <LogViewerToolbar
        dispatch={dispatch}
        status={logData?.status}
        logPath={logData?.log_path || dispatch.log_path}
        hasLines={parsedLines.length > 0}
        copied={copied}
        autoScroll={autoScroll}
        viewMode={viewMode}
        loading={loading}
        isBusy={Boolean(busyAction)}
        isRemote={effectiveIsRemote}
        onOpenTask={onOpenTask}
        onChangeViewMode={setViewMode}
        onCopyLogs={handleCopyLogs}
        onToggleAutoScroll={() => setAutoScroll((v) => !v)}
        onReload={onReload}
        onResumeDispatch={onResumeDispatch}
        onStopDispatch={onStopDispatch}
        onRetryDispatch={onRetryDispatch}
      />
      {error && (
        <div role="alert" className="shrink-0 border-b border-danger-border/70 bg-danger-bg/60 px-3.5 py-1.5 text-[11px] text-danger-fg">
          {error}
        </div>
      )}
      <LogLinesViewport scrollRef={scrollRef} parsedLines={parsedLines} viewMode={viewMode} loading={loading} />
    </Card>
  );
}

export function CoordinatorLogViewer(props: CoordinatorLogViewerProps) {
  const { logData, loading, error, reload } = useCoordinatorDispatchLogs(
    props.dispatch?.id ?? null,
    props.enabled,
    props.initialLogs,
  );
  return (
    <CoordinatorLogViewerView
      dispatch={props.dispatch}
      logData={logData}
      loading={loading}
      error={error}
      busyAction={props.busyAction}
      className={props.className}
      onReload={() => void reload()}
      onOpenTask={props.onOpenTask}
      onResumeDispatch={props.onResumeDispatch}
      onStopDispatch={props.onStopDispatch}
      onRetryDispatch={props.onRetryDispatch}
    />
  );
}
