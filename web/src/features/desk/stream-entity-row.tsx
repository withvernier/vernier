import {
  CheckCircle2,
  GitBranch,
  Layers,
  MessageSquareQuote,
  Sparkles,
} from "lucide-react";
import * as React from "react";
import {
  getActionabilityScheduleBlocker,
  isActionabilityMergeBlocked,
  type TaskActionability,
} from "@/api/desk/actionability";
import {
  isMergeBlocked,
  mergeBlockedReason,
  type NextStepView,
  resolveNextStepView,
  shouldDisplayPartKey,
} from "@/api/desk/card-status";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { isProposal } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { type DecisionLevel, LEVEL_COLOR } from "@/lib/color-coding";
import { highlightMatch } from "@/lib/ergonomics";
import { t, useT } from "@/lib/i18n";
import {
  computeEntityProgress,
  entityStateMeta,
  isPlanReviewEntity,
  parsePriorityPrefix,
  type StreamEntity,
} from "@/lib/stream-items";
import type { StreamCollision } from "@/lib/vernier-insights";
import type { useStreamBatchState } from "./stream-batch-panel";
import { StreamLiveDot, StreamLivePartBadge } from "./stream-live-indicator";

export type StreamRowVariant =
  | "waiting"
  | "external"
  | "work"
  | "maintenance"
  | "recent"
  | "archive";

const LEVEL_TEXT: Record<DecisionLevel, string> = {
  L1: "text-l1-fg",
  L2: "text-l2-fg",
  L3: "text-l3-fg",
  L4: "text-l4-fg",
};

const STATE_DOT = {
  success: "bg-success-fg",
  warning: "bg-warning-fg",
  danger: "bg-danger-fg",
  info: "bg-info-fg",
  neutral: "bg-muted-foreground/60",
} as const;

const STATE_TEXT = {
  success: "text-success-fg",
  warning: "text-warning-fg",
  danger: "text-danger-fg",
  info: "text-info-fg",
  neutral: "text-muted-foreground/85",
} as const;

function formatCollisionPathSample(raw?: string): string | undefined {
  if (!raw) return undefined;
  const isDir = raw.endsWith("/");
  const segs = raw.replace(/\/+$/, "").split("/");
  const last = segs[segs.length - 1] ?? raw;
  if (!isDir && last.includes(".")) return last;
  return segs.length >= 2 ? segs.slice(-2).join("/") : last;
}

function hasQuestionDecision(item: StreamEntity): boolean {
  return (
    item.kind === "question" ||
    item.inboxItem?.kind === "question" ||
    Boolean(item.liveRef?.options?.length) ||
    item.letters.some(
      (l) => !l.obsolete && Boolean(l.options?.length) && !l.answer,
    )
  );
}

function resolveRowStatusText(
  item: StreamEntity,
  variant: StreamRowVariant,
  isBlockedMerge: boolean,
  nextStep: NextStepView,
  actionability?: TaskActionability,
  hasScheduleBlocker = false,
): string | null {
  if (hasScheduleBlocker && (variant === "work" || variant === "waiting")) {
    return nextStep.factLabel;
  }
  if (variant === "waiting") {
    if (isBlockedMerge) return t("stream.statusMergeBlocked");
    if (isProposal(item)) return t("stream.statusProposal");
    if (item.level === "L4") return t("stream.statusMerge");
    if (item.level === "L3") return t("stream.statusCritical");
    if (hasQuestionDecision(item)) return t("stream.statusAnswer");
    if (isPlanReviewEntity(item, "stream-row")) return t("stream.statusPlan");
    const part =
      actionability?.primary_part?.trim() ||
      item.liveRef?.partKey?.trim() ||
      item.part?.trim();
    if (part && part.toLowerCase() !== "plan") {
      return shouldDisplayPartKey(item, part, actionability)
        ? t("stream.statusReviewPart", { part })
        : t("stream.statusReviewPart", { part: "" }).trim();
    }
    return item.level === "L1" ? null : t("stream.statusPlan");
  }
  if (variant === "external") {
    if (item.channelLabel) return item.channelLabel;
    const author = item.author.split("·")[0]?.trim();
    if (item.origin === "external_ai") {
      return author && !/^(внешний ai|external ai)/i.test(author)
        ? t("stream.statusExternalAiWithAuthor", { author })
        : t("stream.statusExternalAi");
    }
    return author || t("stream.statusExternal");
  }
  if (variant === "maintenance") return t("stream.statusKnowledgeCheck");
  if (variant === "work") {
    if (item.kind === "group") return t("state.group");
    return nextStep.factLabel === t("state.inProgress") ? null : nextStep.factLabel;
  }
  if (variant === "archive") {
    const closed = (item.closedStatus ?? "").trim().toLowerCase();
    if (closed === "superseded") {
      return item.supersededBy
        ? t("stream.statusSupersededTo", { code: item.supersededBy })
        : t("state.superseded");
    }
    if (closed === "cancelled" || closed === "canceled") return t("state.cancelled");
    if (item.state.trim().toLowerCase() === "dismissed") return t("state.dismissed");
  }
  return null;
}

