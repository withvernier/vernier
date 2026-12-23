import type {
  DeskOobCommit,
  RiskLevel,
  TriageKind,
} from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import { t } from "@/lib/i18n";
import { summarizePlanOrText } from "@/lib/plan-rows";
import { humanStateLabel } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import type { SnapshotContext } from "./snapshot";
import {
  buildOobDiscrepancy,
  formatShortTime,
  mapResultRisk,
  normalizeLetterProvenance,
  type ProjectedProvenance,
  projectLetterProvenance,
  shortCommitRef,
} from "./snapshot-provenance";
import type { DeskInboxItem, RawLetter } from "./types";

const MAX_CLOSED_ARCHIVE_THREADS = 40;

function pluralRu(n: number, one: string, few: string, many: string): string {
  const abs = Math.abs(n) % 100;
  const mod10 = abs % 10;
  if (abs >= 11 && abs <= 19) return many;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
}

function isObsoleteStatus(status: string): boolean {
  return status.trim().toLowerCase() === "obsolete";
}

function isObsoleteLetter(l: Pick<RawLetter, "obsolete" | "status">): boolean {
  return Boolean(l.obsolete) || isObsoleteStatus(l.status || "");
}

function isDismissedLetter(l: RawLetter): boolean {
  return (l.status || "").trim().toLowerCase() === "dismissed";
}

function isActiveLetter(l: RawLetter): boolean {
  return !isObsoleteLetter(l) && !isDismissedLetter(l);
}

function isUnansweredQuestion(l: RawLetter): boolean {
  return Boolean(l.options?.length && !l.answer);
}

function isUndecidedChange(l: RawLetter): boolean {
  return Boolean(l.critical && !l.critical.verdict);
}

function selectThreadAction(group: RawLetter[]) {
  const active = [...group].reverse().filter(isActiveLetter);
  // Both controls must refer to the same letter via liveRef.letterId.
  const question = active.find(isUnansweredQuestion);
  if (question) return { qLetter: question, critLetter: question.critical ? question : undefined };
  const change = active.find(isUndecidedChange);
  if (change) return { critLetter: change };

  const answered = active.find((l) => Boolean(l.options?.length));
  if (answered) return { qLetter: answered, critLetter: answered.critical ? answered : undefined };
  return { critLetter: active.find((l) => Boolean(l.critical)) };
}

export function mapSnapshotThreads(context: SnapshotContext): DeskInboxItem[] {
  const { letters, taskById, oobByLetterId } = context;
  const items: DeskInboxItem[] = [];
  const groupedThreads = groupSnapshotLetters(letters);
  let closedArchiveCount = 0;

  for (const [threadKey, group] of groupedThreads) {
    const info = describeThread(group, taskById, oobByLetterId);
    if (info.isClosedArchive) {
      if (closedArchiveCount >= MAX_CLOSED_ARCHIVE_THREADS) continue;
      closedArchiveCount += 1;
    }
    items.push(mapThreadItem(threadKey, group, info, context));
  }
  return items;
}

function buildThreadLiveRef(
  latest: RawLetter,
  qLetter: RawLetter | undefined,
  critLetter: RawLetter | undefined,
  task: ReturnType<SnapshotContext["taskById"]["get"]>,
  unblocksMap: SnapshotContext["unblocksMap"],
): DeskInboxItem["liveRef"] {
  const targetLetter = qLetter ?? critLetter ?? latest;
  return {
    taskId: targetLetter.task?.trim() || undefined,
    letterId: targetLetter.id,
    options: qLetter?.options ?? undefined,
    optionImpacts:
      (qLetter &&
        (unblocksMap[`msg-${qLetter.id}`]?.by_option ??
          unblocksMap[`letter:${qLetter.id}`]?.by_option)) ||
      (task ? unblocksMap[task.id]?.by_option : undefined),
    answer: qLetter?.answer,
    critical: critLetter?.critical ?? null,
    markdownBody: latest.body || latest.title,
  };
}

