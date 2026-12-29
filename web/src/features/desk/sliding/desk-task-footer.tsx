import {
  ArchiveX,
  ArrowDown,
  Check,
  ChevronDown,
  GitBranch,
  GitMerge,
  Loader2,
  MessageSquare,
  RefreshCw,
  RotateCcw,
  X,
} from "lucide-react";
import { isActionabilityMergeBlocked } from "@/api/desk/actionability";
import { isMergeBlocked } from "@/api/desk/card-status";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import { canApprove } from "@/features/task-timeline/decision";
import { isProposal } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { t } from "@/lib/i18n";
import {
  ExternalEntityFooter,
  OobEntityFooter,
  RemarksToggleButton,
} from "./desk-external-footers";
import {
  approveButtonLabel,
  canUseStandardDecisionFooter,
  criticalApproveButtonLabel,
  disabledApproveTitle,
  isEntityMergeInFlight,
  mergeSplitBtnProps,
  PRIMARY_KBD_CLASS,
  primaryBtnProps,
  resolveFooterActionabilityState,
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

function CriticalDecisionButtons({
  isMutating,
  onApprove,
  onReject,
}: {
  isMutating?: boolean;
  onApprove: () => void;
  onReject: () => void;
}) {
  return (
    <>
      <Button
        {...primaryBtnProps(isMutating)}
        size="xs"
        data-critical-approve="true"
        disabled={isMutating}
        onClick={onApprove}
      >
        <Check className="size-3" />
        {criticalApproveButtonLabel()}
      </Button>
      <Button
        variant="destructive-outline"
        size="xs"
        className="border-danger-border bg-danger-bg/60 text-danger-fg hover:bg-danger-bg"
        data-critical-reject="true"
        disabled={isMutating}
        onClick={onReject}
      >
        <X className="size-3" />
        {t("footer.forbid")}
      </Button>
    </>
  );
}

function MergeCleanupSplitMenu({
  approveDisabled,
  isMerging,
  cleanupChecked,
  mergeMode,
  targetBranch,
  onToggleCleanup,
}: {
  approveDisabled: boolean;
  isMerging: boolean;
  cleanupChecked: boolean;
  mergeMode?: string;
  targetBranch: string;
  onToggleCleanup: () => void;
}) {
  const primary = mergeSplitBtnProps(approveDisabled, isMerging);
  const splitDividerClass =
    approveDisabled && !isMerging
      ? "border-l border-l-border"
      : "border-l border-l-primary-foreground/20";
  return (
    <Menu>
      <MenuTrigger
        render={
          <Button
            {...primary}
            size="xs"
            disabled={approveDisabled}
            aria-label={t("sheet.caliperCleanupWorktree")}
            data-merge-options-trigger="true"
            className={[primary.className, "rounded-l-none px-1.5 active:scale-100", splitDividerClass].filter(Boolean).join(" ")}
          >
            <ChevronDown className="size-3" />
          </Button>
        }
      />
      <MenuContent align="start" className="w-[270px]">
        <MenuItem
          role="menuitemcheckbox"
          data-merge-cleanup-worktree="true"
          aria-checked={cleanupChecked}
          closeOnClick={false}
          onClick={onToggleCleanup}
          className="items-center justify-between gap-2 py-2"
        >
          <span className="text-[12px] leading-snug text-foreground">
            {t("sheet.caliperCleanupWorktree")}
          </span>
          <span
            className={
              cleanupChecked
                ? "inline-flex size-4 shrink-0 items-center justify-center rounded border border-primary bg-primary text-primary-foreground"
                : "inline-flex size-4 shrink-0 items-center justify-center rounded border border-border bg-surface"
            }
          >
            {cleanupChecked && <Check className="size-3" />}
          </span>
        </MenuItem>
        <MenuSeparator />
        <div className="px-2.5 py-1.5 font-mono text-[10.5px] text-muted-foreground">
          {mergeMode === "fast_forward" ? "fast-forward" : "3-way"} → {targetBranch}
        </div>
      </MenuContent>
    </Menu>
  );
}

function MergeActionButton({
  approveDisabled,
  isMerging,
  isMerge,
  isFocused,
  showCleanupSplit,
  title,
  label,
  onClick,
}: {
  approveDisabled: boolean;
  isMerging: boolean;
  isMerge: boolean;
  isFocused: boolean;
  showCleanupSplit: boolean;
  title?: string;
  label: string;
  onClick: () => void;
}) {
  const approveIcon = isMerging
    ? <Loader2 className="size-3 animate-spin" />
    : isMerge
      ? <GitMerge className="size-3" />
      : <Check className="size-3" />;
  const primary = mergeSplitBtnProps(approveDisabled, isMerging);
  return (
    <Button
      {...primary}
      size="xs"
      disabled={approveDisabled}
      aria-busy={isMerging || undefined}
      data-merge-pending={isMerging ? "true" : undefined}
      title={title}
      onClick={onClick}
      className={[primary.className, showCleanupSplit ? "rounded-r-none border-r-0 active:scale-100" : ""].filter(Boolean).join(" ") || undefined}
    >
      {approveIcon}
      {label}
      {!isMerging && (
        <Kbd
          aria-hidden={!isFocused || undefined}
          variant={approveDisabled ? "default" : "inverted"}
          className={cn(
            approveDisabled ? "ml-0.5" : PRIMARY_KBD_CLASS,
            "transition-opacity",
            !isFocused && "opacity-0",
          )}
        >
          A
        </Kbd>
      )}
    </Button>
  );
}

function derivePrimaryButtonsModel(ctx: TaskActionProps) {
  const { props, state, sheetEntity } = ctx;
  const proposal = isProposal(sheetEntity);
  const optionCount = sheetEntity.liveRef?.options?.length ?? 0;
  const questionLetterId = sheetEntity.liveRef?.letterId;
  const questionLetter =
    questionLetterId !== undefined
      ? sheetEntity.letters.find((l) => l.id === questionLetterId)
      : undefined;
  const hasRecordedAnswer = Boolean(
    sheetEntity.liveRef?.answer?.trim() || questionLetter?.answer?.trim(),
  );
  const hasUnansweredOptions = optionCount > 0 && !hasRecordedAnswer;
  const criticalPending =
    sheetEntity.isPending &&
    !sheetEntity.closedStatus &&
    ((sheetEntity.liveRef?.critical && !sheetEntity.liveRef.critical.verdict) ||
      sheetEntity.level === "L3");
  const isMerge = sheetEntity.level === "L4" || sheetEntity.kind === "merge";
  const footerActionability = resolveFooterActionabilityState(
    sheetEntity,
    ctx.actionability,
    ctx.actionabilityRev,
  );
  const blockedMerge = Boolean(
    isMerge &&
      (isMergeBlocked(sheetEntity.liveRef?.merge) ||
        isActionabilityMergeBlocked(ctx.actionability)),
  );
  const canApproveEntity = canApprove(sheetEntity);
  const isMerging = isEntityMergeInFlight(sheetEntity, props);
  const approveDisabled = Boolean(
    props.isMutating ||
      isMerging ||
      !canApproveEntity ||
      footerActionability.blockedByActionability,
  );
  const showCleanupSplit =
    isMerge &&
    !blockedMerge &&
    Boolean(sheetEntity.liveRef?.merge) &&
    sheetEntity.liveRef?.merge?.canMerge !== false &&
    typeof state.isCleanupWorktree === "function" &&
    typeof state.setCleanupWorktreeByCode === "function";
  return {
    proposal,
    optionCount,
    hasRecordedAnswer,
    hasUnansweredOptions,
    criticalPending,
    isMerge,
    footerActionability,
    blockedMerge,
    canApproveEntity,
    isMerging,
    approveDisabled,
    showCleanupSplit,
    cleanupChecked: showCleanupSplit
      ? state.isCleanupWorktree(sheetEntity.code)
      : false,
    title: disabledApproveTitle(sheetEntity, ctx.actionability, ctx.actionabilityRev),
    label: approveButtonLabel(
      sheetEntity,
      proposal,
      blockedMerge,
      isMerging,
      ctx.actionability,
      ctx.actionabilityRev,
    ),
  };
}

function TaskPrimaryButtons(ctx: TaskActionProps) {
  const { props, state, pane, sheetEntity } = ctx;
  const m = derivePrimaryButtonsModel(ctx);
  if (m.criticalPending && props.onDecideCritical && sheetEntity.inboxItem) {
    const item = sheetEntity.inboxItem;
    return (
      <CriticalDecisionButtons
        isMutating={props.isMutating || m.footerActionability.blockedByActionability}
        onApprove={() => props.onDecideCritical(item, "approve")}
        onReject={() => state.setReturnTargetCode(sheetEntity.code)}
      />
    );
  }
  if (m.blockedMerge) {
    return (
      <>
        <TaskReturnButton ctx={ctx} primary proposal={m.proposal} />
        <Button variant="outline" size="xs" disabled title={m.title}>
          <GitMerge className="size-3" />
          {m.label}
        </Button>
      </>
    );
  }
  const mergeActionBtn = (
    <MergeActionButton
      approveDisabled={m.approveDisabled}
      isMerging={m.isMerging}
      isMerge={m.isMerge}
      isFocused={pane.isFocused}
      showCleanupSplit={m.showCleanupSplit}
      title={m.title}
      label={m.label}
      onClick={() => {
        if (!m.approveDisabled) state.requestApprove(sheetEntity);
      }}
    />
  );
  const primaryBtn = m.hasUnansweredOptions ? (
    <Button
      {...primaryBtnProps()}
      size="xs"
      data-question-options-jump="true"
      onClick={(e) => scrollToQuestionOptions(e.currentTarget)}
    >
      <ArrowDown className="size-3" />
      {t("footer.jumpToOptionsCount", { count: m.optionCount })}
    </Button>
  ) : m.criticalPending ? (
    <Button
      {...primaryBtnProps()}
      size="xs"
      data-critical-gate-jump="true"
      onClick={(e) => scrollToCriticalGate(e.currentTarget)}
    >
      <ArrowDown className="size-3" />{t("footer.jumpToL3")}
    </Button>
  ) : m.optionCount > 0 && m.hasRecordedAnswer && !m.canApproveEntity ? null : m.showCleanupSplit ? (
    <div className="inline-flex items-stretch">
      {mergeActionBtn}
      <MergeCleanupSplitMenu
        approveDisabled={m.approveDisabled}
        isMerging={m.isMerging}
        cleanupChecked={m.cleanupChecked}
        mergeMode={sheetEntity.liveRef?.merge?.mergeMode}
        targetBranch={sheetEntity.liveRef?.merge?.target || "main"}
        onToggleCleanup={() =>
          state.setCleanupWorktreeByCode(sheetEntity.code, !m.cleanupChecked)
        }
      />
    </div>
  ) : (
    mergeActionBtn
  );
  return (
    <>
      {primaryBtn}
      <TaskReturnButton ctx={ctx} proposal={m.proposal} />
    </>
  );
}

function TaskDecisionActions(ctx: TaskActionProps) {
  return (
    <div className="flex w-full flex-wrap items-center justify-between gap-2">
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
    </div>
  );
}

function FooterCloseButton({
  props,
  state,
  pane,
  sheetEntity,
}: TaskActionProps) {
  return (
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
  );
}

function TaskReplyActions(ctx: TaskActionProps) {
  const { state, pane, sheetEntity } = ctx;
  const canCloseNeedsPlan =
    sheetEntity.state === "needs_plan" &&
    !sheetEntity.closedStatus &&
    Boolean(sheetEntity.taskItem || sheetEntity.liveRef?.taskId);
  const quietBranch = sheetEntity.runs[0]?.branch || sheetEntity.branch;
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
          <Kbd
            aria-hidden={!pane.isFocused || undefined}
            className={cn(
              "ml-0.5 transition-opacity",
              !pane.isFocused && "opacity-0",
            )}
          >
            E
          </Kbd>
        </Button>
        {canCloseNeedsPlan && <FooterCloseButton {...ctx} />}
      </div>
      <div className="flex items-center gap-2 shrink-0 min-w-0">
        <RemarksToggleButton ctx={ctx} suffix={t("footer.remarksSuffix")} />
        {quietBranch && (
          <span
            title={quietBranch}
            className="inline-flex max-w-[180px] items-center gap-1 font-mono text-[11px] text-muted-foreground"
          >
            <GitBranch className="size-3 shrink-0 opacity-70" />
            <span className="truncate">{quietBranch}</span>
          </span>
        )}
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
    const canCloseGroup =
      !sheetEntity.closedStatus &&
      sheetEntity.state !== "evidence_complete" &&
      Boolean(sheetEntity.taskItem || sheetEntity.liveRef?.taskId);
    return (
      <>
        <span className="truncate font-mono text-[11px] text-muted-foreground">
          {gp ? t("footer.groupProgress", { done: gp.done, total: gp.total }) : t("footer.taskGroup")}
        </span>
        <div className="flex items-center gap-1.5 shrink-0">
          {canCloseGroup && <FooterCloseButton {...actionProps} />}
          <Button variant="ghost" size="xs" onClick={props.onRefresh}>
            <RefreshCw className="size-3" />
            {t("common.refresh")}
          </Button>
        </div>
      </>
    );
  }
  return canUseStandardDecisionFooter(sheetEntity, ctx.actionability) ? (
    <TaskDecisionActions {...actionProps} />
  ) : (
    <TaskReplyActions {...actionProps} />
  );
}
