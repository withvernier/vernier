import {
  getActionabilityReasonCode,
  isActionabilityMergeBlocked,
  type TaskActionability,
} from "@/api/desk/actionability";
import {
  isMergeBlocked,
  mergeBlockedReason,
  type NextStepView,
  shouldDisplayPartKey,
} from "@/api/desk/card-status";
import { isProposal } from "@/features/task-timeline/timeline";
import { t } from "@/lib/i18n";
import { isPlanReviewEntity, type StreamEntity } from "@/lib/stream-items";

export type StreamRowVariant =
  | "waiting"
  | "external"
  | "work"
  | "maintenance"
  | "recent"
  | "archive";

const MERGE_DUE_STATES = new Set([
  "merge_due",
  "awaiting_merge",
  "merge_ready",
  "merge_pending",
  "ready_to_merge",
]);

const MERGE_BLOCKED_REASON_CODES = new Set([
  "merge_blocked",
  "blocked",
  "dependency_blocked",
  "waiting_dependency",
  "parent_incomplete",
]);

export function hasQuestionDecision(item: StreamEntity): boolean {
  return (
    item.kind === "question" ||
    item.inboxItem?.kind === "question" ||
    Boolean(item.liveRef?.options?.length) ||
    item.letters.some(
      (l) => !l.obsolete && Boolean(l.options?.length) && !l.answer,
    )
  );
}

/**
 * Returns true when an entity is in the merge stage, even if `level !== "L4"`
 * and `liveRef?.merge` is absent (for example, while an upstream parent task is incomplete).
 */
export function isMergeDueRow(
  item: StreamEntity,
  actionability?: TaskActionability,
): boolean {
  const itemState = item.state.trim().toLowerCase();
  const phase = actionability?.phase?.trim().toLowerCase() ?? "";
  return (
    item.level === "L4" ||
    item.kind === "merge" ||
    MERGE_DUE_STATES.has(itemState) ||
    phase === "merge_due"
  );
}

function hasMergeWarnings(item: StreamEntity): boolean {
  return Boolean(item.liveRef?.merge?.warnings?.some((w) => w.trim().length > 0));
}

export function isBlockedMergeRow(
  item: StreamEntity,
  variant: StreamRowVariant,
  actionability?: TaskActionability,
): boolean {
  if (isActionabilityMergeBlocked(actionability)) return true;
  if (variant !== "waiting" || !isMergeDueRow(item, actionability)) {
    return false;
  }
  if (isMergeBlocked(item.liveRef?.merge) || hasMergeWarnings(item)) {
    return true;
  }
  if (!item.liveRef?.merge && actionability) {
    const reasonCode = getActionabilityReasonCode(actionability);
    if (
      MERGE_BLOCKED_REASON_CODES.has(reasonCode) ||
      Boolean(actionability.blocked_by_task?.trim()) ||
      Boolean(actionability.blocked_hint?.trim())
    ) {
      return true;
    }
  }
  return false;
}

export function resolveMergeBlockedAlarmReason(
  item: StreamEntity,
  isBlockedMerge: boolean,
  nextStep: NextStepView,
  actionability?: TaskActionability,
): string | null {
  if (!isBlockedMerge) {
    return item.liveRef?.merge?.mergeBlocked?.trim() || null;
  }
  const warning = item.liveRef?.merge?.warnings?.find((w) => w.trim().length > 0)?.trim();
  return (
    mergeBlockedReason(item.liveRef?.merge) ??
    warning ??
    actionability?.blocked_hint?.trim() ??
    nextStep.stopReason ??
    actionability?.explanation?.trim() ??
    null
  );
}

export function resolveRowStatusText(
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
    if (isMergeDueRow(item, actionability)) return t("stream.statusMerge");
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
