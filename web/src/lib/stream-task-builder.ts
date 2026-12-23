import type {
  DeskInboxItem,
  DeskReviewItem,
  DeskTaskItem,
} from "@/api/use-desk-data";
import type { DecisionLevel } from "@/lib/color-coding";
import { getLocale, type Locale, t } from "@/lib/i18n";
import type { DeskThreadLetter, LetterDiscrepancy } from "@/lib/thread-tree";
import {
  dedupeUnblocks,
  humanStateLabel,
  inferSystemArea,
  isKnowledgeMaintenanceTask,
} from "./stream-entity-labels";
import type { StreamEntity } from "./stream-items";
import { formatTaskKey } from "./task-prefix";

interface TaskBuilderMessages {
  taskCreated: string;
  inputChanged: (part: string) => string;
  threadMessages: (count: number) => string;
  stateReason: (state: string) => string;
}

const DEFAULT_TASK_BUILDER_MESSAGES: TaskBuilderMessages = {
  taskCreated: "Task created",
  inputChanged: (part) => `Input ${part} updated — re-verification required`,
  threadMessages: (count) =>
    count === 1 ? "Thread of 1 message" : `Thread of ${count} messages`,
  stateReason: (state) => `State: ${state}`,
};

const TASK_BUILDER_MESSAGES: Partial<Record<Locale, TaskBuilderMessages>> = {
  en: DEFAULT_TASK_BUILDER_MESSAGES,
  ru: {
    taskCreated: "Задача создана",
    inputChanged: (part) =>
      `Обновился вход ${part} — требуется повторная сверка`,
    threadMessages: (count) => `Тред из ${count} сообщ.`,
    stateReason: (state) => `Состояние: ${state}`,
  },
};

function getTaskBuilderMessages(): TaskBuilderMessages {
  return TASK_BUILDER_MESSAGES[getLocale()] ?? DEFAULT_TASK_BUILDER_MESSAGES;
}

const GIT_COMMIT_SHA_RE = /^[0-9a-f]{6,40}$/i;

function asCommitSha(value?: string | null): string | undefined {
  const trimmed = value?.trim();
  if (!trimmed) return undefined;
  return GIT_COMMIT_SHA_RE.test(trimmed) ? trimmed : undefined;
}

function resolveHistoryCommitSha(
  entry?: DeskTaskItem["history"][number],
): string | undefined {
  if (!entry) return undefined;
  return asCommitSha(entry.commitSha) ?? asCommitSha(entry.ref);
}

function compareLetterChronology(
  aCreatedAt: string | undefined,
  aId: number,
  bCreatedAt: string | undefined,
  bId: number,
): number {
  const aMs = aCreatedAt ? Date.parse(aCreatedAt) : Number.NaN;
  const bMs = bCreatedAt ? Date.parse(bCreatedAt) : Number.NaN;
  const aValid = Number.isFinite(aMs);
  const bValid = Number.isFinite(bMs);
  if (aValid && bValid && aMs !== bMs) {
    return aMs - bMs;
  }
  if (aValid !== bValid) {
    return aValid ? -1 : 1;
  }
  return aId - bId;
}

