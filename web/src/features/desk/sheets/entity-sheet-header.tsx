import { lazy, Suspense, useState } from "react";
import { TaskPathLink } from "./task-file-link";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import {
  ArchiveX,
  ChevronLeft,
  ChevronRight,
  FolderGit2,
  GitBranch,
  GitCommitHorizontal,
  Info,
  PanelLeftClose,
  X,
} from "lucide-react";
import { BadgeOverflow } from "@/components/dice/badge-overflow";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { Tooltip } from "@/components/ui/tooltip";
import { isProposal } from "@/features/task-timeline/timeline";
import {
  isMergeBlocked,
  shouldDisplayPartKey,
  stripGateCodesFromLabel,
} from "@/api/desk/card-status";
import { cn } from "@/lib/cn";
import { RISK_COLOR } from "@/lib/color-coding";
import { getLocale, t, useT } from "@/lib/i18n";
import { isPlanReviewEntity, type StreamEntity } from "@/lib/stream-items";
import { type ExtendedStreamEntity, RiskEvidenceChip } from "./sheet-labels";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

const LazyAgentWorkspace = lazy(() =>
  import("./agent-workspace").then((m) => ({ default: m.AgentWorkspace })),
);

const PASSING_INPUT_CHECK_STATUSES = new Set([
  "passed",
  "ok",
  "accepted",
  "verified",
]);

function compactLevelLabel(level: string): string | undefined {
  if (level === "L1") return t("sheet.levelBadge.L1");
  if (level === "L2") return t("sheet.levelBadge.L2");
  if (level === "L3") return t("sheet.levelBadge.L3");
  if (level === "L4") return t("sheet.levelBadge.L4");
  return undefined;
}

function criticalPendingLabel(): string {
  const locale = getLocale();
  if (locale === "ru") return "Требует подтверждения";
  if (locale === "en") return "Needs confirmation";
  return stripGateCodesFromLabel(t("sheet.levelBadge.L3"));
}

/**
 * Quiet precision: hide green low-risk chip in header when risk is low and all checks pass.
 * Full risk details remain in Properties popover and RunPassportStrip.
 */
export function shouldShowHeaderRiskChip(entity: StreamEntity): boolean {
  if (entity.kind === "group") return false;
  const ext = entity as ExtendedStreamEntity;
  const riskTier = (ext.resultRisk?.tier || entity.risk || "low").toLowerCase();
  if (riskTier === "medium" || riskTier === "high") return true;
  if (entity.parts.some((p) => p.testGuardPassed === false)) return true;
  const hasBadEvidence = (
    evidence?: ReadonlyArray<{ status: string }>,
  ): boolean =>
    Boolean(
      evidence?.some(
        (ev) =>
          ev.status === "failed" ||
          ev.status === "skipped" ||
          ev.status === "missing",
      ),
    );
  if (hasBadEvidence(entity.liveRef?.evidence)) return true;
  if (
    entity.history.some(
      (h) =>
        h.guardPassed === false ||
        Boolean(h.checkOutcomes?.some((o) => !o.passed)) ||
        hasBadEvidence(h.evidence),
    )
  ) {
    return true;
  }
  return entity.inputChecks.some((c) => {
    const s = c.status.trim().toLowerCase();
    return Boolean(s && !PASSING_INPUT_CHECK_STATUSES.has(s));
  });
}

