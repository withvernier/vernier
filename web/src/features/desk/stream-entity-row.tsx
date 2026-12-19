import {
  CheckCircle2,
  GitBranch,
  Layers,
  MessageSquareQuote,
  Sparkles,
} from "lucide-react";
import { motion } from "motion/react";
import * as React from "react";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { isProposal } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { type DecisionLevel, LEVEL_COLOR } from "@/lib/color-coding";
import { highlightMatch } from "@/lib/ergonomics";
import { t, useT } from "@/lib/i18n";
import { SPRING } from "@/lib/motion";
import {
  computeEntityProgress,
  entityStateMeta,
  parsePriorityPrefix,
  type StreamEntity,
} from "@/lib/stream-items";
import type { StreamCollision } from "@/lib/vernier-insights";
import type { useStreamBatchState } from "./stream-batch-panel";

export type StreamRowVariant =
  "waiting" | "external" | "work" | "maintenance" | "recent" | "archive";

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

const PLAN_STATES = new Set(["plan_review", "plan_pending", "awaiting_plan"]);

function formatCollisionPathSample(raw?: string): string | undefined {
  if (!raw) return undefined;
  const isDir = raw.endsWith("/");
  const segs = raw.replace(/\/+$/, "").split("/");
  const last = segs[segs.length - 1] ?? raw;
  if (!isDir && last.includes(".")) return last;
  return segs.length >= 2 ? segs.slice(-2).join("/") : last;
}

function isPlanReviewEntity(item: StreamEntity): boolean {
  if (PLAN_STATES.has(item.state.trim().toLowerCase())) return true;
  const r = item.liveRef;
  return Boolean(
    r?.requestId && !r.partKey && !r.merge && !r.critical && !r.options?.length,
  );
}

function resolveRowStatusText(
  item: StreamEntity,
  variant: StreamRowVariant,
  isBlockedMerge: boolean,
  metaLabel: string,
): string | null {
  if (variant === "waiting") {
    if (isProposal(item)) return t("stream.statusProposal");
    if (item.level === "L4")
      return isBlockedMerge ? t("stream.statusMergeBlocked") : t("stream.statusMerge");
    if (item.level === "L3") return t("stream.statusCritical");
    if (item.level === "L1") return t("stream.statusAnswer");
    if (isPlanReviewEntity(item)) return t("stream.statusPlan");
    const part = item.liveRef?.partKey?.trim() || item.part?.trim();
    return part && part.toLowerCase() !== "plan"
      ? t("stream.statusReviewPart", { part })
      : t("stream.statusPlan");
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
    return metaLabel === t("state.inProgress") ? null : metaLabel;
  }
  return null;
}

type StreamRowModel = ReturnType<typeof deriveStreamRowModel>;

interface StreamRowSubProps {
  item: StreamEntity;
  variant: StreamRowVariant;
  m: StreamRowModel;
}

function dot(cls: string) {
  return <span className={cn("size-1.5 shrink-0 rounded-full", cls)} />;
}

function StreamRowLeadingIcon({ item, variant, m }: StreamRowSubProps) {
  if (item.discrepancy) {
    return (
      <span
        title={t("stream.discrepancyTitle")}
        className="shrink-0 font-mono text-[11px] font-bold leading-none text-danger-fg"
      >
        ≠
      </span>
    );
  }
  if (variant === "waiting") {
    return dot(m.isBlockedMerge ? "bg-danger-fg" : LEVEL_COLOR[item.level].dot);
  }
  if (variant === "external") {
    return dot(
      item.origin === "external_ai"
        ? "border border-dashed border-muted-foreground bg-transparent"
        : "bg-muted-foreground/75",
    );
  }
  if (variant === "maintenance") {
    return <Sparkles className="size-3 shrink-0 text-muted-foreground/75" />;
  }
  if (variant === "archive" || variant === "recent") {
    return item.closedStatus || item.code.startsWith("MAIL-") ? (
      dot("bg-muted-foreground/45")
    ) : (
      <CheckCircle2 className="size-3 shrink-0 text-success-fg/65" />
    );
  }
  if (item.kind === "group") {
    return <Layers className="size-3 shrink-0 text-muted-foreground" />;
  }
  if (m.isLiveWorker) {
    return (
      <span
        title={m.liveRunTooltip}
        className="relative flex size-2.5 shrink-0 items-center justify-center overflow-visible"
        aria-label={t("stream.activeAgentAria")}
      >
        <span className="absolute inline-flex size-1.5 animate-ping rounded-full bg-info-fg/65 opacity-75" />
        <span className="relative inline-flex size-1.5 rounded-full bg-info-fg" />
      </span>
    );
  }
  return dot(STATE_DOT[m.meta.variant]);
}