type StreamRowModel = ReturnType<typeof deriveStreamRowModel>;

interface StreamRowSubProps {
  item: StreamEntity;
  variant: StreamRowVariant;
  m: StreamRowModel;
}

function dot(cls: string, label?: string) {
  return (
    <span
      title={label}
      aria-label={label}
      role={label ? "img" : undefined}
      className={cn("mt-[5px] size-2 shrink-0 rounded-full", cls)}
    />
  );
}

function StreamRowLeadingIcon({ item, variant, m }: StreamRowSubProps) {
  if (item.discrepancy) {
    return (
      <span title={t("stream.discrepancyTitle")} className="mt-[4px] shrink-0 font-mono text-[11px] font-bold leading-none text-danger-fg">
        ≠
      </span>
    );
  }
  if (variant === "waiting") {
    const dotCls = m.isBlockedMerge ? "bg-danger-fg" : m.scheduleBlocker ? STATE_DOT[m.meta.variant] : LEVEL_COLOR[item.level].dot;
    return dot(dotCls, m.statusText ?? m.meta.label);
  }
  if (variant === "external") {
    return dot(
      item.origin === "external_ai" ? "border border-dashed border-muted-foreground bg-transparent" : "bg-muted-foreground/75",
      m.statusText ?? t("stream.statusExternal"),
    );
  }
  if (variant === "maintenance") return <Sparkles className="mt-[3px] size-3 shrink-0 text-muted-foreground/75" />;
  if (variant === "archive" || variant === "recent") {
    return item.closedStatus || item.code.startsWith("MAIL-")
      ? dot("bg-muted-foreground/45", m.statusText ?? m.meta.label)
      : <CheckCircle2 className="mt-[2.5px] size-3.5 shrink-0 text-success-fg/65" />;
  }
  if (item.kind === "group") return <Layers className="mt-[3px] size-3 shrink-0 text-muted-foreground" />;
  if (m.isLiveWorker) return <StreamLiveDot title={m.liveRunTooltip} className="mt-[3.5px]" />;
  return dot(STATE_DOT[m.meta.variant], m.statusText ?? m.meta.label);
}

function StreamRowRightAnchor({ item, m }: { item: StreamEntity; m: StreamRowModel }) {
  const isOpen = m.openSheetIdx >= 0;
  const rawTime = item.time?.trim().toLowerCase();
  const isReady = rawTime === "готово" || rawTime === "ready";
  return (
    <div className="mt-[2px] flex shrink-0 items-center gap-1">
      {m.groupProgressText && (
        <span data-group-progress="true" className="font-mono text-[10px] tabular-nums text-muted-foreground/85">
          {m.groupProgressText}
        </span>
      )}
      {isOpen ? (
        <span
          className={cn(
            "inline-flex items-center gap-1 rounded-md border px-1.5 py-0 font-mono text-[9.5px] font-medium",
            m.isFocused ? "border-info-border bg-info-bg text-info-fg" : "border-border-subtle bg-surface text-muted-foreground",
          )}
        >
          {m.isFocused && <span className="size-1 rounded-full bg-info-fg" />}#{m.openSheetIdx + 1}
        </span>
      ) : !m.groupProgressText && item.time ? (
        <span className={cn("font-mono text-[10px] tabular-nums", isReady ? "font-semibold text-success-fg" : "text-muted-foreground/75")}>
          {rawTime === "готово" ? t("stream.ready") : item.time}
        </span>
      ) : null}
    </div>
  );
}

