import * as React from "react";
import {
  ArrowDownToLine,
  Check,
  Copy,
  GitBranch,
  Info,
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
  error: "border-l-2 border-danger-fg/80 bg-danger-bg/30 text-danger-fg pl-2",
  warn: "border-l-2 border-warning-fg/70 bg-warning-bg/25 text-warning-fg pl-2",
  info: "text-info-fg",
  muted: "text-muted-foreground/80",
  default: "text-foreground-secondary",
};

type LogStepPhase = "read" | "edit" | "command" | "test" | "error" | "answer" | "result" | "thought" | "step";

const READ_TOOL_RE =
  /\b(read_file|view_file|view_file_outline|view_code_item|grep_search|find_by_name|list_dir|search_web|read|grep|glob|ls|cat|find)\b/i;
const EDIT_TOOL_RE =
  /\b(edit_file|write_file|write_to_file|replace_file_content|multi_replace_file_content|apply_patch|notebook_edit|edit|write|patch)\b/i;
const CMD_TOOL_RE =
  /\b(run_command|command_execution|bash|shell|exec|terminal)\b/i;
const TEST_CMD_RE =
  /\b(bun\s+test|go\s+test|pytest|vitest|jest|cargo\s+test|npm\s+test|pnpm\s+test|typecheck)\b/i;
const TELEMETRY_PART_RE =
  /^(готово|выполняется|завершено|exit=\d+|\d+(?:\.\d+)?с|\d+↑\/\d+↓|ходов:\s*\d+|мысль\s+\d+)$/i;

const PHASE_BADGE_CLASS: Record<LogStepPhase, string> = {
  read: "border-border bg-surface-subtle/90 text-foreground-secondary",
  edit: "border-warning-border/80 bg-warning-bg/35 text-warning-fg",
  command: "border-info-border/80 bg-info-bg/30 text-info-fg",
  test: "border-info-border/85 bg-info-bg/40 text-info-fg",
  error: "border-danger-border bg-danger-bg text-danger-fg",
  answer: "border-border bg-surface text-foreground",
  result: "border-success-border/80 bg-success-bg/30 text-success-fg",
  thought: "border-border-subtle bg-surface-subtle/50 text-muted-foreground",
  step: "border-border-subtle bg-surface-subtle/75 text-foreground-secondary",
};

function classifyLogStepPhase(entry: ReadableStreamLogEntry): {
  phase: LogStepPhase;
  label: string;
} {
  const rawBadge = (entry.badge || "").trim();
  const badgeLower = rawBadge.toLowerCase();
  const summary = entry.summary || "";
  const detail = entry.detail || "";

  if (entry.tone === "error" || badgeLower === "ошибка") {
    return { phase: "error", label: rawBadge || "Ошибка" };
  }
  if (badgeLower === "файл" || EDIT_TOOL_RE.test(summary)) {
    return { phase: "edit", label: "Правка" };
  }
  if (badgeLower === "команда" || CMD_TOOL_RE.test(summary)) {
    const isTest = TEST_CMD_RE.test(`${summary} ${detail}`);
    return { phase: isTest ? "test" : "command", label: isTest ? "Тест" : "Команда" };
  }
  if (READ_TOOL_RE.test(summary)) {
    return { phase: "read", label: "Чтение" };
  }
  if (badgeLower === "итог") {
    return { phase: "result", label: "Итог" };
  }
  if (badgeLower === "ответ") {
    return { phase: "answer", label: "Ответ" };
  }
  if (badgeLower === "мысль" || badgeLower === "старт" || badgeLower === "результат") {
    return { phase: "thought", label: rawBadge };
  }
  return { phase: "step", label: rawBadge || "Шаг" };
}