function mapThreadItem(
  threadKey: string,
  group: RawLetter[],
  info: ReturnType<typeof describeThread>,
  { risks, unblocksMap, sessionModeForTask }: SnapshotContext,
): DeskInboxItem {
  const {
    root,
    latest,
    task,
    code,
    pending,
    threadOob,
    letterProjs,
    primaryProj,
    aggregatedAuditFindings,
    suggestedTaskId,
    quarantined,
    oobDiscrepancy,
  } = info;

  const { qLetter, critLetter } = selectThreadAction(group);

  const kind: TriageKind = qLetter
    ? "question"
    : critLetter
      ? "review"
      : "decision";

  const level: DecisionLevel = critLetter ? "L3" : "L1";
  const risk: RiskLevel = critLetter
    ? "high"
    : (task && (risks[`task:${task.id}`]?.tier ?? risks[task.id]?.tier)) ||
      (oobDiscrepancy ? "medium" : "low");
  const { threadPaths, taskLatestResultRisk } = mapThreadTaskContext(
    task,
    threadOob,
  );

  const mappedLetters = mapThreadLetters(letterProjs);
  const isDismissed = !pending && !task && group.some(isDismissedLetter);

  return {
    id: `live-thread-${threadKey}`,
    task: code,
    part: critLetter?.critical?.part,
    title: root.title || task?.title || `Тред #${root.id}`,
    kind,
    level,
    risk,
    riskReason: critLetter
      ? "Критичное отклонение A3 — требует явного подтверждения"
      : threadOob
        ? oobDiscrepancy
          ? oobDiscrepancy.summary
          : `Прямой коммит в ${threadOob.branch} (${threadOob.files.length} ${pluralRu(threadOob.files.length, "файл", "файла", "файлов")})`
        : `Тред из ${group.length} сообщ. (${humanStateLabel(task?.closed_status || task?.state || latest.status, "Открыта")})`,
    origin: primaryProj.origin,
    channelLabel: primaryProj.channelLabel,
    senderKind: primaryProj.senderKind,
    suggestedTaskId,
    auditFindings:
      aggregatedAuditFindings.length > 0 ? aggregatedAuditFindings : undefined,
    quarantined,
    supersededBy: task?.superseded_by ?? null,
    obsolete: isObsoleteLetter(latest),
    resultRisk: taskLatestResultRisk,
    discrepancy: oobDiscrepancy,
    oobCommit: threadOob,
    sessionMode: task ? sessionModeForTask(task) : undefined,
    branch: threadOob?.branch || task?.branch,
    commitSha: threadOob ? shortCommitRef(threadOob.commitSha) : undefined,
    unread: pending,
    status: pending ? "pending" : isDismissed ? "dismissed" : "approved",
    author: latest.sender || threadOob?.author || "Vernier",
    time: formatShortTime(latest.created_at),
    summary: summarizePlanOrText(latest.body, latest.title),
    body: [latest.body || latest.title],
    messages: [],
    threadLetters: mappedLetters,
    unblocks: [],
    paths: threadPaths,
    timeline: [
      {
        label: "Старт треда",
        time: formatShortTime(root.created_at),
        state: "done",
      },
      {
        label: humanStateLabel(
          task?.closed_status || task?.state || latest.status,
          "Обсуждение",
        ),
        time: pending
          ? t("snapshot.timeNow")
          : formatShortTime(latest.created_at),
        state: pending ? "current" : "done",
      },
    ],
    liveRef: buildThreadLiveRef(latest, qLetter, critLetter, task, unblocksMap),
  };
}

function groupSnapshotLetters(letters: RawLetter[]) {
  const threadBuckets = new Map<string, RawLetter[]>();
  const chronologicalLetters = [...letters].sort(
    (a, b) =>
      Date.parse(a.created_at) - Date.parse(b.created_at) || a.id - b.id,
  );

  for (const letter of chronologicalLetters) {
    const key =
      letter.thread?.trim() ||
      (letter.task
        ? `task:${letter.task}:${letter.title.trim().toLowerCase()}`
        : `letter:${letter.id}`);
    const bucket = threadBuckets.get(key) ?? [];
    bucket.push(letter);
    threadBuckets.set(key, bucket);
  }

  return Array.from(threadBuckets.entries()).sort((a, b) => {
    const la = a[1][a[1].length - 1];
    const lb = b[1][b[1].length - 1];
    return (
      Date.parse(lb.created_at) - Date.parse(la.created_at) || lb.id - la.id
    );
  });
}

