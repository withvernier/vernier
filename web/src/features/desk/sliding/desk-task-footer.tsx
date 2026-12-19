import {
  ArchiveX,
  ArrowDown,
  Check,
  FileCode2,
  GitMerge,
  Layers,
  Loader2,
  MessageSquare,
  MessageSquareQuote,
  Plus,
  RefreshCw,
  RotateCcw,
  X,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { deskFetch } from "@/api/mutator";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { canApprove } from "@/features/task-timeline/decision";
import { isProposal, needsQuarantine } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { t } from "@/lib/i18n";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskPaneActionProps, DeskPaneProps } from "./pane-props";
import type { SlidingDeskState } from "./use-sliding-desk";

type TaskFooterProps = {
  props: SlidingDeskProps;
  state: SlidingDeskState;
  pane: DeskPaneProps;
  actions: DeskPaneActionProps;
};

type TaskActionProps = TaskFooterProps & { sheetEntity: StreamEntity };

const PRIMARY_CTA_CLASS =
  "border-primary bg-primary text-primary-foreground shadow-[0_1px_0_oklch(0_0_0/8%)] hover:border-primary-hover hover:bg-primary-hover dark:border-primary dark:bg-primary dark:text-primary-foreground dark:hover:border-primary-hover dark:hover:bg-primary-hover";
const PRIMARY_KBD_CLASS =
  "ml-0.5 border-primary-foreground/25 bg-primary-foreground/15 text-primary-foreground dark:border-primary-foreground/25 dark:bg-primary-foreground/15 dark:text-primary-foreground";

function primaryBtnProps(disabled?: boolean) {
  return {
    variant: (disabled ? "outline" : "primary") as "outline" | "primary",
    className: disabled ? undefined : PRIMARY_CTA_CLASS,
  };
}

function RemarksToggleButton({
  ctx: { state, pane, actions },
  suffix,
}: {
  ctx: TaskActionProps;
  suffix?: string;
}) {
  const count = actions.sheetRemarks.length;
  if (count === 0) return null;
  const id = pane.sheet.id;
  return (
    <Button
      variant={state.remarksSheetId === id ? "secondary" : "outline"}
      size="xs"
      onClick={() => state.setRemarksSheetId((c) => (c === id ? null : id))}
      className="border-info-border bg-info-bg/70 text-info-fg hover:bg-info-bg"
    >
      <MessageSquareQuote className="size-3" />
      {suffix ? `${count} ${suffix}` : count}
    </Button>
  );
}

function ExternalFooterRight(ctx: TaskActionProps) {
  const { state, pane, actions, sheetEntity } = ctx;
  return (
    <div className="flex items-center gap-1.5 shrink-0">
      <RemarksToggleButton ctx={ctx} />
      {sheetEntity.discrepancy && !actions.diffAlreadyOpen && (
        <Button
          variant="ghost"
          size="xs"
          onClick={() =>
            state.handleOpenDiscrepancy(sheetEntity.discrepancy!, pane.sheet.id)
          }
        >
          <FileCode2 className="size-3 text-danger-fg" />
          {t("footer.code")}
        </Button>
      )}
    </div>
  );
}

export function notifyOobDriftOutcome(
  reflexionOk: boolean | null | undefined,
  notifier: Pick<typeof toast, "success" | "warning"> = toast,
): "verified" | "drift" | "unverified" {
  if (reflexionOk === false) {
    notifier.warning(t("footer.oobDriftFound"));
    return "drift";
  }
  if (reflexionOk === true) {
    notifier.success(t("footer.oobDriftVerified"));
    return "verified";
  }
  notifier.warning(t("footer.oobDriftUnverified"));
  return "unverified";
}