function mergeTaskLetters(task: DeskTaskItem, matchedInbox: DeskInboxItem[]) {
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
  return Array.from(letterMap.values()).sort((a, b) =>
    compareLetterChronology(a.createdAt, a.id, b.createdAt, b.id),
  );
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
  const provenanceSource:
    | { channelLabel?: string; senderKind?: string }
    | undefined =
    (externalInbox && (externalInbox.channelLabel || externalInbox.senderKind)
      ? externalInbox
      : undefined) ??
    (primaryInbox && (primaryInbox.channelLabel || primaryInbox.senderKind)
      ? primaryInbox
      : undefined) ??
    matchedInbox.find((i) => i.channelLabel || i.senderKind) ??
    [...letters].reverse().find((l) => l.channelLabel || l.senderKind);
  const entityChannelLabel = provenanceSource?.channelLabel;
  const entitySenderKind = provenanceSource?.senderKind;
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
  // Existing tasks (<PREFIX>-N) must never display the unlinked incoming-message quarantine banner.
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

  const messages = getTaskBuilderMessages();
  const latestLetter = letters[letters.length - 1];
  const summary =
    primaryInbox?.summary ||
    latestLetter?.body.replace(/\s+/g, " ").trim().slice(0, 180) ||
    task.parts[0]?.text ||
    (task.kind === "group" ? t("footer.taskGroup") : "");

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
          summary: messages.inputChanged(failedInputCheck.part),
          targetKind: "spec",
          targetId: task.code,
          targetLabel: `${t("common.open")} ${t("nav.plan").toLowerCase()} →`,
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
  taskPrefix?: string,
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
  const messages = getTaskBuilderMessages();
  return {
    time:
      primaryInbox?.time ||
      latestLetter?.timeLabel ||
      task.history[0]?.at ||
      "",
    author: primaryInbox?.author || latestLetter?.sender || "Vernier",
    summary,
    branch: primaryInbox?.branch || task.branch || "main",
    sha:
      primaryInbox?.commitSha ||
      matchedReview?.sha ||
      resolveHistoryCommitSha(task.history[0]),
    part: primaryInbox?.part || task.parts[0]?.key,
    parentTaskId: task.parent,
    supersededBy: task.supersededBy ?? primaryInbox?.supersededBy ?? null,
    lastActivityAt: task.lastActivityAt,
    paths: allPaths,
    unblocks: dedupeUnblocks(
      [...(primaryInbox?.unblocks ?? []), ...(task.unblocks ?? [])],
      taskPrefix,
    ),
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
        label: task.kind === "group" ? t("state.group") : messages.taskCreated,
        time: latestLetter?.timeLabel || "",
        state: "done",
      },
      {
        label: humanStateLabel(
          task.closedStatus || task.state,
          t("state.inProgress"),
        ),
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

type MergeIntegration = NonNullable<
  NonNullable<DeskInboxItem["liveRef"]>["merge"]
>;

function isMergePlanBatchEligible(m: MergeIntegration): boolean {
  return (
    m.canMerge !== false &&
    m.batchCompatible !== false &&
    !m.mergeBlocked?.trim() &&
    !m.batchReason?.trim() &&
    !m.conflicts?.length &&
    !m.warnings?.length &&
    !m.batchConflicts?.length
  );
}

function mergePlanHasDryRunSignal(m: MergeIntegration): boolean {
  return (
    m.batchCompatible === true ||
    m.batchCompatible === false ||
    Boolean(m.batchReason?.trim()) ||
    Boolean(m.batchConflicts?.length)
  );
}

function collectPendingMergeItems(
  primaryInbox: DeskInboxItem | undefined,
  matchedInbox: DeskInboxItem[],
): DeskInboxItem[] | undefined {
  if (
    primaryInbox?.status !== "pending" ||
    primaryInbox.kind !== "merge" ||
    !primaryInbox.liveRef?.merge
  ) {
    return undefined;
  }
  const primary = primaryInbox.liveRef.merge;
  const repo = primary.repo?.trim() ?? "";
  const target = primary.target?.trim() ?? "";
  const targetHead = primary.targetHead?.trim() ?? "";
  const primarySource = primary.source?.trim() ?? "";
  const primarySha = primary.sha?.trim() ?? "";
  if (!repo || !target || !targetHead || !primarySource || !primarySha) {
    return undefined;
  }
  const updateCheckout = Boolean(primary.updateCheckout);
  const sameGroupItems: DeskInboxItem[] = [primaryInbox];
  for (const item of matchedInbox) {
    if (item === primaryInbox) continue;
    if (item.status !== "pending" || item.kind !== "merge") continue;
    const m = item.liveRef?.merge;
    if (!m) continue;
    if (
      (m.repo?.trim() ?? "") !== repo ||
      (m.target?.trim() ?? "") !== target ||
      (m.targetHead?.trim() ?? "") !== targetHead ||
      Boolean(m.updateCheckout) !== updateCheckout
    ) {
      continue;
    }
    sameGroupItems.push(item);
  }
  const dryRunVerified = sameGroupItems.some((item) =>
    mergePlanHasDryRunSignal(item.liveRef!.merge!),
  );
  if (
    !isMergePlanBatchEligible(primary) ||
    (dryRunVerified && primary.batchCompatible !== true)
  ) {
    return undefined;
  }
  const compatible: DeskInboxItem[] = [primaryInbox];
  const seenSources = new Set<string>([primarySource]);
  for (const item of sameGroupItems) {
    if (item === primaryInbox) continue;
    const m = item.liveRef!.merge!;
    if (!isMergePlanBatchEligible(m)) continue;
    if (dryRunVerified && m.batchCompatible !== true) continue;
    const source = m.source?.trim() ?? "";
    const sha = m.sha?.trim() ?? "";
    if (!source || !sha || seenSources.has(source)) continue;
    seenSources.add(source);
    compatible.push(item);
  }
  return compatible.length >= 2 ? compatible : undefined;
}

export function buildTaskEntity(
  task: DeskTaskItem,
  matchedInbox: DeskInboxItem[],
  matchedReview?: DeskReviewItem,
  taskPrefix?: string,
): StreamEntity {
  const primaryInbox =
    matchedInbox.find((i) => i.status === "pending") ?? matchedInbox[0];
  const taskCode = task.code || formatTaskKey(task.number, taskPrefix);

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
  const messages = getTaskBuilderMessages();
  const { isPending, level, allPaths, hasDiff, liveDiscrepancy } = content;
  return {
    id: taskCode,
    code: taskCode,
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
        ? messages.threadMessages(letters.length)
        : messages.stateReason(humanStateLabel(task.state))),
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
    isKnowledgeMaintenance: isKnowledgeMaintenanceTask({
      channelLabel: entityChannelLabel,
      senderKind: entitySenderKind,
      sender: primaryInbox?.author ?? letters[0]?.sender,
      letters,
      title: primaryInbox?.title || task.title,
    }),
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
    ...buildTaskDetails(
      task,
      primaryInbox,
      matchedReview,
      letters,
      content,
      taskPrefix,
    ),
    liveRef: primaryInbox?.liveRef,
    inboxItem: primaryInbox,
    pendingMergeItems: collectPendingMergeItems(primaryInbox, matchedInbox),
    taskItem: task,
    reviewItem: matchedReview,
    hasConversation: letters.length > 0 || Boolean(primaryInbox),
    hasDiff,
  };
}
