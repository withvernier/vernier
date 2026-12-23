import type { Nodes } from "mdast";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import { unified } from "unified";
import {
  evaluateTakePlanDraftContext,
  extractProposalPlanDraft,
  type PlanDraftApprovalDecision,
} from "@/lib/proposal-plan-draft";
import { t } from "@/lib/i18n";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";

export type Review = StreamEntity["history"][number];

const markdownParser = unified().use(remarkParse).use(remarkGfm);

export function parseTimelineMarkdown(body: string) {
  return markdownParser.parse(body);
}

export function walkTimelineMarkdown(
  node: Nodes,
  visit: (node: Nodes) => boolean | void,
): void {
  if (visit(node) === false) return;
  if ("children" in node) {
    for (const child of node.children) walkTimelineMarkdown(child, visit);
  }
}

export function needsQuarantine(entity: StreamEntity) {
  // MAIL- also identifies ordinary proposals from internal agents.
  if (entity.taskItem || entity.liveRef?.taskId || entity.closedStatus) return false;
  return Boolean(entity.quarantined || (entity.isPending && entity.origin !== "internal"));
}

const INDENTED_CODE_FENCE_RE = /^(?: {4,}| *\t)/;

function trimEdgeBlankLines(raw: string): string {
  const stripped = raw
    .replace(/^(?:[ \t]*\r?\n)+/, "")
    .replace(/(?:\r?\n[ \t]*)+$/, "");
  return /^[ \t]*$/.test(stripped) ? "" : stripped;
}

function normalizeIndentedErrorFence(
  body: string,
  start: number,
  end: number,
  rawPayload: string,
): string {
  const slice = body.slice(start, end);
  if (!INDENTED_CODE_FENCE_RE.test(slice)) return body;
  const separator = rawPayload === "" || rawPayload.endsWith("\n") ? "" : "\n";
  return `${body.slice(0, start)}\`\`\`vrn-plan\n${rawPayload}${separator}\`\`\`${body.slice(end)}`;
}

// Exact mirror of Go's `extractProposalPlanDraft`: accepts both array and `{ rows / Rows }`
// envelope from the first top-level ```vrn-plan block. Keeps original text on error so
// MarkdownProse renders the error banner together with the raw JSON source.
export function splitProposal(body: string) {
  const extracted = extractProposalPlanDraft(body);
  if (!extracted.found || !extracted.serverBlock || !extracted.rows) {
    const text =
      extracted.found && extracted.serverBlock
        ? normalizeIndentedErrorFence(
            body,
            extracted.serverBlock.start,
            extracted.serverBlock.end,
            extracted.serverBlock.rawPayload,
          )
        : body;
    return {
      text,
      rows: null,
      error: extracted.error,
      totalServerBlocks: extracted.blocks.length,
    };
  }
  const { start, end } = extracted.serverBlock;
  const text = trimEdgeBlankLines(body.slice(0, start) + body.slice(end));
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

export function reviewLabel(review: Review, planVersion?: number) {
  const isPlan = !review.key || review.key.trim().toLowerCase() === "plan";
  const subject = !isPlan ? review.key! : t("nav.plan");
  switch (review.decision) {
    case "approve":
    case "approved":
      if (!isPlan) return t("timeline.reviewPartApproved", { subject });
      return planVersion
        ? t("timeline.reviewPlanVersionApproved", { version: planVersion })
        : t("timeline.reviewPlanApproved");
    case "return":
    case "returned":
      if (isPlan && planVersion) {
        return t("timeline.reviewPlanVersionReturned", { version: planVersion });
      }
      return t("timeline.reviewReturned", { subject });
    case "reject":
    case "rejected":
      if (isPlan && planVersion) {
        return t("timeline.reviewPlanVersionRejected", { version: planVersion });
      }
      return t("timeline.reviewRejected", { subject });
    default:
      return isPlan && planVersion
        ? `${subject} v${planVersion} · ${review.decision}`
        : `${subject} · ${review.decision}`;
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
  if (needsQuarantine(entity)) return t("timeline.stepIncomingMail");
  if (entity.isPending) {
    if (liveRef?.merge) {
      if (liveRef.merge.mergeBlocked || liveRef.merge.canMerge === false) {
        return t("timeline.stepMergeBlocked");
      }
      return liveRef.merge.canMerge
        ? t("timeline.stepMergeReady")
        : t("timeline.stepMergeCheck");
    }
    if (liveRef?.critical) return t("timeline.stepCriticalDeviation");
    if (liveRef?.options?.length || entity.kind === "question") {
      return t("timeline.stepAnswerNeeded");
    }
    if (liveRef?.requestId) {
      return liveRef.partKey
        ? t("timeline.stepPartAcceptance", { part: liveRef.partKey })
        : t("timeline.stepPlanApproval");
    }
    if (entity.kind === "merge") return t("timeline.stepAwaitingMerge");
    if (incoming) return t("timeline.stepNewProposal");
    return entityStateMeta(entity).label;
  }
  switch (state) {
    case "merged": return t("timeline.stepMerged");
    case "evidence_complete": return t("timeline.stepChecksComplete");
    case "results_due":
      return entity.runs.length
        ? t("timeline.stepInProgress")
        : t("timeline.stepAwaitingResult");
    case "checks_due": return t("timeline.stepAwaitingChecks");
    case "merge_due": return t("timeline.stepAwaitingMerge");
    default: return entityStateMeta(entity).label;
  }
}

export function hasTimeline(entity: StreamEntity) {
  return entity.kind !== "group" && entity.origin === "internal" && !needsQuarantine(entity);
}

export function originalLetter(entity: StreamEntity) {
  if (!hasTimeline(entity)) return;
  const incoming = isProposal(entity);
  const activeId = incoming ? entity.liveRef?.letterId : undefined;
  let original: StreamEntity["letters"][number] | undefined;
  for (const letter of entity.letters) {
    if (letter.parent || letter.private || letter.obsolete) continue;
    if (letter.id === activeId) return letter;
    if (letter.status !== "accepted" && !(incoming && letter.status === "pending")) continue;
    if (!original || letter.id < original.id) {
      original = letter;
    }
  }
  return original;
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
