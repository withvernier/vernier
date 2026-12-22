import type {
  DeskInboxItem,
  DeskReviewItem,
  DeskTaskItem,
} from "@/api/use-desk-data";
import {
  dedupeUnblocks,
  inferSystemArea,
  isKnowledgeMaintenanceTask,
} from "./stream-entity-labels";
import type { StreamEntity } from "./stream-items";
import { buildTaskEntity } from "./stream-task-builder";

export { dedupeUnblocks, humanStateLabel } from "./stream-entity-labels";

function buildInboxEntity(
  item: DeskInboxItem,
  matchedReview?: DeskReviewItem,
): StreamEntity {
  const numMatch = item.task.match(/\d+/);
  const num = numMatch ? Number(numMatch[0]) : 0;
  return {
    id: item.id,
    code: item.task,
    number: num,
    title: item.title,
    kind:
      item.kind === "merge"
        ? "merge"
        : item.kind === "question"
          ? "question"
          : "review",
    level: item.level,
    risk: item.risk,
    riskReason: item.riskReason,
    origin: item.origin ?? "internal",
    channelLabel: item.channelLabel,
    senderKind: item.senderKind,
    suggestedTaskId: item.suggestedTaskId,
    auditFindings: item.auditFindings,
    quarantined: item.quarantined,
    resultRisk: item.resultRisk ?? matchedReview?.resultRisk,
    systemArea:
      item.systemArea ??
      inferSystemArea(item.paths, item.liveRef?.openspec?.change),
    isKnowledgeMaintenance: isKnowledgeMaintenanceTask({
      channelLabel: item.channelLabel,
      senderKind: item.senderKind,
      sender: item.author,
      letters: item.threadLetters,
      title: item.title,
    }),
    authorityTag: item.authorityTag,
    discrepancy: item.discrepancy,
    typedEvidenceCards: item.typedEvidenceCards,
    oobCommit: item.oobCommit,
    sessionMode: item.sessionMode,
    isPending: item.status === "pending",
    state: item.status,
    unread: item.unread,
    time: item.time,
    author: item.author,
    summary: item.summary,
    branch: item.branch || "main",
    sha: item.commitSha,
    part: item.part,
    parentTaskId: null,
    supersededBy: item.supersededBy ?? null,
    paths: item.paths,
    unblocks: dedupeUnblocks(item.unblocks),
    openspecChange: item.liveRef?.openspec?.change ?? null,
    openspecFiles: item.liveRef?.openspec?.files ?? [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: item.threadLetters ?? [],
    timeline: item.timeline,
    markdownBody: item.liveRef?.markdownBody || item.body.join("\n\n"),
    liveRef: item.liveRef,
    inboxItem: item,
    reviewItem: matchedReview,
    hasConversation: true,
    hasDiff: Boolean(
      item.origin === "external_human"
        ? false
        : matchedReview || item.kind === "review" || item.kind === "merge",
    ),
  };
}

// Task-backed entities precede standalone inbox items, deduplicated by task code.
export function buildStreamEntities(
  tasks: DeskTaskItem[],
  inboxItems: DeskInboxItem[],
  liveReviews: DeskReviewItem[],
): StreamEntity[] {
  const inboxByCode = new Map<string, DeskInboxItem[]>();
  for (const item of inboxItems) {
    const list = inboxByCode.get(item.task) ?? [];
    list.push(item);
    inboxByCode.set(item.task, list);
  }

  const reviewByCode = new Map<string, DeskReviewItem>();
  for (const rev of liveReviews) {
    if (!reviewByCode.has(rev.code)) {
      reviewByCode.set(rev.code, rev);
    }
  }

  const seenCodes = new Set<string>();
  const entities: StreamEntity[] = [];

  for (const task of tasks) {
    seenCodes.add(task.code);
    entities.push(
      buildTaskEntity(
        task,
        inboxByCode.get(task.code) ?? [],
        reviewByCode.get(task.code),
      ),
    );
  }
  for (const item of inboxItems) {
    if (seenCodes.has(item.task)) continue;
    seenCodes.add(item.task);
    entities.push(buildInboxEntity(item, reviewByCode.get(item.task)));
  }

  return entities;
}
