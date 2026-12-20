import {
  ArchiveX,
  ArrowDown,
  Check,
  GitMerge,
  Loader2,
  MessageSquare,
  RefreshCw,
  RotateCcw,
  X,
} from "lucide-react";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { canApprove } from "@/features/task-timeline/decision";
import { isProposal } from "@/features/task-timeline/timeline";
import { t } from "@/lib/i18n";
import { entityStateMeta } from "@/lib/stream-items";
import {
  ExternalEntityFooter,
  OobEntityFooter,
  RemarksToggleButton,
} from "./desk-external-footers";
import {
  approveButtonLabel,
  canUseStandardDecisionFooter,
  disabledApproveTitle,
  PRIMARY_KBD_CLASS,
  primaryBtnProps,
  scrollToCriticalGate,
  scrollToQuestionOptions,
  type TaskActionProps,
  type TaskFooterProps,
} from "./desk-task-footer-logic";

export {
  canUseStandardDecisionFooter,
  disabledApproveTitle,
  notifyOobDriftOutcome,
  scrollToCriticalGate,
  scrollToQuestionOptions,
} from "./desk-task-footer-logic";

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
