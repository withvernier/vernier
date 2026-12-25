import * as React from "react";
import {
  Check,
  ChevronRight,
  Layers,
  ListTree,
  Loader2,
  MessageSquareQuote,
  RotateCcw,
  Sparkles,
  Trash2,
} from "lucide-react";
import { Editable } from "@/components/dice/editable";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowsView } from "@/components/ui/plan-rows-view";
import { ThreadStream } from "@/features/inbox/thread-stream";
import { hasTimeline, originalLetter } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { parsePlanRows } from "@/lib/plan-rows";
import { dedupeUnblocks, parseUnblockEntry } from "@/lib/stream-entities";
import { entityStateMeta } from "@/lib/stream-items";
import { TaskAttentionBadge } from "./task-attention-badge";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

type ConversationProps = Pick<
  EntitySheetProps,
  | "entity"
  | "isMutating"
  | "remarks"
  | "replyTargetId"
  | "onOpenRelatedTask"
  | "onSelectReplyTarget"
  | "onQuoteToReply"
  | "onUpdateRemark"
  | "onDeleteRemark"
  | "onPromoteRemarkToSpec"
  | "onOpenDiscrepancy"
  | "onVerifyQuote"
  | "onUseInPlan"
  | "onDisputeQuote"
  | "onAnswerQuestion"
  | "onDecideCritical"
  | "onOpenReturnDialog"
  | "cleanupWorktree"
  | "onCleanupWorktreeChange"
> &
  Pick<
    EntitySheetState,
    | "progress"
    | "handleVerifyMessage"
    | "handleUseMessageInPlan"
    | "handleDisputeMessage"
    | "parentEntity"
    | "childEntities"
  >;

export function EntityConversation({
  hideThread = false,
  ...props
}: ConversationProps & { hideThread?: boolean }) {
  return (
    <>
      <ConversationRemarks {...props} />
      <ConversationRelations {...props} />
      <ConversationDecision {...props} />
      {!hideThread && <ConversationThread {...props} />}
      <ConversationUnblocks {...props} />
    </>
  );
}

