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
import { parseTaskKey } from "./task-prefix";

export {
  dedupeUnblocks,
  humanStateLabel,
  type ParsedUnblockEntry,
  parseUnblockEntry,
} from "./stream-entity-labels";

const LEADING_TASK_KEY_RE = /^([A-Z][A-Z0-9]{1,9})-([1-9][0-9]*)\b/i;

function extractInboxTaskNumber(taskCode: string): number {
  const parsed = parseTaskKey(taskCode);
  if (parsed !== null) return parsed;
  const trimmed = taskCode.trim();
  const leading = LEADING_TASK_KEY_RE.exec(trimmed);
  if (leading?.[2]) {
    const num = Number(leading[2]);
    if (Number.isSafeInteger(num) && num > 0) return num;
  }
  const trailing = /-(\d+)$/.exec(trimmed);
  if (trailing?.[1]) return Number(trailing[1]);
  const fallback = /\d+/.exec(trimmed);
  return fallback ? Number(fallback[0]) : 0;
}

function baseReviewTaskCode(reviewCode: string): string {
  const sepIdx = reviewCode.indexOf(" · ");
  return sepIdx >= 0 ? reviewCode.slice(0, sepIdx).trim() : reviewCode.trim();
}

function matchReviewForEntity(
  candidates: DeskReviewItem[],
  primaryInbox: DeskInboxItem | undefined,
  taskCode: string,
): DeskReviewItem | undefined {
  if (candidates.length === 0) return undefined;
  const targetRequestId = primaryInbox?.liveRef?.requestId;
  const targetPart =
    primaryInbox?.liveRef?.partKey?.trim() || primaryInbox?.part?.trim();
  const partCode = targetPart ? `${taskCode} · ${targetPart}` : undefined;

  if (typeof targetRequestId === "number") {
    const exactRequest = candidates.find(
      (rev) => rev.requestId === targetRequestId,
    );
    if (exactRequest) return exactRequest;
    // Fail closed when the entity targets a specific requestId: never bind a
    // review belonging to a different request (e.g. an older approved plan).
    const unnumbered = candidates.filter((rev) => rev.requestId == null);
    if (unnumbered.length === 0) return undefined;
    if (partCode) {
      const partMatch = unnumbered.find((rev) => rev.code === partCode);
      if (partMatch) return partMatch;
    }
    return unnumbered.find((rev) => rev.code === taskCode) ?? unnumbered[0];
  }

  if (partCode) {
    const partPending = candidates.find(
      (rev) => rev.code === partCode && rev.state === "pending",
    );
    if (partPending) return partPending;
    const partMatch = candidates.find((rev) => rev.code === partCode);
    if (partMatch) return partMatch;
  }

  return (
    candidates.find((rev) => rev.state === "pending") ??
    candidates.find((rev) => rev.code === taskCode) ??
    candidates[0]
  );
}

function collectReviewCandidates(
  taskCode: string,
  taskId: string | undefined,
  reviewsByCode: Map<string, DeskReviewItem[]>,
  reviewsByTaskId: Map<string, DeskReviewItem[]>,
): DeskReviewItem[] {
  const byCode = reviewsByCode.get(taskCode) ?? [];
  const byId = taskId ? (reviewsByTaskId.get(taskId) ?? []) : [];
  if (byId.length === 0) return byCode;
  if (byCode.length === 0) return byId;
  const seen = new Set<DeskReviewItem>(byCode);
  const merged = [...byCode];
  for (const rev of byId) {
    if (!seen.has(rev)) {
      seen.add(rev);
      merged.push(rev);
    }
  }
  return merged;
}

function buildInboxEntity(
  item: DeskInboxItem,
  matchedReview?: DeskReviewItem,
): StreamEntity {
  const num = extractInboxTaskNumber(item.task);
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

  const reviewsByCode = new Map<string, DeskReviewItem[]>();
  const reviewsByTaskId = new Map<string, DeskReviewItem[]>();
  for (const rev of liveReviews) {
    const baseCode = baseReviewTaskCode(rev.code);
    const list = reviewsByCode.get(baseCode) ?? [];
    list.push(rev);
    reviewsByCode.set(baseCode, list);
    if (rev.taskId) {
      const idList = reviewsByTaskId.get(rev.taskId) ?? [];
      idList.push(rev);
      reviewsByTaskId.set(rev.taskId, idList);
    }
  }

  const seenCodes = new Set<string>();
  const entities: StreamEntity[] = [];

  for (const task of tasks) {
    seenCodes.add(task.code);
    const matchedInbox = inboxByCode.get(task.code) ?? [];
    const primaryInbox =
      matchedInbox.find((i) => i.status === "pending") ?? matchedInbox[0];
    const matchedReview = matchReviewForEntity(
      collectReviewCandidates(
        task.code,
        task.id,
        reviewsByCode,
        reviewsByTaskId,
      ),
      primaryInbox,
      task.code,
    );
    entities.push(buildTaskEntity(task, matchedInbox, matchedReview));
  }
  for (const item of inboxItems) {
    if (seenCodes.has(item.task)) continue;
    seenCodes.add(item.task);
    const matchedReview = matchReviewForEntity(
      collectReviewCandidates(
        item.task,
        item.liveRef?.taskId,
        reviewsByCode,
        reviewsByTaskId,
      ),
      item,
      item.task,
    );
    entities.push(buildInboxEntity(item, matchedReview));
  }

  return entities;
}