function splitReadableDetail(detail?: string): { args: string[]; meta: string[] } {
  if (!detail) return { args: [], meta: [] };
  const args: string[] = [];
  const meta: string[] = [];
  for (const part of detail.split(" · ").map((s) => s.trim()).filter(Boolean)) {
    if (TELEMETRY_PART_RE.test(part)) meta.push(part);
    else args.push(part);
  }
  return { args, meta };
}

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
  hasLines: boolean; hasMeta: boolean; metaOpen: boolean; copied: boolean; autoScroll: boolean; viewMode: LogViewMode;
  loading: boolean; isBusy: boolean; onChangeViewMode: (mode: LogViewMode) => void;
  onCopyLogs: () => void; onToggleAutoScroll: () => void; onToggleMeta: () => void; onReload: () => void;
  onResumeDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
}) {
  const {
    dispatch, canResume, canRetry, canStop, hasLines, hasMeta, metaOpen, copied, autoScroll, viewMode, loading, isBusy,
    onChangeViewMode, onCopyLogs, onToggleAutoScroll, onToggleMeta, onReload, onResumeDispatch, onStopDispatch, onRetryDispatch,
  } = props;
  return (
    <div className="flex shrink-0 flex-nowrap items-center gap-1">
      <SegmentedTrack role="radiogroup" aria-label="Формат логов" className="shrink-0">
        <SegmentedItem active={viewMode === "readable"} role="radio" aria-checked={viewMode === "readable"} data-log-view-mode="readable" onClick={() => onChangeViewMode("readable")} className="px-1.5 text-[10.5px]">
          Читаемый
        </SegmentedItem>
        <SegmentedItem active={viewMode === "raw"} role="radio" aria-checked={viewMode === "raw"} data-log-view-mode="raw" onClick={() => onChangeViewMode("raw")} className="px-1.5 text-[10.5px]">
          Raw JSON
        </SegmentedItem>
      </SegmentedTrack>
      {canResume && onResumeDispatch && (
        <Button variant="primary" size="xs" data-log-resume={dispatch.id} disabled={isBusy} onClick={() => void onResumeDispatch(dispatch.id, dispatch.profile_id)} className="h-6 shrink-0 whitespace-nowrap px-1.5 text-[10.5px]">
          <PlayCircle className="size-3" />Продолжить
        </Button>
      )}
      {canRetry && onRetryDispatch && (
        <Button variant="outline" size="xs" data-log-retry={dispatch.id} disabled={isBusy} onClick={() => void onRetryDispatch(dispatch.id, dispatch.profile_id)} className="h-6 shrink-0 whitespace-nowrap px-1.5 text-[10.5px]">
          <RotateCcw className="size-3" />Повторить
        </Button>
      )}
      {canStop && onStopDispatch && (
        <Button variant="destructive-outline" size="xs" data-log-stop={dispatch.id} disabled={isBusy} onClick={() => void onStopDispatch(dispatch.id)} className="h-6 shrink-0 whitespace-nowrap px-1.5 text-[10.5px]">
          <Square className="size-3" />Стоп
        </Button>
      )}
      {hasMeta && (
        <Button
          type="button"
          variant={metaOpen ? "secondary" : "ghost"}
          size="icon-sm"
          data-log-meta-toggle="true"
          aria-expanded={metaOpen}
          aria-label="Детали запуска"
          title="Детали запуска (ветка, worktree, PID)"
          onClick={onToggleMeta}
          className="size-6 shrink-0"
        >
          <Info className="size-3" />
        </Button>
      )}
      <Button variant="ghost" size="icon-sm" data-log-copy="true" aria-label={copied ? "Скопировано" : "Копировать логи"} disabled={!hasLines} onClick={onCopyLogs} className="size-6 shrink-0" title={copied ? "Скопировано" : "Копировать логи"}>
        {copied ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
      </Button>
      <Button variant={autoScroll ? "secondary" : "ghost"} size="icon-sm" data-log-autoscroll={autoScroll ? "true" : "false"} aria-label="Автопрокрутка" onClick={onToggleAutoScroll} className="size-6 shrink-0" title="Автопрокрутка">
        <ArrowDownToLine className="size-3" />
      </Button>
      <Button variant="ghost" size="icon-sm" aria-label="Обновить логи" disabled={loading} onClick={onReload} className="size-6 shrink-0" title="Обновить логи">
        <RefreshCw className={cn("size-3", loading && "animate-spin")} />
      </Button>
    </div>
  );
}

function LogViewerToolbar(props: {
  dispatch: Dispatch; status?: string; logPath?: string; hasLines: boolean; copied: boolean;
  autoScroll: boolean; viewMode: LogViewMode; loading: boolean; isBusy: boolean; isRemote?: boolean;
  initialMetaOpen?: boolean;
  onOpenTask?: (taskCode: string) => void; onChangeViewMode: (mode: LogViewMode) => void;
  onCopyLogs: () => void; onToggleAutoScroll: () => void; onReload: () => void;
  onResumeDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
}) {
  const { dispatch, status, logPath, onOpenTask, isRemote = false, initialMetaOpen = false } = props;
  const [metaOpen, setMetaOpen] = React.useState(initialMetaOpen);
  const statusMeta = getDispatchStatusMeta(status || dispatch.status);
  const hasMeta = Boolean(dispatch.branch || dispatch.worktree_path || logPath || dispatch.work_run_id || dispatch.pid);

  React.useEffect(() => {
    setMetaOpen(initialMetaOpen);
  }, [dispatch.id, initialMetaOpen]);

  return (
    <div data-log-toolbar="true" className="sticky top-0 z-10 shrink-0 border-b border-border-subtle bg-surface px-2.5 py-1.5">
      <div data-log-toolbar-row="true" className="flex min-w-0 flex-nowrap items-center justify-between gap-1.5">
        <div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
          <Terminal className="size-3.5 shrink-0 text-muted-foreground" />
          {onOpenTask ? (
            <button
              type="button"
              data-log-open-task={dispatch.task_key}
              onClick={() => onOpenTask(dispatch.task_key)}
              className="shrink-0 whitespace-nowrap font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer"
            >
              {dispatch.task_key}
            </button>
          ) : (
            <span className="shrink-0 whitespace-nowrap font-mono text-[11.5px] font-semibold text-foreground">
              {dispatch.task_key}
            </span>
          )}
          <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">{dispatch.part_key}</span>
          {dispatch.profile_id && (
            <span className="hidden min-w-0 truncate font-mono text-[10.5px] text-muted-foreground sm:inline">· {dispatch.profile_id}</span>
          )}
          <span className="hidden shrink-0 font-mono text-[10px] text-muted-foreground/75 md:inline">#{dispatch.id}</span>
          <Status variant={statusMeta.variant} ping={statusMeta.ping} className="shrink-0 whitespace-nowrap">{statusMeta.label}</Status>
        </div>
        <LogViewerActionButtons
          {...props}
          hasMeta={hasMeta}
          metaOpen={metaOpen}
          onToggleMeta={() => setMetaOpen((v) => !v)}
          canResume={canResumeDispatch(dispatch)}
          canRetry={statusMeta.canRetry}
          canStop={statusMeta.canStop}
        />
      </div>

      {hasMeta && (
        <div
          data-log-meta-panel="true"
          data-log-meta-open={metaOpen ? "true" : "false"}
          hidden={!metaOpen}
          className={cn(
            metaOpen
              ? "mt-1.5 flex flex-wrap items-center gap-1.5 border-t border-border-subtle/60 pt-1.5 text-[10.5px] text-muted-foreground"
              : "hidden",
          )}
        >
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

function LogLineRow({
  line,
  viewMode,
}: {
  line: ParsedLogLine;
  viewMode: LogViewMode;
}) {
  const readable = viewMode === "readable" ? parseStreamJsonLogEntry(line.text) : null;
  const tone = readable ? readable.tone : line.tone;
  const stepMeta = readable ? classifyLogStepPhase(readable) : null;
  const splitDetail = readable ? splitReadableDetail(readable.detail) : null;

  return (
    <div
      data-log-tone={tone}
      data-log-stream-json={readable ? "true" : undefined}
      data-log-phase={stepMeta?.phase}
      className={cn(
        "flex items-start gap-2.5 rounded px-1.5 py-1 whitespace-pre-wrap [overflow-wrap:anywhere]",
        readable
          ? tone === "error"
            ? "border-l-2 border-danger-fg/80 bg-danger-bg/30 pl-2"
            : tone === "warn"
              ? "border-l-2 border-warning-fg/70 bg-warning-bg/25 pl-2"
              : "hover:bg-surface-subtle/40"
          : LOG_TONE_CLASS[tone],
      )}
    >
      <span className="w-7 shrink-0 select-none pt-0.5 text-right font-mono text-[10px] tabular-nums text-muted-foreground/55">
        {line.index}
      </span>
      {readable && stepMeta ? (
        <div className="flex min-w-0 flex-1 items-start gap-2 font-sans">
          <Badge
            variant={tone === "error" ? "danger" : "neutral"}
            mono
            className={cn(
              "mt-0.5 h-4.5 min-w-[66px] shrink-0 justify-center px-1.5 py-0 text-[9.5px] font-medium",
              PHASE_BADGE_CLASS[stepMeta.phase],
            )}
          >
            {stepMeta.label}
          </Badge>
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-baseline justify-between gap-x-2 gap-y-0.5">
              <span
                className={cn(
                  "min-w-0 text-[12px] leading-[1.45] [overflow-wrap:anywhere]",
                  tone === "error"
                    ? "font-semibold text-danger-fg"
                    : stepMeta.phase === "thought"
                      ? "text-muted-foreground"
                      : "font-medium text-foreground",
                )}
              >
                {readable.summary}
              </span>
              {splitDetail && splitDetail.meta.length > 0 && (
                <span className="shrink-0 font-mono text-[10.5px] tabular-nums text-muted-foreground/80">
                  {splitDetail.meta.join(" · ")}
                </span>
              )}
            </div>
            {splitDetail && splitDetail.args.length > 0 && (
              <div
                data-log-step-args="true"
                className="rounded bg-surface-subtle/60 px-2 py-0.5 font-mono text-[11px] leading-[1.45] text-foreground-secondary [overflow-wrap:anywhere]"
              >
                {splitDetail.args.join(" · ")}
              </div>
            )}
          </div>
        </div>
      ) : (
        <span className="min-w-0 flex-1">{line.text}</span>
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
      className="min-h-[260px] flex-1 overflow-auto bg-canvas/70 px-3 py-2.5 font-mono text-[11.5px] leading-[1.6] space-y-0.5"
    >
      {parsedLines.length === 0 ? (
        <div className="flex h-full min-h-[200px] items-center justify-center text-center text-[12px] text-muted-foreground">
          {loading
            ? "Загрузка лога…"
            : "Логи пока пусты — новые строки появятся автоматически по SSE."}
        </div>
      ) : (
        parsedLines.map((line) => (
          <LogLineRow key={line.index} line={line} viewMode={viewMode} />
        ))
      )}
    </div>
  );
}

export function CoordinatorLogViewerView({
  dispatch, logData, loading, error, busyAction, initialViewMode = "readable", initialMetaOpen = false, className, isRemote,
  onReload, onOpenTask, onResumeDispatch, onStopDispatch, onRetryDispatch,
}: {
  dispatch: Dispatch | null; logData: LogsResponse | null; loading: boolean; error: string | null;
  busyAction?: string | null; initialViewMode?: LogViewMode; initialMetaOpen?: boolean; className?: string; isRemote?: boolean; onReload: () => void;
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
        initialMetaOpen={initialMetaOpen}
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