function ConversationRemarks({
  entity,
  remarks,
  onOpenReturnDialog,
  onUpdateRemark,
  onDeleteRemark,
  onPromoteRemarkToSpec,
}: Pick<
  ConversationProps,
  | "entity"
  | "remarks"
  | "onOpenReturnDialog"
  | "onUpdateRemark"
  | "onDeleteRemark"
  | "onPromoteRemarkToSpec"
>) {
  const t = useT();
  return (
    <>
      {/* Unified Remarks Draft (live-synced between Thread, Plan, and Diff sheets!) */}
      {remarks.length > 0 && (
        <DisclosureSection
          data-remarks-draft="true"
          tone="info"
          defaultOpen
          icon={<MessageSquareQuote className="size-3.5 text-info-fg" />}
          title={t("sheet.remarksDraftTitle", { count: remarks.length })}
          headerActions={
            entity.isPending && !entity.closedStatus ? (
              <button
                type="button"
                onClick={() => onOpenReturnDialog()}
                className="text-[11px] font-medium text-info-fg underline underline-offset-2 cursor-pointer"
              >
                {t("sheet.sendWithReturn")}
              </button>
            ) : undefined
          }
        >
          {remarks.map((rm) => (
            <div
              key={rm.id}
              data-remark-row={rm.id}
              className="px-3.5 py-2.5 space-y-1 transition-colors hover:bg-surface-subtle/35"
            >
              <div className="flex items-start justify-between gap-2">
                <span
                  className={cn(
                    "truncate text-[11px]",
                    rm.source === "code"
                      ? "font-mono text-l2-fg"
                      : "italic text-muted-foreground",
                  )}
                >
                  {rm.source === "code"
                    ? `${rm.anchor}${rm.commitSha ? ` · ${rm.commitSha.slice(0, 7)}` : ""}`
                    : `«${rm.anchor}»`}
                </span>
                <div className="flex items-center gap-1.5 shrink-0">
                  {onPromoteRemarkToSpec && (
                    <button
                      type="button"
                      onClick={() => onPromoteRemarkToSpec(rm)}
                      className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:border-l2-border hover:bg-l2-bg/50 hover:text-l2-fg transition-colors cursor-pointer"
                      title={t("sheet.promoteRemarkTooltip")}
                    >
                      <Layers className="size-2.5" />
                      <span>{t("sheet.promoteRemarkBtn")}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    aria-label={t("sheet.deleteRemarkAria")}
                    title={t("sheet.deleteRemarkAria")}
                    onClick={() => onDeleteRemark(rm.id)}
                    className="text-muted-foreground hover:text-danger-fg cursor-pointer shrink-0"
                  >
                    <Trash2 className="size-3" />
                  </button>
                </div>
              </div>
              <Editable
                value={rm.note}
                onSave={(v) => onUpdateRemark(rm.id, v)}
                className="text-[12.5px]"
              />
            </div>
          ))}
        </DisclosureSection>
      )}
    </>
  );
}

function ConversationRelations({
  parentEntity,
  childEntities,
  progress,
  onOpenRelatedTask,
}: Pick<
  ConversationProps,
  "parentEntity" | "childEntities" | "progress" | "onOpenRelatedTask"
>) {
  const t = useT();
  return (
    <>
      {/* Parent / Child Subtasks */}
      {parentEntity && (
        <button
          type="button"
          onClick={() => onOpenRelatedTask(parentEntity.code)}
          className="flex w-full items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface px-3.5 py-2 text-left transition-colors hover:border-border hover:bg-surface-subtle/45 cursor-pointer"
        >
          <div className="flex items-center gap-2 min-w-0">
            <span className="text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground shrink-0">
              {t("sheet.inGroup")}
            </span>
            <span className="font-mono text-[11.5px] font-medium text-foreground shrink-0">
              {parentEntity.code}
            </span>
            <span className="truncate text-[12.5px] text-foreground-secondary">
              {parentEntity.title}
            </span>
          </div>
          <ChevronRight className="size-3.5 text-muted-foreground shrink-0" />
        </button>
      )}

      {childEntities.length > 0 && (
        <DisclosureSection
          data-subtasks-section="true"
          variant="hairline"
          defaultOpen
          icon={<ListTree className="size-3.5" />}
          title={t("sheet.subtasks", { count: childEntities.length })}
          meta={
            progress
              ? `${progress.done}/${progress.total} (${progress.percent}%)`
              : undefined
          }
        >
          {childEntities.map((kid) => {
            const km = entityStateMeta(kid);
            return (
              <button
                key={kid.id}
                type="button"
                data-subtask-row={kid.code}
                onClick={() => onOpenRelatedTask(kid.code)}
                className="flex w-full items-center justify-between gap-2.5 py-2 text-left text-[12.5px] transition-colors hover:bg-surface-subtle/40 cursor-pointer"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <span className="font-mono text-[11.5px] font-semibold text-foreground shrink-0">
                    {kid.code}
                  </span>
                  <Status
                    variant={km.variant}
                    className="px-1.5 py-0 text-[10px] shrink-0"
                  >
                    {km.label}
                  </Status>
                  <span className="truncate text-foreground-secondary">
                    {kid.title}
                  </span>
                </div>
                <ChevronRight className="size-3.5 text-muted-foreground shrink-0" />
              </button>
            );
          })}
        </DisclosureSection>
      )}
    </>
  );
}

function hasMeaningfulCriticalValue(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  return Boolean(
    trimmed && trimmed !== "—" && trimmed !== "-" && trimmed !== "–",
  );
}

function resolveTimelineLetterId(
  entity: ConversationProps["entity"],
): number | undefined {
  const original = originalLetter(entity);
  if (original) return original.id;
  if (
    hasTimeline(entity) &&
    entity.isPending &&
    !entity.closedStatus &&
    !entity.liveRef?.merge &&
    entity.letters.length === 1 &&
    entity.origin === "internal"
  ) {
    const only = entity.letters[0];
    if (
      only &&
      !only.private &&
      !only.discrepancy &&
      (only.id === entity.liveRef?.letterId ||
        only.body.trim() === entity.markdownBody.trim())
    ) {
      return only.id;
    }
  }
  return undefined;
}

function ConversationCriticalGate({
  entity,
  isMutating,
  onDecideCritical,
  onOpenReturnDialog,
}: Pick<ConversationProps, "entity" | "isMutating" | "onDecideCritical" | "onOpenReturnDialog">) {
  const t = useT();
  const critical = entity.liveRef?.critical;
  if (!critical || !entity.inboxItem) return null;
  const hasBefore = hasMeaningfulCriticalValue(critical.before);
  const hasChange = hasMeaningfulCriticalValue(critical.change);
  const criticalReason =
    "reason" in critical && typeof critical.reason === "string"
      ? critical.reason.trim()
      : "";
  return (
    <div data-slot="critical-gate" className="space-y-3">
      <div className="text-[11px] font-semibold uppercase tracking-wider text-danger-fg">
        {critical.part
          ? t("sheet.criticalL3PartTitle", { part: critical.part })
          : t("sheet.criticalL3Title")}
      </div>
      {(hasBefore || hasChange) && (
        <div
          className={cn(
            "grid gap-2.5",
            hasBefore && hasChange && "@[480px]:grid-cols-2",
          )}
        >
          {hasBefore && (
            <div className="rounded-xl border border-border bg-surface-subtle/40 p-3 text-[12.5px]">
              <div className="mb-1 text-[10px] font-semibold uppercase text-muted-foreground">
                {t("sheet.criticalBefore")}
              </div>
              {critical.before}
            </div>
          )}
          {hasChange && (
            <div className="rounded-xl border border-warning-border bg-warning-bg/35 p-3 text-[12.5px]">
              <div className="mb-1 text-[10px] font-semibold uppercase text-warning-fg">
                {t("sheet.criticalChange")}
              </div>
              {critical.change}
            </div>
          )}
        </div>
      )}
      {criticalReason && (
        <div className="rounded-xl border border-danger-border/60 bg-danger-bg/25 p-3 text-[12.5px]">
          <MarkdownProse content={criticalReason} />
        </div>
      )}
      {!critical.verdict && (
        <div className="flex items-center gap-2">
          <Button
            variant="primary"
            size="xs"
            disabled={isMutating}
            onClick={() => onDecideCritical(entity.inboxItem!, "approve")}
          >
            <Check className="size-3.5" />
            {t("footer.allowL3")}
          </Button>
          <Button
            variant="destructive-outline"
            size="xs"
            disabled={isMutating}
            onClick={() => onOpenReturnDialog()}
          >
            <RotateCcw className="size-3.5" />
            {t("footer.forbid")}
          </Button>
        </div>
      )}
    </div>
  );
}

function ConversationDecision({
  entity,
  isMutating,
  onAnswerQuestion,
  onDecideCritical,
  onOpenReturnDialog,
}: Pick<
  ConversationProps,
  "entity" | "isMutating" | "onAnswerQuestion" | "onDecideCritical" | "onOpenReturnDialog"
>) {
  const showFallbackBody =
    !hasTimeline(entity) && entity.markdownBody && entity.letters.length === 0;
  const showCard =
    entity.isPending &&
    !entity.closedStatus &&
    (Boolean(entity.liveRef?.options?.length) ||
      Boolean(entity.liveRef?.critical) ||
      (!hasTimeline(entity) && Boolean(entity.liveRef?.merge?.mergeBlocked)) ||
      showFallbackBody);
  if (!showCard) return null;
  const fallbackPlanRows = showFallbackBody
    ? parsePlanRows(entity.markdownBody)
    : null;
  return (
    <article className="rounded-2xl border border-border bg-surface p-4 coss-panel space-y-3.5 overflow-hidden">
      {showFallbackBody &&
        (fallbackPlanRows ? (
          <PlanRowsView rows={fallbackPlanRows} />
        ) : (
          <MarkdownProse content={entity.markdownBody} />
        ))}

      <ConversationOptions
        entity={entity}
        isMutating={isMutating}
        onAnswerQuestion={onAnswerQuestion}
      />

      <ConversationCriticalGate
        entity={entity}
        isMutating={isMutating}
        onDecideCritical={onDecideCritical}
        onOpenReturnDialog={onOpenReturnDialog}
      />

      {!hasTimeline(entity) && entity.liveRef?.merge?.mergeBlocked && (
        <div className="rounded-xl border border-danger-border bg-danger-bg px-3 py-2 text-[12px] text-danger-fg">
          {entity.liveRef.merge.mergeBlocked}
        </div>
      )}
    </article>
  );
}

function ConversationOptions({
  entity,
  isMutating,
  onAnswerQuestion,
}: Pick<ConversationProps, "entity" | "isMutating" | "onAnswerQuestion">) {
  const t = useT();
  const [pendingOption, setPendingOption] = React.useState<string | null>(null);
  const submittingRef = React.useRef(false);
  const letterId = entity.liveRef?.letterId;
  const answered = Boolean(entity.liveRef?.answer);

  React.useEffect(() => {
    submittingRef.current = false;
    setPendingOption(null);
  }, [letterId, answered]);

  const handleSelectOption = (opt: string) => {
    if (submittingRef.current || isMutating || answered || !entity.inboxItem) return;
    submittingRef.current = true;
    setPendingOption(opt);
    const result: unknown = onAnswerQuestion(entity.inboxItem, opt);
    if (result && typeof (result as PromiseLike<unknown>).then === "function") {
      void Promise.resolve(result).finally(() => {
        submittingRef.current = false;
        setPendingOption(null);
      });
    } else {
      submittingRef.current = false;
      setPendingOption(null);
    }
  };

  if (!entity.liveRef?.options?.length || !entity.inboxItem) return null;
  const isDisabled = isMutating || pendingOption !== null || answered;

  return (
    <div data-slot="question-options" className="space-y-2">
      <span className="text-[11px] font-semibold uppercase tracking-wider text-l1-fg">
        {t("sheet.chooseOptionL1")}
      </span>
      <div className="grid gap-2">
        {entity.liveRef.options.map((opt, idx) => {
          const chosen = entity.liveRef?.answer === opt;
          const isSelectedPending = pendingOption === opt;
          return (
            <button
              key={opt}
              type="button"
              disabled={isDisabled}
              aria-busy={isSelectedPending || undefined}
              onClick={() => handleSelectOption(opt)}
              className={cn(
                "flex items-center justify-between gap-3 rounded-xl border px-3.5 py-2.5 text-left text-[13px] transition-all",
                isDisabled ? "cursor-not-allowed opacity-60" : "cursor-pointer",
                chosen
                  ? "border-success-border bg-success-bg text-success-fg font-medium opacity-100"
                  : isSelectedPending
                    ? "border-l1-border bg-l1-bg/50 text-foreground font-medium opacity-100"
                    : "border-border bg-surface-subtle/40 text-foreground enabled:hover:border-l1-border enabled:hover:bg-l1-bg/50",
              )}
            >
              <span className="flex items-center gap-2.5">
                <span className="inline-flex size-5 items-center justify-center rounded-md border border-border bg-surface font-mono text-[11px] text-muted-foreground">
                  {String.fromCharCode(65 + idx)}
                </span>
                <span>{opt}</span>
              </span>
              {isSelectedPending ? (
                <Loader2 className="size-4 shrink-0 animate-spin text-l1-fg" />
              ) : chosen ? (
                <Check className="size-4 shrink-0" />
              ) : null}
            </button>
          );
        })}
      </div>
    </div>
  );
}

export function ConversationThread({
  entity,
  replyTargetId,
  onSelectReplyTarget,
  onQuoteToReply,
  onOpenDiscrepancy,
  onVerifyQuote,
  onUseInPlan,
  onDisputeQuote,
  handleVerifyMessage,
  handleUseMessageInPlan,
  handleDisputeMessage,
}: Pick<
  ConversationProps,
  | "entity"
  | "replyTargetId"
  | "onSelectReplyTarget"
  | "onQuoteToReply"
  | "onOpenDiscrepancy"
  | "onVerifyQuote"
  | "onUseInPlan"
  | "onDisputeQuote"
  | "handleVerifyMessage"
  | "handleUseMessageInPlan"
  | "handleDisputeMessage"
>) {
  if (entity.kind === "group" || entity.letters.length === 0) {
    return null;
  }
  const attentionTaskId =
    entity.taskItem?.id || entity.liveRef?.taskId || entity.code;
  const isWorkThread =
    entity.origin === "internal" && (entity.taskItem?.kind ?? "work") === "work";
  return (
    <>
      {isWorkThread && attentionTaskId && (
        <TaskAttentionBadge key={attentionTaskId} taskId={attentionTaskId} />
      )}
      <ThreadStream
        timelineLetterId={resolveTimelineLetterId(entity)}
        taskCode={entity.code}
        letters={entity.letters}
        replyTargetId={replyTargetId}
        onSelectReplyTarget={onSelectReplyTarget}
        onQuoteLetter={(quote, id) => onQuoteToReply(quote, id)}
        onOpenDiscrepancy={onOpenDiscrepancy}
        onVerifyMessage={onVerifyQuote ? handleVerifyMessage : undefined}
        onUseMessageInPlan={onUseInPlan ? handleUseMessageInPlan : undefined}
        onDisputeMessage={onDisputeQuote ? handleDisputeMessage : undefined}
      />
    </>
  );
}

function ConversationUnblocks({
  entity,
  onOpenRelatedTask,
}: Pick<ConversationProps, "entity" | "onOpenRelatedTask">) {
  const t = useT();
  const unblocks = dedupeUnblocks(entity.unblocks);
  if (unblocks.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5 px-1 pt-1">
      <span className="inline-flex items-center gap-1 text-[11px] font-medium text-muted-foreground">
        <Sparkles className="size-3" /> {t("sheet.unblocksLabel")}
      </span>
      {unblocks.map((u) => {
        const { code, title } = parseUnblockEntry(u);
        return (
          <button
            key={u}
            type="button"
            disabled={!code}
            title={u}
            onClick={() => code && onOpenRelatedTask(code)}
            className="inline-flex max-w-full items-center gap-1.5 rounded-md border border-border/80 bg-surface px-2 py-0.5 text-left text-[11px] hover:border-border-strong transition-colors cursor-pointer"
          >
            {code && title ? (
              <>
                <span className="shrink-0 font-mono font-medium text-foreground">
                  {code}
                </span>
                <span className="truncate text-muted-foreground">{title}</span>
              </>
            ) : (
              <span className="truncate font-mono text-foreground">{u}</span>
            )}
          </button>
        );
      })}
    </div>
  );
}
