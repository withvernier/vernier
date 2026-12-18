import type {
  DeskInboxItem,
  DeskTaskItem,
  DeskReviewItem,
} from "@/api/use-desk-data";
import type { DecisionLevel } from "@/lib/color-coding";
import { t } from "@/lib/i18n";
import type { DeskThreadLetter, LetterDiscrepancy } from "@/lib/thread-tree";
import type { StreamEntity } from "./stream-items";

export function dedupeUnblocks(entries: string[]): string[] {
  const byKey = new Map<string, string>();
  for (const raw of entries) {
    const entry = raw.trim();
    if (!entry) continue;
    const key = entry.match(/\bVRN-\d+\b/i)?.[0]?.toUpperCase() ?? entry;
    const prev = byKey.get(key);
    if (!prev || entry.length > prev.length) {
      byKey.set(key, entry);
    }
  }
  return Array.from(byKey.values());
}

export function humanStateLabel(
  raw?: string | null,
  fallback?: string,
): string {
  const fb = fallback ?? t("state.inProgress");
  const s = (raw || "").trim().toLowerCase();
  if (!s) return fb;
  switch (s) {
    case "evidence_complete":
    case "done":
    case "completed":
    case "merged":
      return t("state.done");
    case "needs_plan":
      return t("state.needsPlan");
    case "plan_pending":
    case "plan_review":
    case "awaiting_plan":
      return t("state.planReview");
    case "in_progress":
    case "running":
    case "active":
    case "working":
    case "results_due":
    case "result_due":
    case "awaiting_results":
    case "awaiting_result":
    case "ready":
      return t("state.inProgress");
    case "plan_approved":
      return t("state.planApproved");
    case "awaiting_merge":
    case "merge_ready":
    case "merge_pending":
    case "merge_due":
    case "ready_to_merge":
      return t("state.awaitingMerge");
    case "checks_due":
    case "awaiting_checks":
      return t("state.awaitingChecks");
    case "review":
    case "review_pending":
    case "result_pending":
    case "pending":
      return t("state.waitingDecision");
    case "approved":
    case "accepted":
      return t("state.accepted");
    case "returned":
    case "changes_requested":
      return t("state.changesRequested");
    case "cancelled":
    case "canceled":
      return t("state.cancelled");
    case "dismissed":
      return t("state.dismissed");
    case "superseded":
      return t("state.superseded");
    case "closed":
      return t("state.closed");
    case "open":
    case "new":
    case "draft":
    case "queued":
      return t("state.open");
    case "blocked":
      return t("state.blocked");
    case "failed":
    case "error":
      return t("state.error");
    default:
      if (s.includes("result")) return t("state.inProgress");
      if (s.includes("review")) return t("state.inReview");
      if (s.includes("merge")) return t("state.awaitingMerge");
      if (s.includes("plan")) return t("state.needsPlan");
      return raw || fb;
  }
}