function StreamRowRightBadges({
  item,
  m,
}: {
  item: StreamEntity;
  m: StreamRowModel;
}) {
  const isOpen = m.openSheetIdx >= 0;
  return (
    <div className="flex items-center gap-1 shrink-0">
      {m.draftRemarks > 0 && (
        <span
          title={t("stream.draftRemarksTitle", { count: m.draftRemarks })}
          className="inline-flex items-center gap-0.5 rounded-md border border-warning-border bg-warning-bg px-1.5 py-0 font-mono text-[9.5px] font-medium text-warning-fg"
        >
          <MessageSquareQuote className="size-2.5" />
          {m.draftRemarks}
        </span>
      )}
      {m.savedTrailCount > 1 && !isOpen && (
        <span
          title={t("stream.savedTrailTitle", { count: m.savedTrailCount })}
          className="inline-flex items-center gap-0.5 rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 py-0 font-mono text-[9.5px] text-muted-foreground"
        >
          <Layers className="size-2.5 opacity-70" />
          {m.savedTrailCount}
        </span>
      )}
      {m.groupProgressText && (
        <span
          data-group-progress="true"
          className="font-mono text-[10px] tabular-nums text-muted-foreground/85"
        >
          {m.groupProgressText}
        </span>
      )}
      {isOpen ? (
        <span
          className={cn(
            "inline-flex items-center gap-1 rounded-md border px-1.5 py-0 font-mono text-[9.5px] font-medium",
            m.isFocused
              ? "border-info-border bg-info-bg text-info-fg"
              : "border-border-subtle bg-surface text-muted-foreground",
          )}
        >
          {m.isFocused && <span className="size-1 rounded-full bg-info-fg" />}#
          {m.openSheetIdx + 1}
        </span>
      ) : !m.groupProgressText && item.time ? (
        <span
          className={cn(
            "font-mono text-[10px] tabular-nums",
            item.time.trim().toLowerCase() === "готово" || item.time.trim().toLowerCase() === "ready"
              ? "font-semibold text-success-fg"
              : "text-muted-foreground/75",
          )}
        >
          {item.time.trim().toLowerCase() === "готово" ? t("stream.ready") : item.time}
        </span>
      ) : null}
    </div>
  );
}

function StreamRowAlarmLine({ item, variant, m }: StreamRowSubProps) {
  if (item.discrepancy) {
    return (
      <div className="flex items-center gap-1.5 pt-0.5 text-[11px] leading-snug text-danger-fg">
        <span className="truncate font-medium">
          ≠ {item.discrepancy.summary}
        </span>
      </div>
    );
  }
  const collision = m.itemCollisions[0];
  if (collision) {
    const peer =
      collision.aCode === item.code ? collision.bCode : collision.aCode;
    const sample = formatCollisionPathSample(collision.sharedPaths[0]);
    const extra =
      m.itemCollisions.length > 1 ? ` (+${m.itemCollisions.length - 1})` : "";
    return (
      <div
        className={cn(
          "flex items-center gap-1.5 pt-0.5 text-[10.5px] leading-snug",
          variant === "waiting"
            ? "font-medium text-danger-fg"
            : "text-danger-fg/70",
        )}
      >
        <span className="truncate font-mono">
          ≠ {peer}
          {sample ? ` · ${sample}` : ""}
          {extra}
        </span>
      </div>
    );
  }
  const mergeBlocked = item.liveRef?.merge?.mergeBlocked?.trim();
  if (mergeBlocked) {
    return (
      <div
        data-merge-blocked-alarm="true"
        className="flex items-center gap-1.5 pt-0.5 text-[10.5px] leading-snug font-medium text-danger-fg"
      >
        <span className="truncate font-mono">≠ {mergeBlocked}</span>
      </div>
    );
  }
  if (item.authorityTag) {
    return (
      <div className="truncate text-[10.5px] text-muted-foreground">
        {item.authorityTag}
      </div>
    );
  }
  if (variant === "work" && m.isLiveWorker && item.runs[0]) {
    return (
      <div className="flex items-center gap-1.5 truncate font-mono text-[10px] text-info-fg/85">
        <GitBranch className="size-2.5 shrink-0 opacity-80" />
        <span className="truncate">{item.runs[0].branch}</span>
      </div>
    );
  }
  return null;
}