function OobEntityFooter(ctx: TaskActionProps) {
  const { props, state, sheetEntity } = ctx;
  const [driftChecking, setDriftChecking] = React.useState(false);
  const [pendingAction, setPendingAction] = React.useState<
    "take" | "dismiss" | null
  >(null);
  const oob = sheetEntity.oobCommit!;
  const busy =
    Boolean(props.isMutating) || driftChecking || pendingAction !== null;

  const handleCheckDrift = async () => {
    if (busy) return;
    setDriftChecking(true);
    try {
      const res = await deskFetch<{ reflexion_ok?: boolean | null }>(
        `/api/oob/${oob.id}/check-drift`,
        { method: "POST" },
      );
      props.onRefresh();
      notifyOobDriftOutcome(res?.reflexion_ok);
    } catch (err) {
      toast.error(t("footer.oobDriftError"), {
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setDriftChecking(false);
    }
  };

  const runQuarantine = async (action: "take" | "dismiss") => {
    if (busy) return;
    setPendingAction(action);
    try {
      await state.handleQuarantineAction(sheetEntity, action);
    } finally {
      setPendingAction(null);
    }
  };

  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <Button
          variant="outline"
          size="xs"
          data-oob-footer-check-drift="true"
          disabled={busy}
          onClick={() => void handleCheckDrift()}
        >
          <RefreshCw
            className={cn("size-3", driftChecking && "animate-spin")}
          />
          {driftChecking ? t("footer.checkingDrift") : t("footer.checkDrift")}
        </Button>
        {sheetEntity.quarantined && (
          <>
            <Button
              variant="secondary"
              size="xs"
              data-oob-footer-create-task="true"
              disabled={busy}
              onClick={() => void runQuarantine("take")}
            >
              <Plus className="size-3" />
              {t("footer.createTask")}
            </Button>
            <Button
              variant="ghost"
              size="xs"
              data-oob-footer-dismiss="true"
              disabled={busy}
              onClick={() => void runQuarantine("dismiss")}
              className="text-muted-foreground hover:text-foreground"
            >
              <Check className="size-3" />
              {t("footer.dismissDiscrepancy")}
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}

function ExternalEntityFooter(ctx: TaskActionProps) {
  const { state, pane, sheetEntity } = ctx;
  const sheetId = pane.sheet.id;
  const disc = sheetEntity.discrepancy;
  const applyToPlan = (body: string, kind: "plan" | "openspec") => {
    state.handleUseInPlan(sheetEntity, body, kind);
    state.setRemarksSheetId(sheetId);
  };
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        {disc ? (
          <>
            <Button
              {...primaryBtnProps()}
              size="xs"
              onClick={() => applyToPlan(disc.summary, "plan")}
            >
              <Plus className="size-3" />{t("footer.toTaskFixHere")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => {
                state.setReplyTextFor(
                  sheetEntity.code,
                  t("footer.disputeReplyTemplate", { ref: disc.codeRef ?? disc.summary }),
                );
                state.openComposerFor(sheetId);
              }}
            >
              {t("footer.disputeWithCode")}
            </Button>
          </>
        ) : (
          <>
            <Button
              {...primaryBtnProps()}
              size="xs"
              onClick={() =>
                applyToPlan(
                  sheetEntity.letters[0]?.body || sheetEntity.title,
                  "openspec",
                )
              }
            >
              <Layers className="size-3" />{t("footer.toPlanOpenSpec")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => state.openComposerFor(sheetId)}
            >
              <MessageSquare className="size-3" />
              {t("sheet.reply")}
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}

export function canUseStandardDecisionFooter(
  entity: StreamEntity | undefined,
): boolean {
  if (!entity?.isPending || !entity.inboxItem || entity.closedStatus)
    return false;
  if (entity.kind === "group") return false;
  const isPendingMerge = entity.inboxItem.kind === "merge" && entity.isPending;
  if (entity.oobCommit && !isPendingMerge) return false;
  const isExternal =
    entity.origin === "external_human" || entity.origin === "external_ai";
  return !isExternal || isPendingMerge;
}

function scrollToSheetSlot(el: HTMLElement | null, slot: string): boolean {
  if (!el) return false;
  const sel = `[data-slot="${slot}"]`;
  let target =
    el.closest?.("[data-sheet-id]")?.querySelector<HTMLElement>(sel) ?? null;
  for (let p = el.parentElement; !target && p; p = p.parentElement) {
    target = p.querySelector<HTMLElement>(sel);
  }
  if (!target) return false;
  target.scrollIntoView?.({ behavior: "smooth", block: "center" });
  const btn =
    target.querySelector<HTMLButtonElement>("button:not(:disabled)") ??
    target.querySelector<HTMLButtonElement>("button");
  btn?.focus?.({ preventScroll: true });
  return true;
}

export const scrollToQuestionOptions = (el: HTMLElement | null) =>
  scrollToSheetSlot(el, "question-options");

export const scrollToCriticalGate = (el: HTMLElement | null) =>
  scrollToSheetSlot(el, "critical-gate");

const PLAN_REVIEW_STATES = new Set([
  "plan_review",
  "plan_pending",
  "awaiting_plan",
]);

function isPlanReviewEntity(entity: StreamEntity): boolean {
  if (PLAN_REVIEW_STATES.has(entity.state.trim().toLowerCase())) return true;
  const r = entity.liveRef;
  if (
    entity.isPending &&
    r?.requestId &&
    !r.partKey &&
    !r.merge &&
    !r.critical &&
    !r.options?.length
  )
    return true;
  return !entity.part && !r?.partKey;
}

function approveButtonLabel(
  entity: StreamEntity,
  proposal: boolean,
  blockedMerge: boolean,
  isMerging: boolean,
): string {
  if (entity.kind === "merge" || entity.level === "L4") {
    if (blockedMerge) return t("footer.mergeBlocked");
    return isMerging ? t("footer.merging") : t("footer.merge");
  }
  if (proposal) return t("footer.acceptProposal");
  if (entity.level !== "L2") return t("sheet.approve");
  if (isPlanReviewEntity(entity)) return t("sheet.approvePlan");
  const part = entity.liveRef?.partKey || entity.part;
  return part ? t("footer.acceptPart", { part }) : t("sheet.approve");
}

export function disabledApproveTitle(entity: StreamEntity): string | undefined {
  if (canApprove(entity)) return undefined;
  const merge = entity.liveRef?.merge;
  if (
    entity.kind === "merge" &&
    (merge?.canMerge === false || merge?.mergeBlocked)
  ) {
    return merge?.mergeBlocked || t("footer.mergeUnavailable");
  }
  if (needsQuarantine(entity)) return t("footer.quarantineRequired");
  if (entity.liveRef?.critical) return t("footer.criticalDecisionAbove");
  return merge?.mergeBlocked || t("footer.approveUnavailable");
}

function TaskReturnButton({
  ctx: { props, state, actions, sheetEntity },
  primary,
  proposal,
}: {
  ctx: TaskActionProps;
  primary?: boolean;
  proposal: boolean;
}) {
  const count = actions.sheetRemarks.length;
  return (
    <Button
      {...(primary
        ? primaryBtnProps(props.isMutating)
        : { variant: "outline" as const })}
      size="xs"
      data-return-primary={primary ? "true" : undefined}
      disabled={props.isMutating}
      onClick={() => state.setReturnTargetCode(sheetEntity.code)}
    >
      <RotateCcw className="size-3" />
      {proposal ? t("footer.reject") : t("sheet.returnForRevision")}
      {count > 0 && (
        <span className="rounded-full bg-info-bg px-1 font-mono text-[10px] text-info-fg">
          {count}
        </span>
      )}
    </Button>
  );
}

function TaskPrimaryButtons(ctx: TaskActionProps) {
  const { props, state, pane, sheetEntity } = ctx;
  const proposal = isProposal(sheetEntity);
  const optionCount = sheetEntity.liveRef?.options?.length ?? 0;
  const criticalPending =
    sheetEntity.isPending &&
    !sheetEntity.closedStatus &&
    ((sheetEntity.liveRef?.critical && !sheetEntity.liveRef.critical.verdict) ||
      sheetEntity.level === "L3");
  const isMerge = sheetEntity.level === "L4" || sheetEntity.kind === "merge";
  const blockedMerge = Boolean(isMerge && sheetEntity.liveRef?.merge?.mergeBlocked);
  if (criticalPending && props.onDecideCritical && sheetEntity.inboxItem) {
    const item = sheetEntity.inboxItem;
    return (
      <>
        <Button
          {...primaryBtnProps(props.isMutating)}
          size="xs"
          data-critical-approve="true"
          disabled={props.isMutating}
          onClick={() => props.onDecideCritical(item, "approve")}
        >
          <Check className="size-3" />
          {t("footer.allowL3")}
        </Button>
        <Button
          variant="destructive-outline"
          size="xs"
          className="border-danger-border bg-danger-bg/60 text-danger-fg hover:bg-danger-bg"
          data-critical-reject="true"
          disabled={props.isMutating}
          onClick={() => state.setReturnTargetCode(sheetEntity.code)}
        >
          <X className="size-3" />
          {t("footer.forbid")}
        </Button>
      </>
    );
  }
  const canApproveEntity = canApprove(sheetEntity);
  const isMerging = Boolean(isMerge && !blockedMerge && props.isMutating && canApproveEntity);
  const title = disabledApproveTitle(sheetEntity);
  const label = approveButtonLabel(sheetEntity, proposal, blockedMerge, isMerging);
  if (blockedMerge) {
    return (
      <>
        <TaskReturnButton ctx={ctx} primary proposal={proposal} />
        <Button variant="outline" size="xs" disabled title={title}>
          <GitMerge className="size-3" />
          {label}
        </Button>
      </>
    );
  }
  const approveDisabled = props.isMutating || !canApproveEntity;
  const approveIcon = isMerging
    ? <Loader2 className="size-3 animate-spin" />
    : isMerge
      ? <GitMerge className="size-3" />
      : <Check className="size-3" />;
  const primaryBtn =
    optionCount > 0 ? (
      <Button
        {...primaryBtnProps()}
        size="xs"
        data-question-options-jump="true"
        onClick={(e) => scrollToQuestionOptions(e.currentTarget)}
      >
        <ArrowDown className="size-3" />
        {t("footer.jumpToOptionsCount", { count: optionCount })}
      </Button>
    ) : criticalPending ? (
      <Button
        {...primaryBtnProps()}
        size="xs"
        data-critical-gate-jump="true"
        onClick={(e) => scrollToCriticalGate(e.currentTarget)}
      >
        <ArrowDown className="size-3" />{t("footer.jumpToL3")}
      </Button>
    ) : (
      <Button
        {...primaryBtnProps(approveDisabled)}
        size="xs"
        disabled={approveDisabled}
        aria-busy={isMerging || undefined}
        data-merge-pending={isMerging ? "true" : undefined}
        title={title}
        onClick={() => state.requestApprove(sheetEntity)}
      >
        {approveIcon}
        {label}
        {pane.isFocused && !isMerging && (
          <Kbd
            variant={approveDisabled ? "default" : "inverted"}
            className={approveDisabled ? "ml-0.5" : PRIMARY_KBD_CLASS}
          >
            A
          </Kbd>
        )}
      </Button>
    );
  return (
    <>
      {primaryBtn}
      <TaskReturnButton ctx={ctx} proposal={proposal} />
    </>
  );
}

function TaskDecisionActions(ctx: TaskActionProps) {
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <TaskPrimaryButtons {...ctx} />
      </div>
      <div className="flex items-center gap-1 shrink-0">
        <Button
          variant="ghost"
          size="xs"
          onClick={() => ctx.state.openComposerFor(ctx.pane.sheet.id)}
        >
          <MessageSquare className="size-3" />
          {t("sheet.reply")}
        </Button>
        <RemarksToggleButton ctx={ctx} />
      </div>
    </>
  );
}

function TaskReplyActions(ctx: TaskActionProps) {
  const { props, state, pane, sheetEntity } = ctx;
  const meta = entityStateMeta(sheetEntity);
  const canCloseNeedsPlan =
    sheetEntity.state === "needs_plan" &&
    !sheetEntity.closedStatus &&
    Boolean(sheetEntity.taskItem || sheetEntity.liveRef?.taskId);
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <Button
          variant="outline"
          size="xs"
          onClick={() => state.openComposerFor(pane.sheet.id)}
        >
          <MessageSquare className="size-3" />
          {t("sheet.reply")}
          {pane.isFocused && <Kbd className="ml-0.5">E</Kbd>}
        </Button>
        {canCloseNeedsPlan && (
          <Button
            variant="outline"
            size="xs"
            data-close-task-footer="true"
            disabled={props.isMutating}
            onClick={() => {
              props.onFocusSheet(pane.sheet.id);
              state.setCloseTargetCode(sheetEntity.code);
            }}
            className="text-muted-foreground hover:border-danger-border hover:text-danger-fg"
          >
            <ArchiveX className="size-3" />
            {t("common.close")}
          </Button>
        )}
      </div>
      <div className="flex items-center gap-1.5 shrink-0">
        <RemarksToggleButton ctx={ctx} suffix={t("footer.remarksSuffix")} />
        <Status
          variant={meta.variant}
          ping={sheetEntity.runs.length > 0}
          className="text-[10.5px]"
        >
          {meta.label}
        </Status>
      </div>
    </>
  );
}

export function DeskTaskFooter(ctx: TaskFooterProps) {
  const { props, pane, actions } = ctx;
  const { sheet, sheetEntity } = pane;
  if (sheet.kind !== "entity" || !sheetEntity) return null;
  const actionProps: TaskActionProps = { ...ctx, sheetEntity };
  const isPendingMerge =
    sheetEntity.inboxItem?.kind === "merge" && sheetEntity.isPending;
  if (sheetEntity.oobCommit && !isPendingMerge)
    return <OobEntityFooter {...actionProps} />;
  if (
    (sheetEntity.origin === "external_human" ||
      sheetEntity.origin === "external_ai") &&
    !isPendingMerge
  ) {
    return <ExternalEntityFooter {...actionProps} />;
  }
  if (sheetEntity.kind === "group") {
    const gp = actions.groupProg;
    return (
      <>
        <span className="truncate font-mono text-[11px] text-muted-foreground">
          {gp ? t("footer.groupProgress", { done: gp.done, total: gp.total }) : t("footer.taskGroup")}
        </span>
        <Button variant="ghost" size="xs" onClick={props.onRefresh}>
          <RefreshCw className="size-3" />
          {t("common.refresh")}
        </Button>
      </>
    );
  }
  return canUseStandardDecisionFooter(sheetEntity) ? (
    <TaskDecisionActions {...actionProps} />
  ) : (
    <TaskReplyActions {...actionProps} />
  );
}