export function resolvePendingLevelBadge(
  entity: StreamEntity,
  lc: Pick<EntitySheetState["lc"], "label" | "pill" | "dot">,
): { text: string; title?: string; pillClass: string; dotClass: string } {
  if (isProposal(entity)) {
    return { text: t("stream.statusProposal"), pillClass: lc.pill, dotClass: lc.dot };
  }
  if (entity.level === "L4" && isMergeBlocked(entity.liveRef?.merge)) {
    return {
      text: t("stream.statusMergeBlocked"),
      title: t("sheet.levelBadge.L4Blocked"),
      pillClass: "border-danger-border bg-danger-bg text-danger-fg",
      dotClass: "bg-danger-fg",
    };
  }
  if (entity.level === "L4") {
    const readyText = t("timeline.stepMergeReady");
    return {
      text: readyText,
      title: `A4 · ${readyText}`,
      pillClass: lc.pill,
      dotClass: lc.dot,
    };
  }
  if (entity.level === "L3") {
    return {
      text: criticalPendingLabel(),
      title: t("sheet.levelBadge.L3"),
      pillClass: lc.pill,
      dotClass: lc.dot,
    };
  }
  if (entity.level === "L1") {
    return {
      text: t("timeline.stepAnswerNeeded"),
      title: t("sheet.levelBadge.L1"),
      pillClass: lc.pill,
      dotClass: lc.dot,
    };
  }
  if (entity.level === "L2") {
    if (isPlanReviewEntity(entity)) {
      return {
        text: t("stream.statusPlan"),
        title: t("sheet.levelBadge.L2Plan"),
        pillClass: lc.pill,
        dotClass: lc.dot,
      };
    }
    const part = entity.liveRef?.partKey || entity.part;
    const showPart = Boolean(part && shouldDisplayPartKey(entity, part));
    return {
      text: showPart
        ? t("stream.statusReviewPart", { part: part! })
        : stripGateCodesFromLabel(t("sheet.levelBadge.L2")),
      title: part ? t("sheet.levelBadge.L2Part", { part }) : t("sheet.levelBadge.L2"),
      pillClass: lc.pill,
      dotClass: lc.dot,
    };
  }
  const raw = compactLevelLabel(entity.level);
  return {
    text: stripGateCodesFromLabel(raw ?? lc.label),
    title: raw,
    pillClass: lc.pill,
    dotClass: lc.dot,
  };
}

function QueueStepper({
  pendingQueue,
  queueIndex,
  onOpenRelatedTask,
}: {
  pendingQueue: StreamEntity[];
  queueIndex: number;
  onOpenRelatedTask: (code: string) => void;
}) {
  return (
    <div
      data-triage-stepper="true"
      className="mr-1 inline-flex items-center gap-0.5 rounded-lg border border-border-subtle bg-surface-subtle/60 px-1 py-0.5"
    >
      <button
        type="button"
        onClick={() => {
          const prev =
            pendingQueue[
              (queueIndex - 1 + pendingQueue.length) % pendingQueue.length
            ];
          if (prev) onOpenRelatedTask(prev.code);
        }}
        title={t("sheet.prevQueueTooltip")}
        aria-label={t("sheet.prevQueueAria")}
        className="inline-flex size-5 items-center justify-center rounded text-muted-foreground hover:bg-surface hover:text-foreground cursor-pointer"
      >
        <ChevronLeft className="size-3" />
      </button>
      <span className="px-1 font-mono text-[10px] font-medium tabular-nums text-muted-foreground">
        {queueIndex + 1}/{pendingQueue.length}
      </span>
      <button
        type="button"
        onClick={() => {
          const next = pendingQueue[(queueIndex + 1) % pendingQueue.length];
          if (next) onOpenRelatedTask(next.code);
        }}
        title={t("sheet.nextQueueTooltip")}
        aria-label={t("sheet.nextQueueAria")}
        className="inline-flex size-5 items-center justify-center rounded text-muted-foreground hover:bg-surface hover:text-foreground cursor-pointer"
      >
        <ChevronRight className="size-3" />
      </button>
    </div>
  );
}

export function canCloseEntityFromProperties(entity: StreamEntity): boolean {
  return (
    entity.kind !== "group" &&
    !entity.closedStatus &&
    entity.state !== "evidence_complete" &&
    Boolean(entity.taskItem || entity.liveRef?.taskId)
  );
}

