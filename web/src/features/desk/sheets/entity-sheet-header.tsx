import { useState } from "react";
import { TaskPathLink } from "./task-file-link";
import { Popover as BasePopover } from "@base-ui/react/popover";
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
import { cn } from "@/lib/cn";
import { RISK_COLOR } from "@/lib/color-coding";
import { t, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { AgentWorkspace } from "./agent-workspace";
import { RiskEvidenceChip } from "./sheet-labels";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

function compactLevelLabel(level: string): string | undefined {
  if (level === "L1") return t("sheet.levelBadge.L1");
  if (level === "L2") return t("sheet.levelBadge.L2");
  if (level === "L3") return t("sheet.levelBadge.L3");
  if (level === "L4") return t("sheet.levelBadge.L4");
  return undefined;
}

function isPlanReviewEntity(entity: StreamEntity): boolean {
  const state = entity.state.trim().toLowerCase();
  if (
    state === "plan_review" ||
    state === "plan_pending" ||
    state === "awaiting_plan"
  ) {
    return true;
  }
  if (
    entity.isPending &&
    entity.liveRef?.requestId &&
    !entity.liveRef?.partKey &&
    !entity.liveRef?.merge &&
    !entity.liveRef?.critical &&
    !entity.liveRef?.options?.length
  ) {
    return true;
  }
  return !entity.part && !entity.liveRef?.partKey;
}

export function resolvePendingLevelBadge(
  entity: StreamEntity,
  lc: Pick<EntitySheetState["lc"], "label" | "pill" | "dot">,
): { text: string; pillClass: string; dotClass: string } {
  if (isProposal(entity)) {
    return { text: t("stream.statusProposal"), pillClass: lc.pill, dotClass: lc.dot };
  }
  if (entity.level === "L4" && Boolean(entity.liveRef?.merge?.mergeBlocked)) {
    return {
      text: t("sheet.levelBadge.L4Blocked"),
      pillClass: "border-danger-border bg-danger-bg text-danger-fg",
      dotClass: "bg-danger-fg",
    };
  }
  if (entity.level === "L2") {
    if (isPlanReviewEntity(entity)) {
      return { text: t("sheet.levelBadge.L2Plan"), pillClass: lc.pill, dotClass: lc.dot };
    }
    const part = entity.liveRef?.partKey || entity.part;
    return {
      text: part ? t("sheet.levelBadge.L2Part", { part }) : t("sheet.levelBadge.L2"),
      pillClass: lc.pill,
      dotClass: lc.dot,
    };
  }
  return {
    text: compactLevelLabel(entity.level) ?? lc.label,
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
    <BasePopover.Root open={open} onOpenChange={setOpen}>
      <BasePopover.Trigger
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
      <BasePopover.Portal>
        <BasePopover.Positioner className="z-50" side="bottom" align="end" sideOffset={6}>
          <BasePopover.Popup className="z-50 w-[280px] origin-top-right rounded-2xl border border-border bg-surface p-4 shadow-2xl space-y-3.5 text-[12.5px] outline-none transition-[transform,opacity] duration-[170ms] ease-[var(--ease-silk)] data-[starting-style]:scale-[0.96] data-[starting-style]:opacity-0 data-[starting-style]:-translate-y-1 data-[ending-style]:scale-[0.97] data-[ending-style]:opacity-0">
            <EntityPropertiesContent
              entity={entity}
              onOpenSpecSheet={onOpenSpecSheet}
              onOpenCloseDialog={onOpenCloseDialog}
              onOpenFile={() => setOpen(false)}
            />
          </BasePopover.Popup>
        </BasePopover.Positioner>
      </BasePopover.Portal>
    </BasePopover.Root>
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
    <header className="@container/head shrink-0 flex h-[48px] flex-nowrap items-center justify-between gap-2 border-b border-border-subtle px-3.5">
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
            <AgentWorkspace key={entity.number} task={entity.number} />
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
  return (
    <div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
      <CopyChip
        kind="task"
        value={entity.code}
        display={entity.code}
        className="shrink-0 rounded-lg bg-surface-subtle font-semibold text-foreground hover:bg-surface-hover"
      />
      {entity.authorityTag ? (
        <span className="inline-flex min-w-0 truncate items-center gap-1.5 rounded-full border border-border bg-surface-subtle/75 px-2 py-0.5 text-[11px] font-medium text-foreground-secondary">
          {entity.authorityTag}
        </span>
      ) : entity.channelLabel ? (
        <span
          className={cn(
            "inline-flex min-w-0 truncate items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium text-muted-foreground",
            entity.origin === "external_ai"
              ? "border-dashed border-border-strong bg-surface-subtle/50"
              : "border-border-subtle bg-surface-subtle/60",
          )}
        >
          {entity.channelLabel}
        </span>
      ) : entity.isPending ? (
        <span
          className={cn(
            "inline-flex min-w-0 shrink items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium whitespace-nowrap truncate",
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
          ping={entity.runs.length > 0}
          className="shrink-0 whitespace-nowrap"
        >
          {meta.label}
        </Status>
      )}
      {(entity.sessionMode === "pair" ||
        entity.sessionMode === "wave_worker") && (
        <Tooltip
          content={
            entity.sessionMode === "pair"
              ? t("sheet.sessionPairTooltip")
              : t("sheet.sessionWaveTooltip")
          }
        >
          <span
            data-session-mode={entity.sessionMode}
            className="hidden @[460px]/head:inline-flex shrink-0 items-center rounded-full border border-border-subtle bg-surface-subtle/80 px-2 py-0.5 text-[10.5px] font-medium leading-4 text-foreground-secondary"
          >
            {entity.sessionMode === "pair" ? "Pair" : t("sheet.sessionWaveBadge")}
          </span>
        </Tooltip>
      )}
      <div className="hidden @[380px]/head:inline-flex shrink-0">
        <RiskEvidenceChip entity={entity} />
      </div>
    </div>
  );
}