const pendingLetterStatuses = new Set([
  "new",
  "open",
  "pending",
  "unread",
  "waiting",
]);

function isPendingLetter(l: RawLetter) {
  return (
    isActiveLetter(l) &&
    (isUnansweredQuestion(l) ||
      isUndecidedChange(l) ||
      pendingLetterStatuses.has((l.status || "").trim().toLowerCase()))
  );
}

function mapThreadProvenance(
  group: RawLetter[],
  oobByLetterId: SnapshotContext["oobByLetterId"],
) {
  const threadOob = [...group]
    .reverse()
    .map((l) => oobByLetterId.get(l.id))
    .find(Boolean);
  const letterProjs = group.map((l) => ({
    letter: l,
    proj: projectLetterProvenance(l, oobByLetterId.get(l.id)),
  }));
  const externalAIProj = [...letterProjs]
    .reverse()
    .find((x) => x.proj.origin === "external_ai");
  const externalHumanProj = [...letterProjs]
    .reverse()
    .find((x) => x.proj.origin === "external_human");
  const primaryProj =
    externalAIProj?.proj ??
    externalHumanProj?.proj ??
    [...letterProjs].reverse().find((x) => x.letter.provenance)?.proj ??
    letterProjs[0].proj;

  const aggregatedAuditFindings = Array.from(
    new Set(letterProjs.flatMap((x) => x.proj.auditFindings ?? [])),
  );
  const suggestedTaskId = [...letterProjs]
    .reverse()
    .find((x) => x.proj.suggestedTaskId)?.proj.suggestedTaskId;
  const quarantined = letterProjs.some((x) => x.proj.quarantined);
  return {
    threadOob,
    letterProjs,
    primaryProj,
    aggregatedAuditFindings,
    suggestedTaskId,
    quarantined,
  };
}

export interface MapThreadLetterOptions {
  existing?: DeskThreadLetter;
  oobCommit?: DeskOobCommit;
  projected?: ProjectedProvenance;
}

export function mapThreadLetter(
  rawLetter: RawLetter,
  options: MapThreadLetterOptions = {},
): DeskThreadLetter {
  const { existing, oobCommit } = options;
  const hasProvenance = rawLetter.provenance !== undefined;
  const hasImported = rawLetter.imported !== undefined;
  const imported = hasImported
    ? Boolean(rawLetter.imported) || undefined
    : existing?.imported;
  const provenance = hasProvenance
    ? normalizeLetterProvenance(rawLetter.provenance)
    : existing?.provenance;

  const projected =
    options.projected ??
    projectLetterProvenance(
      {
        ...rawLetter,
        imported: imported ?? false,
        provenance: hasProvenance
          ? rawLetter.provenance
          : (existing?.provenance ?? undefined),
      },
      oobCommit,
    );

  const senderKind = hasProvenance
    ? projected.threadSenderKind
    : (existing?.senderKind ?? projected.threadSenderKind);
  const resetImportedEmailLabel =
    !hasProvenance &&
    hasImported &&
    !imported &&
    Boolean(existing?.imported) &&
    existing?.channelLabel === "Email" &&
    !existing?.provenance?.channel;
  const channelLabel = hasProvenance
    ? projected.channelLabel
    : resetImportedEmailLabel
      ? undefined
      : (projected.channelLabel ?? existing?.channelLabel);
  const suggestedTaskId = hasProvenance
    ? projected.suggestedTaskId
    : existing?.suggestedTaskId;
  const auditFindings = hasProvenance
    ? projected.auditFindings
    : existing?.auditFindings;
  const quarantined = hasProvenance
    ? projected.quarantined || undefined
    : projected.quarantined || existing?.quarantined || undefined;
  const status = rawLetter.status || existing?.status || "open";
  // A cached flag derived from the old status must follow a status change.
  const cachedObsolete = existing && !isObsoleteStatus(existing.status)
    ? existing.obsolete
    : undefined;

  return {
    ...(existing?.fluffNote !== undefined
      ? { fluffNote: existing.fluffNote }
      : {}),
    ...(existing?.discrepancy !== undefined
      ? { discrepancy: existing.discrepancy }
      : {}),
    id: rawLetter.id,
    parent:
      rawLetter.parent !== undefined
        ? rawLetter.parent
        : (existing?.parent ?? null),
    sender: rawLetter.sender || existing?.sender || "Vernier",
    senderKind,
    channelLabel,
    title: rawLetter.title || existing?.title || "",
    body: rawLetter.body || existing?.body || rawLetter.title || "",
    createdAt: rawLetter.created_at || existing?.createdAt || "",
    timeLabel: rawLetter.created_at
      ? formatShortTime(rawLetter.created_at)
      : (existing?.timeLabel ?? formatShortTime(undefined)),
    status,
    private:
      rawLetter.private !== undefined
        ? Boolean(rawLetter.private)
        : existing?.private,
    imported,
    obsolete: isObsoleteLetter({
      status,
      obsolete: rawLetter.obsolete ?? cachedObsolete,
    }),
    provenance,
    suggestedTaskId,
    auditFindings,
    quarantined,
    options:
      rawLetter.options !== undefined ? rawLetter.options : existing?.options,
    answer:
      rawLetter.answer !== undefined ? rawLetter.answer : existing?.answer,
    criterion:
      rawLetter.criterion !== undefined
        ? rawLetter.criterion
        : (existing?.criterion ?? null),
  };
}