function inferSystemArea(
  paths: string[],
  change?: string | null,
): string | undefined {
  if (change) {
    const clean = change.replace(/^openspec\/changes\//, "").split("/")[0];
    if (clean) return clean;
  }
  for (const p of paths) {
    const m = p.match(/(?:internal|openspec\/specs)\/([^/]+)/);
    if (m?.[1]) return m[1];
    if (p.startsWith("web/")) return "mail-ui";
  }
  return undefined;
}

function isKnowledgeMaintenanceTitle(title: string): boolean {
  return /обновить знания проекта/i.test(title);
}

function mergeTaskLetters(task: DeskTaskItem, matchedInbox: DeskInboxItem[]) {
  // Deduplicate letters across task + inbox items, preserving provenance & obsolete flags
  const letterMap = new Map<number, DeskThreadLetter>();
  for (const l of task.letters) letterMap.set(l.id, l);
  for (const it of matchedInbox) {
    for (const l of it.threadLetters ?? []) {
      const existing = letterMap.get(l.id);
      if (!existing) {
        letterMap.set(l.id, l);
      } else {
        letterMap.set(l.id, {
          ...existing,
          ...l,
          obsolete: Boolean(existing.obsolete || l.obsolete),
          senderKind: l.senderKind ?? existing.senderKind,
          channelLabel: l.channelLabel ?? existing.channelLabel,
          suggestedTaskId: l.suggestedTaskId ?? existing.suggestedTaskId,
          auditFindings: l.auditFindings ?? existing.auditFindings,
          quarantined:
            Boolean(existing.quarantined || l.quarantined) || undefined,
        });
      }
    }
  }
  const letters = Array.from(letterMap.values()).sort((a, b) => a.id - b.id);
  return letters;
}

function resolveTaskProvenance(
  task: DeskTaskItem,
  primaryInbox: DeskInboxItem | undefined,
  matchedInbox: DeskInboxItem[],
  matchedReview: DeskReviewItem | undefined,
  letters: DeskThreadLetter[],
) {
  const isPendingInternalDecision = Boolean(
    primaryInbox &&
      primaryInbox.status === "pending" &&
      (!primaryInbox.origin || primaryInbox.origin === "internal") &&
      (primaryInbox.kind === "merge" ||
        primaryInbox.kind === "review" ||
        primaryInbox.kind === "decision" ||
        primaryInbox.kind === "question"),
  );

  const externalInbox = isPendingInternalDecision
    ? undefined
    : ((primaryInbox?.origin && primaryInbox.origin !== "internal"
        ? primaryInbox
        : undefined) ??
      matchedInbox.find((i) => i.origin === "external_ai") ??
      matchedInbox.find((i) => i.origin === "external_human"));
  const entityOrigin: "internal" | "external_human" | "external_ai" =
    isPendingInternalDecision
      ? "internal"
      : (externalInbox?.origin ??
        primaryInbox?.origin ??
        (letters.some((l) => l.senderKind === "external_ai")
          ? "external_ai"
          : letters.some((l) => l.quarantined)
            ? "external_human"
            : "internal"));
  const entityChannelLabel =
    externalInbox?.channelLabel ??
    primaryInbox?.channelLabel ??
    matchedInbox.find((i) => i.channelLabel)?.channelLabel ??
    letters.find((l) => l.channelLabel)?.channelLabel;
  const entitySenderKind =
    externalInbox?.senderKind ??
    primaryInbox?.senderKind ??
    matchedInbox.find((i) => i.senderKind)?.senderKind ??
    letters[letters.length - 1]?.senderKind;
  const entitySuggestedTaskId =
    externalInbox?.suggestedTaskId ??
    primaryInbox?.suggestedTaskId ??
    matchedInbox.find((i) => i.suggestedTaskId)?.suggestedTaskId ??
    letters.find((l) => l.suggestedTaskId)?.suggestedTaskId;
  const entityAuditFindings = Array.from(
    new Set([
      ...(primaryInbox?.auditFindings ?? []),
      ...matchedInbox.flatMap((i) => i.auditFindings ?? []),
      ...letters.flatMap((l) => l.auditFindings ?? []),
    ]),
  );
  // Existing tasks (VRN-N) must never display the unlinked incoming-message quarantine banner.
  const entityQuarantined = false;
  const entityResultRisk =
    primaryInbox?.resultRisk ?? matchedReview?.resultRisk ?? task.resultRisk;
  const entityOobCommit =
    primaryInbox?.oobCommit ??
    matchedInbox.find((i) => i.oobCommit)?.oobCommit ??
    task.oobCommit;
  const entitySessionMode =
    task.sessionMode ??
    primaryInbox?.sessionMode ??
    matchedInbox.find((i) => i.sessionMode)?.sessionMode;
  return {
    entityOrigin,
    entityChannelLabel,
    entitySenderKind,
    entitySuggestedTaskId,
    entityAuditFindings,
    entityQuarantined,
    entityResultRisk,
    entityOobCommit,
    entitySessionMode,
  };
}

function resolveTaskContent(
  task: DeskTaskItem,
  primaryInbox: DeskInboxItem | undefined,
  matchedInbox: DeskInboxItem[],
  matchedReview: DeskReviewItem | undefined,
  letters: DeskThreadLetter[],
  entityOobCommit: StreamEntity["oobCommit"],
) {
  const isPending = primaryInbox?.status === "pending";
  const level: DecisionLevel =
    primaryInbox?.level ??
    (task.state === "needs_plan" ? "L1" : task.parts.length > 0 ? "L2" : "L1");

  const latestLetter = letters[letters.length - 1];
  const summary =
    primaryInbox?.summary ||
    latestLetter?.body.replace(/\s+/g, " ").trim().slice(0, 180) ||
    task.parts[0]?.text ||
    (task.kind === "group" ? "Группа задач проекта" : "");

  const allPaths = Array.from(
    new Set([
      ...(primaryInbox?.paths ?? []),
      ...(entityOobCommit?.files ?? []),
      ...task.parts.flatMap((p) => p.paths),
      ...(matchedReview?.paths ?? []),
    ]),
  );

  const openspecFiles =
    task.openspecFiles && task.openspecFiles.length > 0
      ? task.openspecFiles
      : (matchedReview?.openspec?.files ??
        primaryInbox?.liveRef?.openspec?.files ??
        []);

  const hasDiff = Boolean(
    matchedReview ||
      openspecFiles.length > 0 ||
      task.history.length > 0 ||
      entityOobCommit?.commitSha ||
      primaryInbox?.kind === "review" ||
      primaryInbox?.kind === "merge",
  );

  const failedInputCheck = task.inputChecks.find((c) => c.status === "failed");
  const liveDiscrepancy: LetterDiscrepancy | undefined =
    primaryInbox?.discrepancy ??
    matchedInbox.find((i) => i.discrepancy)?.discrepancy ??
    (failedInputCheck
      ? {
          summary: `Обновился вход ${failedInputCheck.part} — требуется повторная сверка`,
          targetKind: "spec",
          targetId: task.code,
          targetLabel: "Открыть план →",
        }
      : undefined);
  return {
    isPending,
    level,
    latestLetter,
    summary,
    allPaths,
    openspecFiles,
    hasDiff,
    liveDiscrepancy,
  };
}

function buildTaskDetails(
  task: DeskTaskItem,
  primaryInbox: DeskInboxItem | undefined,
  matchedReview: DeskReviewItem | undefined,
  letters: DeskThreadLetter[],
  {
    latestLetter,
    summary,
    allPaths,
    openspecFiles,
  }: ReturnType<typeof resolveTaskContent>,
): Pick<
  StreamEntity,
  | "time"
  | "author"
  | "summary"
  | "branch"
  | "sha"
  | "part"
  | "parentTaskId"
  | "supersededBy"
  | "lastActivityAt"
  | "paths"
  | "unblocks"
  | "openspecChange"
  | "openspecFiles"
  | "parts"
  | "runs"
  | "inputChecks"
  | "history"
  | "letters"
  | "timeline"
  | "markdownBody"
> {
  return {
    time:
      primaryInbox?.time ||
      latestLetter?.timeLabel ||
      task.history[0]?.at ||
      "",
    author: primaryInbox?.author || latestLetter?.sender || "Vernier",
    summary,
    branch: primaryInbox?.branch || task.branch || "main",
    sha: primaryInbox?.commitSha || matchedReview?.sha || task.history[0]?.ref,
    part: primaryInbox?.part || task.parts[0]?.key,
    parentTaskId: task.parent,
    supersededBy: task.supersededBy ?? primaryInbox?.supersededBy ?? null,
    lastActivityAt: task.lastActivityAt,
    paths: allPaths,
    unblocks: dedupeUnblocks([
      ...(primaryInbox?.unblocks ?? []),
      ...(task.unblocks ?? []),
    ]),
    openspecChange:
      task.openspecChange ?? matchedReview?.openspec?.change ?? null,
    openspecFiles,
    parts: task.parts,
    runs: task.runs,
    inputChecks: task.inputChecks,
    history: task.history,
    letters,
    timeline: primaryInbox?.timeline ?? [
      {
        label: task.kind === "group" ? "Группа" : "Задача создана",
        time: latestLetter?.timeLabel || "",
        state: "done",
      },
      {
        label: humanStateLabel(task.closedStatus || task.state, "В работе"),
        time: task.history[0]?.at || "",
        state:
          task.state === "evidence_complete" ||
          task.state === "done" ||
          Boolean(task.closedStatus)
            ? "done"
            : "current",
      },
    ],
    markdownBody:
      primaryInbox?.liveRef?.markdownBody ||
      primaryInbox?.body.join("\n\n") ||
      task.parts[0]?.body ||
      "",
  };
}

function buildTaskEntity(
  task: DeskTaskItem,
  matchedInbox: DeskInboxItem[],
  matchedReview?: DeskReviewItem,
): StreamEntity {
  // Prefer pending inbox item, then newest
  const primaryInbox =
    matchedInbox.find((i) => i.status === "pending") ?? matchedInbox[0];

  const letters = mergeTaskLetters(task, matchedInbox);
  const {
    entityOrigin,
    entityChannelLabel,
    entitySenderKind,
    entitySuggestedTaskId,
    entityAuditFindings,
    entityQuarantined,
    entityResultRisk,
    entityOobCommit,
    entitySessionMode,
  } = resolveTaskProvenance(
    task,
    primaryInbox,
    matchedInbox,
    matchedReview,
    letters,
  );
  const content = resolveTaskContent(
    task,
    primaryInbox,
    matchedInbox,
    matchedReview,
    letters,
    entityOobCommit,
  );
  const { isPending, level, allPaths, hasDiff, liveDiscrepancy } = content;
  return {
    id: task.code,
    code: task.code,
    number: task.number,
    title: primaryInbox?.title || task.title,
    kind:
      task.kind === "group"
        ? "group"
        : primaryInbox?.kind === "merge"
          ? "merge"
          : primaryInbox?.kind === "question"
            ? "question"
            : hasDiff
              ? "review"
              : "work",
    level,
    risk: primaryInbox?.risk ?? task.risk,
    riskReason:
      primaryInbox?.riskReason ||
      (letters.length > 0
        ? `Тред из ${letters.length} сообщ.`
        : `Состояние: ${task.state}`),
    origin: entityOrigin,
    channelLabel: entityChannelLabel,
    senderKind: entitySenderKind,
    suggestedTaskId: entitySuggestedTaskId,
    auditFindings:
      entityAuditFindings.length > 0 ? entityAuditFindings : undefined,
    quarantined: entityQuarantined || undefined,
    resultRisk: entityResultRisk,
    systemArea:
      primaryInbox?.systemArea ??
      inferSystemArea(
        allPaths,
        task.openspecChange ?? matchedReview?.openspec?.change,
      ),
    isKnowledgeMaintenance: isKnowledgeMaintenanceTitle(
      primaryInbox?.title || task.title,
    ),
    authorityTag: primaryInbox?.authorityTag,
    discrepancy: liveDiscrepancy,
    typedEvidenceCards: primaryInbox?.typedEvidenceCards,
    oobCommit: entityOobCommit,
    sessionMode: entitySessionMode,
    isPending,
    state: task.state,
    closedStatus: task.closedStatus,
    closedReason: task.closedReason,
    verdict: task.verdict,
    unread: Boolean(primaryInbox?.unread),
    ...buildTaskDetails(task, primaryInbox, matchedReview, letters, content),
    liveRef: primaryInbox?.liveRef,
    inboxItem: primaryInbox,
    taskItem: task,
    reviewItem: matchedReview,
    hasConversation: letters.length > 0 || Boolean(primaryInbox),
    hasDiff,
  };
}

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
    isKnowledgeMaintenance: isKnowledgeMaintenanceTitle(item.title),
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
  // Also include any standalone inbox items not backed by a task (e.g., combined merges)
  for (const item of inboxItems) {
    if (seenCodes.has(item.task)) continue;
    seenCodes.add(item.task);
    entities.push(buildInboxEntity(item, reviewByCode.get(item.task)));
  }

  return entities;
}