function StreamRowTopMeta({ item, variant, m }: StreamRowSubProps) {
  return (
    <div className="flex items-center justify-between gap-2 min-w-0">
      <div className="flex items-center gap-1.5 min-w-0">
        <StreamRowLeadingIcon item={item} variant={variant} m={m} />
        <div className="flex items-center gap-1.5 min-w-0 overflow-hidden">
          <span
            className={cn(
              "shrink-0 font-mono text-[11px] tabular-nums",
              variant === "archive" && !m.isFocused
                ? "font-medium text-muted-foreground"
                : m.isFocused
                  ? "font-semibold text-foreground"
                  : "font-medium text-foreground",
            )}
          >
            {item.code}
          </span>
          {(m.priority === "P0" || m.priority === "P1") &&
            variant !== "archive" && (
              <span
                className={cn(
                  "shrink-0 font-mono text-[9.5px] font-semibold leading-[15px]",
                  m.priority === "P0"
                    ? "rounded border border-danger-border/80 bg-danger-bg/80 px-1 py-0 text-danger-fg"
                    : "rounded border border-border-subtle bg-surface-subtle px-1 py-0 text-muted-foreground",
                )}
              >
                {m.priority}
              </span>
            )}
          {m.isLiveWorker && (
            <span
              title={m.liveRunTooltip}
              className="inline-flex shrink-0 items-center gap-1 rounded-md border border-info-border/75 bg-info-bg/50 px-1.5 py-0 font-mono text-[9.5px] font-medium leading-[15px] text-info-fg"
            >
              {(Boolean(item.discrepancy) || variant === "waiting") && (
                <span
                  className="relative flex size-1.5 shrink-0"
                  aria-hidden="true"
                >
                  <span className="absolute inline-flex size-full animate-ping rounded-full bg-info-fg/70 opacity-75" />
                  <span className="relative inline-flex size-1.5 rounded-full bg-info-fg" />
                </span>
              )}
              <span>{item.runs[0]?.part?.trim() || t("stream.agentFallback")}</span>
              {item.runs.length > 1 && <span>×{item.runs.length}</span>}
            </span>
          )}
          {m.statusText && (
            <span
              className={cn(
                "truncate text-[10.5px]",
                variant === "waiting"
                  ? cn(
                      "font-semibold",
                      m.isBlockedMerge
                        ? "text-danger-fg"
                        : LEVEL_TEXT[item.level],
                    )
                  : "text-muted-foreground/85",
              )}
            >
              {m.statusText}
            </span>
          )}
        </div>
      </div>

      <StreamRowRightBadges item={item} m={m} />
    </div>
  );
}

export interface StreamEntityRowProps {
  item: StreamEntity;
  variant: StreamRowVariant;
  entities: StreamEntity[];
  sheets: DeskSheet[];
  focusedSheet?: DeskSheet;
  activeTrailRoot?: string | null;
  savedTrailCounts?: Record<string, number>;
  remarkCounts?: Record<string, number>;
  activeCollisionsByCode: Map<string, StreamCollision[]>;
  batchState: ReturnType<typeof useStreamBatchState>;
  query: string;
  hoveredCodeRef: React.MutableRefObject<string | null>;
  onOpenEntity: (code: string) => void;
  onStackEntity: (code: string) => void;
  onHoverSheetId?: (sheetId: string | null) => void;
}

function matchesEntitySheet(sheet: DeskSheet | undefined, code: string) {
  return Boolean(
    sheet &&
      (sheet.kind === "entity" ||
        sheet.kind === "diff" ||
        sheet.kind === "spec") &&
      sheet.code === code,
  );
}

function deriveStreamRowModel(props: StreamEntityRowProps) {
  const { item, variant } = props;
  const openSheetIdx = props.sheets.findIndex((s) =>
    matchesEntitySheet(s, item.code),
  );
  const meta = entityStateMeta(item);
  const isActiveVariant = variant !== "archive" && variant !== "recent";
  const isBlockedMerge =
    variant === "waiting" &&
    item.level === "L4" &&
    Boolean(item.liveRef?.merge?.mergeBlocked?.trim());
  const isLiveWorker = isActiveVariant && item.runs.length > 0;
  const { priority, cleanTitle } = parsePriorityPrefix(
    item.taskItem?.title || item.title,
  );
  const prog = isActiveVariant
    ? computeEntityProgress(item, props.entities)
    : null;
  const groupProgressText =
    item.kind === "group" && prog && prog.total > 0
      ? `${prog.done}/${prog.total}`
      : undefined;
  return {
    openSheetIdx,
    openSheet: openSheetIdx >= 0 ? props.sheets[openSheetIdx] : undefined,
    savedTrailCount:
      props.activeTrailRoot !== item.code
        ? (props.savedTrailCounts?.[item.code] ?? 0)
        : 0,
    draftRemarks: props.remarkCounts?.[item.code] ?? 0,
    isFocused: matchesEntitySheet(props.focusedSheet, item.code),
    meta,
    isBlockedMerge,
    isActiveVariant,
    itemCollisions: isActiveVariant
      ? (props.activeCollisionsByCode.get(item.code) ?? [])
      : [],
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
    showProgress: Boolean(
      prog &&
        prog.total > 0 &&
        item.kind !== "group" &&
        prog.done > 0 &&
        prog.done < prog.total,
    ),
    statusText: resolveRowStatusText(item, variant, isBlockedMerge, meta.label),
  };
}