export function EntityPropertiesContent({
  entity,
  onOpenSpecSheet,
  onOpenCloseDialog,
  onOpenFile,
}: {
  entity: StreamEntity;
  onOpenSpecSheet: () => void;
  onOpenCloseDialog: () => void;
  onOpenFile?: () => void;
}) {
  const tr = useT();
  return (
    <>
      <div className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
        {tr("sheet.propertiesTitle", { code: entity.code })}
      </div>
      <div className="space-y-2">
        <div className="flex items-center justify-between gap-2">
          <span className="text-muted-foreground">{tr("sheet.propRisk")}</span>
          <Status variant={RISK_COLOR[entity.risk].variant}>
            {RISK_COLOR[entity.risk].label}
          </Status>
        </div>
        <div className="flex items-center justify-between gap-2">
          <span className="text-muted-foreground">{tr("sheet.propBranch")}</span>
          <CopyChip
            kind="branch"
            value={entity.branch}
            icon={<GitBranch className="size-3" />}
          />
        </div>
        {entity.sha && (
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted-foreground">{tr("sheet.propCommit")}</span>
            <CopyChip
              kind="sha"
              value={entity.sha}
              icon={<GitCommitHorizontal className="size-3" />}
            />
          </div>
        )}
        {entity.openspecChange && (
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted-foreground">OpenSpec</span>
            <button
              type="button"
              onClick={onOpenSpecSheet}
              className="truncate font-mono text-[11px] text-l2-fg hover:underline cursor-pointer"
            >
              {entity.openspecChange}
            </button>
          </div>
        )}
      </div>

      {entity.paths.length > 0 && (
        <div className="space-y-1.5 border-t border-border-subtle pt-3">
          <div className="flex items-center gap-1.5 text-[10.5px] font-medium uppercase tracking-wider text-muted-foreground">
            <FolderGit2 className="size-3" />
            {tr("sheet.writeScope", { count: entity.paths.length })}
          </div>
          <BadgeOverflow
            items={entity.paths}
            max={4}
            getKey={(p) => p}
            renderBadge={(p) => <TaskPathLink path={p} onOpen={onOpenFile} />}
          />
        </div>
      )}

      {canCloseEntityFromProperties(entity) && (
        <div className="border-t border-border-subtle pt-3">
          <Button
            variant="destructive-outline"
            size="xs"
            className="w-full justify-center"
            onClick={onOpenCloseDialog}
          >
            <ArchiveX className="size-3" />
            {tr("sheet.closeTaskBtn", { code: entity.code })}
          </Button>
        </div>
      )}
    </>
  );
}

function EntityPropertiesPopover({
  entity,
  onOpenSpecSheet,
  onOpenCloseDialog,
}: {
  entity: StreamEntity;
  onOpenSpecSheet: () => void;
  onOpenCloseDialog: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            title={t("sheet.propertiesAria")}
            aria-label={t("sheet.propertiesAria")}
          >
            <Info className="size-3.5" />
          </Button>
        }
      />
      <PopoverContent
        side="bottom"
        align="end"
        sideOffset={6}
        className="w-[280px] origin-top-right rounded-2xl p-4 shadow-2xl space-y-3.5 text-[12.5px] data-[starting-style]:-translate-y-1"
      >
        <EntityPropertiesContent
          entity={entity}
          onOpenSpecSheet={onOpenSpecSheet}
          onOpenCloseDialog={onOpenCloseDialog}
          onOpenFile={() => setOpen(false)}
        />
      </PopoverContent>
    </Popover>
  );
}

type EntitySheetHeaderProps = Pick<
  EntitySheetProps,
  | "entity"
  | "allEntities"
  | "diffOpen"
  | "specOpen"
  | "canClose"
  | "onOpenDiffSheet"
  | "onOpenSpecSheet"
  | "onOpenRelatedTask"
  | "onFoldSheet"
  | "onCloseSheet"
  | "onOpenCloseDialog"
> &
  Pick<EntitySheetState, "lc" | "meta" | "hasSpecOrPlan">;

/**
 * Ultra-clean single-row 48px Entity Header.
 * Never duplicates Plan/Diff launchers (those live in the unified Task Passport Card),
 * so task code + status + risk NEVER clip even in a 360px narrow side-by-side sheet.
 */