function StreamRowPassportMeta({ item, variant, m }: StreamRowSubProps) {
  const isOpen = m.openSheetIdx >= 0;
  const isIdle =
    variant === "work" &&
    !m.scheduleBlocker &&
    m.meta.variant === "neutral" &&
    m.statusText === t("stream.statusIdle");
  const statusCls =
    variant === "waiting"
      ? cn("font-semibold", m.isBlockedMerge ? "text-danger-fg" : m.scheduleBlocker ? STATE_TEXT[m.meta.variant] : LEVEL_TEXT[item.level])
      : isIdle
        ? "inline-flex shrink-0 items-center rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 py-0 text-[10px] font-medium text-muted-foreground"
        : variant === "work" && (m.scheduleBlocker || m.meta.variant === "danger" || m.meta.variant === "warning")
          ? cn("font-medium", STATE_TEXT[m.meta.variant])
          : variant === "archive"
            ? "rounded border border-border-subtle/80 bg-surface-subtle/60 px-1.5 py-0 text-[9.5px] font-medium text-muted-foreground"
            : "text-muted-foreground/85";
  const statusTitle = isIdle
    ? t("stream.statusIdleTitle")
    : (m.scheduleBlocker?.hint ?? (m.scheduleBlocker ? m.nextStep.stopReason : null) ?? undefined);
  return (
    <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] leading-none">
      <span className={cn("shrink-0 font-mono tabular-nums", variant === "archive" && !m.isFocused ? "font-medium text-muted-foreground/85" : m.isFocused ? "font-semibold text-foreground" : "font-medium text-muted-foreground")}>
        {item.code}
      </span>
      {m.statusText && (
        <>
          <span aria-hidden="true" className="text-muted-foreground/40">·</span>
          <span data-row-status="true" title={statusTitle} className={cn("truncate text-[10.5px]", statusCls)}>
            {m.statusText}
          </span>
        </>
      )}
      {m.isLiveWorker && <StreamLivePartBadge part={item.runs[0]?.part} runCount={item.runs.length} title={m.liveRunTooltip} />}
      {m.draftRemarks > 0 && (
        <span title={t("stream.draftRemarksTitle", { count: m.draftRemarks })} className="inline-flex items-center gap-0.5 rounded-md border border-warning-border bg-warning-bg px-1.5 py-0 font-mono text-[9.5px] font-medium text-warning-fg">
          <MessageSquareQuote className="size-2.5" />
          {m.draftRemarks}
        </span>
      )}
      {m.savedTrailCount > 1 && !isOpen && (
        <span title={t("stream.savedTrailTitle", { count: m.savedTrailCount })} className="inline-flex items-center gap-0.5 rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 py-0 font-mono text-[9.5px] text-muted-foreground">
          <Layers className="size-2.5 opacity-70" />
          {m.savedTrailCount}
        </span>
      )}
    </div>
  );
}

function StreamRowSignalLine({ item, variant, m }: StreamRowSubProps) {
  if (item.discrepancy) {
    return (
      <div className="flex items-center gap-1.5 pt-0.5 text-[11px] leading-snug text-danger-fg">
        <span className="truncate font-medium">≠ {item.discrepancy.summary}</span>
      </div>
    );
  }
  const collision = m.itemCollisions[0];
  if (collision) {
    const peer = collision.aCode === item.code ? collision.bCode : collision.aCode;
    const sample = formatCollisionPathSample(collision.sharedPaths[0]);
    const extra = m.itemCollisions.length > 1 ? ` (+${m.itemCollisions.length - 1})` : "";
    return (
      <div className={cn("flex items-center gap-1.5 pt-0.5 text-[10.5px] leading-snug", variant === "waiting" ? "font-medium text-danger-fg" : "text-danger-fg/70")}>
        <span className="truncate font-mono">
          ≠ {peer}{sample ? ` · ${sample}` : ""}{extra}
        </span>
      </div>
    );
  }
  const blockedReason = m.isBlockedMerge
    ? (mergeBlockedReason(item.liveRef?.merge) ?? m.nextStep.stopReason)
    : item.liveRef?.merge?.mergeBlocked?.trim() || null;
  if (blockedReason) {
    return (
      <div data-merge-blocked-alarm="true" className="flex items-center gap-1.5 pt-0.5 text-[10.5px] leading-snug font-medium text-danger-fg">
        <span className="truncate font-mono">≠ {blockedReason}</span>
      </div>
    );
  }
  if (m.scheduleBlocker?.kind === "deadlock" && m.nextStep.stopReason) {
    return (
      <div data-schedule-deadlock-hint="true" title={m.nextStep.stopReason} className="flex items-center gap-1.5 pt-0.5 text-[10.5px] leading-snug font-medium text-danger-fg">
        <span className="truncate">{m.nextStep.stopReason}</span>
      </div>
    );
  }
  if (item.authorityTag) {
    return <div className="truncate text-[10.5px] text-muted-foreground">{item.authorityTag}</div>;
  }
  const showBranch = variant === "work" && m.isLiveWorker && Boolean(item.runs[0]?.branch);
  if (!showBranch && !(m.showProgress && m.prog)) return null;
  return (
    <div className="flex items-center gap-2 pt-0.5">
      {showBranch && (
        <div className="flex min-w-0 flex-1 items-center gap-1 truncate font-mono text-[10px] text-info-fg/85">
          <GitBranch className="size-2.5 shrink-0 opacity-80" />
          <span className="truncate">{item.runs[0].branch}</span>
        </div>
      )}
      {m.showProgress && m.prog && (
        <div className={cn("flex items-center gap-1.5", showBranch ? "w-20 shrink-0" : "flex-1")}>
          <div className="h-[3px] flex-1 overflow-hidden rounded-full bg-surface-subtle">
            <div className="h-full rounded-full bg-success-fg/80 transition-[width]" style={{ width: `${m.prog.percent}%` }} />
          </div>
          <span className="font-mono text-[9.5px] tabular-nums text-muted-foreground">
            {m.prog.done}/{m.prog.total}
          </span>
        </div>
      )}
    </div>
  );
}