function mapThreadLetters(
  letterProjs: ReturnType<typeof mapThreadProvenance>["letterProjs"],
): DeskThreadLetter[] {
  return letterProjs.map(({ letter, proj }) =>
    mapThreadLetter(letter, { projected: proj }),
  );
}

function mapThreadTaskContext(
  task: ReturnType<SnapshotContext["taskById"]["get"]>,
  threadOob: ReturnType<SnapshotContext["oobByLetterId"]["get"]>,
) {
  const taskPaths = task?.parts?.flatMap((p) => p.paths ?? []) ?? [];
  const threadPaths = threadOob
    ? Array.from(new Set([...threadOob.files, ...taskPaths]))
    : taskPaths.slice(0, 6);
  const taskLatestResultRisk = task
    ? [...(task.history ?? [])]
        .sort((a, b) => b.id - a.id)
        .map((h) => mapResultRisk(h.result_risk))
        .find(Boolean)
    : undefined;
  return { threadPaths, taskLatestResultRisk };
}

function describeThread(
  group: RawLetter[],
  taskById: SnapshotContext["taskById"],
  oobByLetterId: SnapshotContext["oobByLetterId"],
) {
  const root = group[0];
  const latest = group[group.length - 1];
  const linkedTask = (letter: RawLetter) =>
    letter.task ? taskById.get(letter.task) : undefined;
  const task =
    linkedTask(latest) ??
    linkedTask(root) ??
    [...group].reverse().map(linkedTask).find(Boolean);
  const code = task ? `VRN-${task.number}` : `MAIL-${root.id}`;

  const pending = group.some(isPendingLetter);

  const {
    threadOob,
    letterProjs,
    primaryProj,
    aggregatedAuditFindings,
    suggestedTaskId,
    quarantined,
  } = mapThreadProvenance(group, oobByLetterId);
  const oobDiscrepancy = threadOob ? buildOobDiscrepancy(threadOob) : undefined;
  const isTaskClosedOrDone = task
    ? Boolean(task.closed_status) ||
      task.state === "evidence_complete" ||
      task.state === "done"
    : !pending;
  const isClosedArchive =
    !pending &&
    primaryProj.origin === "internal" &&
    !quarantined &&
    !threadOob &&
    isTaskClosedOrDone;

  return {
    root,
    latest,
    task,
    code,
    pending,
    threadOob,
    letterProjs,
    primaryProj,
    aggregatedAuditFindings,
    suggestedTaskId,
    quarantined,
    oobDiscrepancy,
    isClosedArchive,
  };
}