function StreamRowBatchCheckbox({
  taskCode,
  candidates,
  selectedIds,
  onToggle,
}: {
  taskCode: string;
  candidates: NonNullable<
    ReturnType<ReturnType<typeof useStreamBatchState>["greenByTaskCode"]["get"]>
  >;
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

export function StreamEntityRow(props: StreamEntityRowProps) {
  useT();
  const { item, variant, batchState } = props;
  const m = deriveStreamRowModel(props);
  const isExternalAI = item.origin === "external_ai";
  const greenBatchEntries =
    variant === "waiting" && batchState.selectionActive
      ? (batchState.greenByTaskCode.get(item.code) ?? [])
      : [];
  const hasBatchCheckbox = greenBatchEntries.length > 0;

  return (
    <div
      data-flow-stream-card={item.code}
      data-origin={item.origin}
      data-discrepancy={item.discrepancy ? "true" : undefined}
      data-live-worker={m.isLiveWorker ? "true" : undefined}
      onMouseEnter={() => {
        props.hoveredCodeRef.current = item.code;
        props.onHoverSheetId?.(
          m.openSheet ? m.openSheet.id : `entity:${item.code}`,
        );
      }}
      onMouseLeave={() => {
        if (props.hoveredCodeRef.current === item.code) {
          props.hoveredCodeRef.current = null;
        }
        props.onHoverSheetId?.(null);
      }}
      className={cn(
        "group relative flex w-full items-stretch transition-colors duration-150 select-none",
        isExternalAI && "border-l-2 border-dashed border-l-border-strong/75",
        m.isFocused
          ? "bg-info-bg/40 dark:bg-info-bg/25"
          : m.openSheetIdx >= 0
            ? "bg-surface-subtle/65 hover:bg-surface-subtle"
            : "hover:bg-surface-subtle/55",
      )}
    >
      {m.isFocused && (
        <motion.span
          layoutId="stream-active-indicator"
          aria-hidden="true"
          transition={SPRING.indicator}
          className="pointer-events-none absolute inset-y-1.5 left-0 w-[2.5px] rounded-r-full bg-info-fg"
        />
      )}

      {hasBatchCheckbox && (
        <StreamRowBatchCheckbox
          taskCode={item.code}
          candidates={greenBatchEntries}
          selectedIds={batchState.selectedIds}
          onToggle={batchState.toggleGreenRequests}
        />
      )}

      <button
        type="button"
        onClick={(e) =>
          e.metaKey || e.ctrlKey
            ? props.onStackEntity(item.code)
            : props.onOpenEntity(item.code)
        }
        onKeyDown={(e) => {
          if (e.key === " " || e.key === "Enter") {
            e.stopPropagation();
          }
        }}
        className={cn(
          "flex min-w-0 flex-1 flex-col gap-1 text-left cursor-pointer",
          !m.isActiveVariant ? "py-2" : "py-2.5",
          hasBatchCheckbox
            ? "pl-2 pr-3.5"
            : isExternalAI
              ? "pl-3 pr-3.5"
              : "px-3.5",
        )}
      >
        <StreamRowTopMeta item={item} variant={variant} m={m} />

        <div
          className={cn(
            "leading-snug",
            !m.isActiveVariant
              ? "text-[12px] line-clamp-1 font-normal text-foreground-secondary"
              : "text-[12.5px] line-clamp-2 font-medium text-foreground",
            m.isFocused && "font-semibold text-foreground",
          )}
        >
          {highlightMatch(m.cleanTitle, props.query)}
        </div>

        <StreamRowAlarmLine item={item} variant={variant} m={m} />

        {m.showProgress && m.prog && (
          <div className="flex items-center gap-2 pt-0.5">
            <div className="h-[3px] flex-1 overflow-hidden rounded-full bg-surface-subtle">
              <div
                className="h-full rounded-full bg-success-fg/80 transition-[width]"
                style={{ width: `${m.prog.percent}%` }}
              />
            </div>
            <span className="font-mono text-[9.5px] tabular-nums text-muted-foreground">
              {m.prog.done}/{m.prog.total}
            </span>
          </div>
        )}
      </button>
    </div>
  );
}