export type StreamRowProgress = NonNullable<ReturnType<typeof computeEntityProgress>>;
type GreenBatchEntries = NonNullable<
  ReturnType<ReturnType<typeof useStreamBatchState>["greenByTaskCode"]["get"]>
>;
const EMPTY_ENTITIES: StreamEntity[] = [];
const EMPTY_COLLISIONS: StreamCollision[] = [];
const EMPTY_BATCH: GreenBatchEntries = [];

export interface StreamEntityRowProps {
  item: StreamEntity;
  variant: StreamRowVariant;
  actionability?: TaskActionability;
  actionabilityRev?: number;
  entities?: StreamEntity[];
  groupProgress?: StreamRowProgress | null;
  sheets?: DeskSheet[];
  focusedSheet?: DeskSheet;
  openSheetIdx?: number;
  openSheetId?: string;
  isFocused?: boolean;
  activeTrailRoot?: string | null;
  savedTrailCounts?: Record<string, number>;
  savedTrailCount?: number;
  remarkCounts?: Record<string, number>;
  draftRemarks?: number;
  activeCollisionsByCode?: Map<string, StreamCollision[]>;
  itemCollisions?: StreamCollision[];
  batchState?: ReturnType<typeof useStreamBatchState>;
  greenBatchEntries?: GreenBatchEntries;
  batchSelectedIds?: Set<number>;
  onToggleGreenRequests?: (requestIds: number[]) => void;
  query: string;
  hoveredCodeRef: React.MutableRefObject<string | null>;
  onOpenEntity: (code: string) => void;
  onStackEntity: (code: string) => void;
  onHoverSheetId?: (sheetId: string | null) => void;
}