export function EntitySheetHeader({
  entity,
  allEntities,
  canClose,
  onOpenSpecSheet,
  onOpenRelatedTask,
  onFoldSheet,
  onCloseSheet,
  onOpenCloseDialog,
  lc,
  meta,
}: EntitySheetHeaderProps) {
  const tr = useT();
  const pendingQueue =
    entity.isPending && !entity.closedStatus
      ? allEntities.filter(
          (e) => e.isPending && !e.closedStatus && e.origin === "internal",
        )
      : [];
  const queueIndex = pendingQueue.findIndex((e) => e.code === entity.code);
  const showQueueStepper = pendingQueue.length >= 2 && queueIndex >= 0;

  return (
    <header className="@container/head shrink-0 flex h-11 flex-nowrap items-center justify-between gap-2 border-b border-border-subtle px-4 sm:px-5">
      <EntityHeaderIdentity entity={entity} lc={lc} meta={meta} />

      <div className="ml-auto flex items-center gap-0.5 shrink-0">
        {showQueueStepper && (
          <QueueStepper
            pendingQueue={pendingQueue}
            queueIndex={queueIndex}
            onOpenRelatedTask={onOpenRelatedTask}
          />
        )}

        {entity.number > 0 &&
          !entity.closedStatus &&
          !isProposal(entity) &&
          (entity.kind === "work" ||
            entity.kind === "review" ||
            entity.kind === "merge") && (
            <Suspense fallback={null}>
              <LazyAgentWorkspace key={entity.number} task={entity.number} />
            </Suspense>
          )}

        <EntityPropertiesPopover
          entity={entity}
          onOpenSpecSheet={onOpenSpecSheet}
          onOpenCloseDialog={onOpenCloseDialog}
        />

        {onFoldSheet && (
          <Tooltip content={tr("common.foldSheetTooltip")}>
            <Button
              variant="ghost"
              size="icon-sm"
              data-fold-trigger="true"
              aria-label={tr("common.foldSheetAria")}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onFoldSheet();
              }}
            >
              <PanelLeftClose className="size-3.5" />
            </Button>
          </Tooltip>
        )}

        {canClose && (
          <Tooltip content={tr("common.closeSheetTooltip")}>
            <Button
              variant="ghost"
              size="icon-sm"
              data-sheet-close="true"
              aria-label={tr("nav.closeSheet")}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onCloseSheet();
              }}
            >
              <X className="size-3.5" />
            </Button>
          </Tooltip>
        )}
      </div>
    </header>
  );
}

function EntityHeaderIdentity({
  entity,
  lc,
  meta,
}: Pick<EntitySheetHeaderProps, "entity" | "lc" | "meta">) {
  const levelBadge = resolvePendingLevelBadge(entity, lc);
  const showRiskChip = shouldShowHeaderRiskChip(entity);
  const metaChannel = entity.authorityTag || entity.channelLabel;
  return (
    <div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
      <CopyChip
        kind="task"
        value={entity.code}
        display={entity.code}
        className="shrink-0 rounded-lg bg-surface-subtle font-semibold text-foreground hover:bg-surface-hover"
      />
      {entity.isPending ? (
        <span
          data-header-gate-badge="true"
          title={levelBadge.title}
          className={cn(
            "inline-flex h-5 min-w-0 shrink items-center gap-1.5 rounded-md border px-1.5 py-0 text-[11px] font-medium leading-none whitespace-nowrap truncate",
            levelBadge.pillClass,
          )}
        >
          <span
            className={cn(
              "size-1.5 shrink-0 rounded-full",
              levelBadge.dotClass,
            )}
          />
          <span className="truncate">{levelBadge.text}</span>
        </span>
      ) : (
        <Status
          variant={meta.variant}
          ping={entity.runs.length > 0 && !entity.closedStatus}
          className="shrink-0 whitespace-nowrap"
        >
          {meta.label}
        </Status>
      )}
      {metaChannel && (
        <span
          data-header-meta="channel"
          className="hidden @[360px]/head:inline-flex min-w-0 items-center gap-1 truncate text-[11px] font-medium leading-none text-muted-foreground"
        >
          <span aria-hidden="true" className="text-border-strong">
            ·
          </span>
          <span className="truncate">{metaChannel}</span>
        </span>
      )}
      {(entity.sessionMode === "pair" ||
        entity.sessionMode === "wave_worker" ||
        entity.sessionMode === "quarantine_spoke") && (
        <Tooltip
          content={
            entity.sessionMode === "pair"
              ? t("sheet.sessionPairTooltip")
              : entity.sessionMode === "quarantine_spoke"
                ? t("sheet.sessionQuarantineTooltip")
                : t("sheet.sessionWaveTooltip")
          }
        >
          <span
            data-session-mode={entity.sessionMode}
            className={cn(
              "hidden @[460px]/head:inline-flex shrink-0 items-center gap-1 text-[11px] font-medium leading-none",
              entity.sessionMode === "quarantine_spoke"
                ? "text-warning-fg"
                : "text-muted-foreground",
            )}
          >
            <span aria-hidden="true" className="text-border-strong">
              ·
            </span>
            <span>
              {entity.sessionMode === "pair"
                ? "Pair"
                : entity.sessionMode === "quarantine_spoke"
                  ? t("sheet.sessionQuarantineBadge")
                  : t("sheet.sessionWaveBadge")}
            </span>
          </span>
        </Tooltip>
      )}
      {showRiskChip && (
        <div className="hidden @[380px]/head:inline-flex shrink-0">
          <RiskEvidenceChip entity={entity} />
        </div>
      )}
    </div>
  );
}
