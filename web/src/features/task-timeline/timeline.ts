import {
  evaluateTakePlanDraftContext,
  extractProposalPlanDraft,
  type PlanDraftApprovalDecision,
} from "@/lib/proposal-plan-draft";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";

export type Review = StreamEntity["history"][number];

export function needsQuarantine(entity: StreamEntity) {
  // MAIL- also identifies ordinary proposals from internal agents.
  if (entity.taskItem || entity.liveRef?.taskId || entity.closedStatus) return false;
  return Boolean(entity.quarantined || (entity.isPending && entity.origin !== "internal"));
}

// Exact mirror of Go's `extractProposalPlanDraft`: accepts both array and `{ rows / Rows }`
// envelope from the first top-level ```vrn-plan block. Keeps original text on error so
// MarkdownProse renders the error banner together with the raw JSON source.
export function splitProposal(body: string) {
  const extracted = extractProposalPlanDraft(body);
  if (!extracted.found || !extracted.serverBlock || !extracted.rows) {
    return {
      text: body,
      rows: null,
      error: extracted.error,
      totalServerBlocks: extracted.blocks.length,
    };
  }
  const { start, end } = extracted.serverBlock;
  const text = (body.slice(0, start) + body.slice(end)).trim();
  return {
    text,
    rows: extracted.rows,
    error: null,
    totalServerBlocks: extracted.blocks.length,
  };
}

export function proposalPlanApproval(entity: StreamEntity): PlanDraftApprovalDecision {
  const ref = entity.liveRef;
  const targetLetter =
    (ref?.letterId ? entity.letters.find((l) => l.id === ref.letterId) : undefined) ??
    originalLetter(entity);
  return evaluateTakePlanDraftContext({
    isPendingTake: isProposal(entity) && Boolean(targetLetter),
    group: entity.kind === "group",
    private: targetLetter?.private,
    imported: targetLetter?.imported,
    quarantined: needsQuarantine(entity) || targetLetter?.quarantined,
    provenance: targetLetter?.provenance,
  });
}

export function reviewLabel(review: Review) {
  const subject = review.key || "План";
  switch (review.decision) {
    case "approve":
    case "approved":
      return review.key ? `Принята часть ${subject}` : "План утверждён";
    case "return":
    case "returned":
      return `${subject} · на доработку`;
    case "reject":
    case "rejected":
      return `${subject} · отклонено`;
    default:
      return `${subject} · ${review.decision}`;
  }
}

export function isProposal(entity: StreamEntity) {
  const ref = entity.liveRef;
  return entity.isPending && !entity.closedStatus && !entity.taskItem && !ref?.taskId
    && !needsQuarantine(entity) && entity.origin === "internal"
    && !ref?.requestId && !ref?.critical && !ref?.options?.length && !ref?.merge
    && entity.kind !== "question" && entity.kind !== "merge" && Boolean(ref?.letterId);
}

function currentStep(entity: StreamEntity, incoming: boolean) {
  const { liveRef, state } = entity;
  if (entity.closedStatus) return entityStateMeta(entity).label;
  if (needsQuarantine(entity)) return "Входящее сообщение";
  if (entity.isPending) {
    if (liveRef?.merge) {
      if (liveRef.merge.mergeBlocked || liveRef.merge.canMerge === false) return "Слияние заблокировано";
      return liveRef.merge.canMerge ? "Готово к слиянию" : "Проверка слияния";
    }
    if (liveRef?.critical) return "Критичное отклонение";
    if (liveRef?.options?.length || entity.kind === "question") return "Нужен ответ";
    if (liveRef?.requestId) {
      return liveRef.partKey ? `Приёмка ${liveRef.partKey}` : "План на согласовании";
    }
    if (entity.kind === "merge") return "Ожидает слияния";
    if (incoming) return "Новое предложение";
    return entityStateMeta(entity).label;
  }
  switch (state) {
    case "merged": return "Слияние выполнено";
    case "evidence_complete": return "Проверки завершены";
    case "results_due": return entity.runs.length ? "В работе" : "Ожидается результат";
    case "checks_due": return "Ожидаются проверки";
    case "merge_due": return "Ожидает слияния";
    default: return entityStateMeta(entity).label;
  }
}

export function hasTimeline(entity: StreamEntity) {
  return entity.kind !== "group" && entity.origin === "internal" && !needsQuarantine(entity);
}

export function originalLetter(entity: StreamEntity) {
  if (!hasTimeline(entity)) return;
  return entity.letters.find(l => !l.parent && !l.private && !l.obsolete &&
    (l.status === "accepted" || isProposal(entity)));
}

export function buildTimeline(entity: StreamEntity) {
  const { liveRef } = entity;
  const source = originalLetter(entity);
  const incoming = isProposal(entity);
  const step = currentStep(entity, incoming);
  const isMergeGate = Boolean(liveRef?.merge) || entity.kind === "merge";
  const pendingReviewId = isMergeGate ? undefined : liveRef?.requestId;
  const reviews = entity.history
    .filter(r => r.decision && r.id !== pendingReviewId)
    .sort((a, b) => a.id - b.id);
  const previous = pendingReviewId && liveRef?.partKey
    ? reviews.filter(r => r.key === liveRef.partKey)
    : [];
  const last = previous.at(-1);
  const returned = last && ["return", "returned"].includes(last.decision) ? last : undefined;
  return {
    title: entity.taskItem?.title || entity.title,
    source,
    incoming,
    step,
    reviews,
    returned,
    version: pendingReviewId && liveRef?.partKey ? previous.length + 1 : null,
  };
}