function matchesEntitySheet(sheet: DeskSheet | undefined, code: string) {
  return Boolean(
    sheet && (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") && sheet.code === code,
  );
}

function deriveStreamRowModel(props: StreamEntityRowProps) {
  const { item, variant, actionability, actionabilityRev } = props;
  const openSheetIdx =
    props.openSheetIdx ?? (props.sheets?.findIndex((s) => matchesEntitySheet(s, item.code)) ?? -1);
  const openSheetId =
    props.openSheetId ?? (openSheetIdx >= 0 ? props.sheets?.[openSheetIdx]?.id : undefined);
  const isFocused = props.isFocused ?? matchesEntitySheet(props.focusedSheet, item.code);
  const meta = entityStateMeta(item, actionability);
  const nextStep = resolveNextStepView(item, actionability, actionabilityRev);
  const isActiveVariant = variant !== "archive" && variant !== "recent";
  const scheduleBlocker =
    isActiveVariant && !item.closedStatus && item.kind !== "group" && actionability?.lifecycle === "open"
      ? getActionabilityScheduleBlocker(actionability)
      : null;
  const isBlockedMerge =
    (variant === "waiting" && item.level === "L4" && isMergeBlocked(item.liveRef?.merge)) ||
    isActionabilityMergeBlocked(actionability);
  const isLiveWorker = isActiveVariant && item.runs.length > 0;
  const { priority, cleanTitle } = parsePriorityPrefix(item.taskItem?.title || item.title);
  const prog = !isActiveVariant
    ? null
    : props.groupProgress !== undefined
      ? props.groupProgress
      : computeEntityProgress(item, props.entities ?? EMPTY_ENTITIES);
  const groupProgressText = item.kind === "group" && prog && prog.total > 0 ? `${prog.done}/${prog.total}` : undefined;
  return {
    openSheetIdx,
    openSheetId,
    savedTrailCount:
      props.savedTrailCount ?? (props.activeTrailRoot !== item.code ? (props.savedTrailCounts?.[item.code] ?? 0) : 0),
    draftRemarks: props.draftRemarks ?? (props.remarkCounts?.[item.code] ?? 0),
    isFocused,
    meta,
    nextStep,
    scheduleBlocker,
    isBlockedMerge,
    isActiveVariant,
    itemCollisions: isActiveVariant
      ? (props.itemCollisions ?? props.activeCollisionsByCode?.get(item.code) ?? EMPTY_COLLISIONS)
      : EMPTY_COLLISIONS,
    isLiveWorker,
    liveRunTooltip: isLiveWorker
      ? t("stream.activeWorktreeTooltip", {
          runs: item.runs.map((r) => [r.part, r.branch].filter(Boolean).join(" · ")).join(", "),
        })
      : undefined,
    priority,
    cleanTitle,
    prog,
    groupProgressText,
    showProgress: Boolean(prog && prog.total > 0 && item.kind !== "group" && prog.done > 0 && prog.done < prog.total),
    statusText: resolveRowStatusText(item, variant, isBlockedMerge, nextStep, actionability, Boolean(scheduleBlocker)),
  };
}

function StreamRowBatchCheckbox({
  taskCode, candidates, selectedIds, onToggle,
}: {
  taskCode: string;
  candidates: GreenBatchEntries;
  selectedIds: Set<number>;
  onToggle: (requestIds: number[]) => void;
}) {
  const inputRef = React.useRef<HTMLInputElement | null>(null);
  const requestIds = candidates.map((c) => c.requestId);
  const selected = requestIds.filter((id) => selectedIds.has(id)).length;
  const isIndeterminate = selected > 0 && selected < requestIds.length;
  React.useEffect(() => {
    if (inputRef.current) inputRef.current.indeterminate = isIndeterminate;
  }, [isIndeterminate]);
  const parts = candidates.map((c) => c.partKey).join(", ");
  const partSuffix = candidates.length > 1 ? ` (${parts})` : "";
  return (
    <div className="flex shrink-0 items-start pl-3 pt-2.5">
      <input
        ref={inputRef}
        type="checkbox"
        aria-label={t("stream.batchSelectAria", { code: taskCode, partSuffix })}
        data-batch-green-checkbox={taskCode}
        data-batch-green-parts={candidates.map((c) => c.partKey).join(",")}
        checked={requestIds.length > 0 && selected === requestIds.length}
        onChange={() => onToggle(requestIds)}
        className="size-3.5 shrink-0 rounded border-border accent-success-fg cursor-pointer"
      />
    </div>
  );
}

function sameGroupProgress(a?: StreamRowProgress | null, b?: StreamRowProgress | null) {
  return a === b || Boolean(a && b && a.done === b.done && a.total === b.total && a.percent === b.percent);
}

function sameCollisions(a?: StreamCollision[], b?: StreamCollision[]) {
  if (a === b) return true;
  if (!a || !b || a.length !== b.length) return false;
  return a.every((c, i) => c.id === b[i].id && c.sharedPaths[0] === b[i].sharedPaths[0]);
}

function areStreamRowPropsEqual(prev: StreamEntityRowProps, next: StreamEntityRowProps): boolean {
  const keys = Object.keys(next) as (keyof StreamEntityRowProps)[];
  if (keys.length !== Object.keys(prev).length) return false;
  for (const k of keys) {
    if (k === "groupProgress") {
      if (!sameGroupProgress(prev.groupProgress, next.groupProgress)) return false;
    } else if (k === "itemCollisions") {
      if (!sameCollisions(prev.itemCollisions, next.itemCollisions)) return false;
    } else if (!Object.is(prev[k], next[k])) {
      return false;
    }
  }
  return true;
}

export const StreamEntityRow = React.memo(function StreamEntityRow(props: StreamEntityRowProps) {
  useT();
  const { item, variant, batchState } = props;
  const m = deriveStreamRowModel(props);
  const isExternalAI = item.origin === "external_ai";
  const greenBatchEntries =
    props.greenBatchEntries ??
    (variant === "waiting" && batchState?.selectionActive
      ? (batchState.greenByTaskCode.get(item.code) ?? EMPTY_BATCH)
      : EMPTY_BATCH);
  const batchSelectedIds = props.batchSelectedIds ?? batchState?.selectedIds;
  const onToggleGreenRequests = props.onToggleGreenRequests ?? batchState?.toggleGreenRequests;
  const hasBatchCheckbox = greenBatchEntries.length > 0 && Boolean(batchSelectedIds && onToggleGreenRequests);

  return (
    <div
      data-flow-stream-card={item.code}
      data-origin={item.origin}
      data-discrepancy={item.discrepancy ? "true" : undefined}
      data-live-worker={m.isLiveWorker ? "true" : undefined}
      data-schedule-blocker={m.scheduleBlocker?.kind}
      onMouseEnter={() => {
        props.hoveredCodeRef.current = item.code;
        props.onHoverSheetId?.(m.openSheetId ?? `entity:${item.code}`);
      }}
      onMouseLeave={() => {
        if (props.hoveredCodeRef.current === item.code) props.hoveredCodeRef.current = null;
        props.onHoverSheetId?.(null);
      }}
      className={cn(
        "group relative flex w-full items-stretch transition-colors duration-150 select-none",
        m.isFocused
          ? "bg-info-bg/40 dark:bg-info-bg/25"
          : m.isLiveWorker
            ? "bg-info-bg/20 hover:bg-info-bg/30 dark:bg-info-bg/15 dark:hover:bg-info-bg/25"
            : m.openSheetIdx >= 0
              ? "bg-surface-subtle/65 hover:bg-surface-subtle"
              : "hover:bg-surface-subtle/55",
      )}
    >
      {hasBatchCheckbox && batchSelectedIds && onToggleGreenRequests && (
        <StreamRowBatchCheckbox
          taskCode={item.code}
          candidates={greenBatchEntries}
          selectedIds={batchSelectedIds}
          onToggle={onToggleGreenRequests}
        />
      )}

      <button
        type="button"
        onClick={(e) => (e.metaKey || e.ctrlKey ? props.onStackEntity(item.code) : props.onOpenEntity(item.code))}
        onKeyDown={(e) => { if (e.key === " " || e.key === "Enter") e.stopPropagation(); }}
        className={cn(
          "flex min-w-0 flex-1 items-start gap-2.5 text-left cursor-pointer",
          !m.isActiveVariant ? "py-2" : "py-2.5",
          hasBatchCheckbox ? "pl-2 pr-3.5" : isExternalAI ? "pl-3 pr-3.5" : "px-3",
        )}
      >
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <StreamRowLeadingIcon item={item} variant={variant} m={m} />
          <div className="min-w-0 flex-1 overflow-hidden space-y-1">
            <div className="flex min-w-0 items-start justify-between gap-2">
              <div
                className={cn(
                  "min-w-0 flex-1 leading-[1.35]",
                  !m.isActiveVariant
                    ? "text-[12px] line-clamp-1 font-normal text-foreground-secondary"
                    : "text-[13px] line-clamp-2 font-medium text-foreground",
                  m.isFocused && "font-semibold text-foreground",
                )}
              >
                {(m.priority === "P0" || m.priority === "P1") && variant !== "archive" && (
                  <span
                    className={cn(
                      "mr-1.5 inline-flex align-[1px] items-center rounded border px-1 py-0 font-mono text-[9.5px] font-semibold leading-[14px]",
                      m.priority === "P0"
                        ? "border-danger-border/80 bg-danger-bg/80 text-danger-fg"
                        : "border-border-subtle bg-surface-subtle text-muted-foreground",
                    )}
                  >
                    {m.priority}
                  </span>
                )}
                {highlightMatch(m.cleanTitle, props.query)}
              </div>
              <StreamRowRightAnchor item={item} m={m} />
            </div>

            <StreamRowPassportMeta item={item} variant={variant} m={m} />
            <StreamRowSignalLine item={item} variant={variant} m={m} />
          </div>
        </div>
      </button>
    </div>
  );
}, areStreamRowPropsEqual);
