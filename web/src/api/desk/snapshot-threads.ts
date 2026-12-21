import { t } from "@/lib/i18n";
import type { RiskLevel, TriageKind } from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import { summarizePlanOrText } from "@/lib/plan-rows";
import { humanStateLabel } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import {
  buildOobDiscrepancy,
  formatShortTime,
  mapResultRisk,
  projectLetterProvenance,
  shortCommitRef,
} from "./snapshot-provenance";
import type { SnapshotContext } from "./snapshot";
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

function isObsoleteLetter(l: RawLetter): boolean {
  return Boolean(l.obsolete) || (l.status || "").toLowerCase() === "obsolete";
}

function isDismissedLetter(l: RawLetter): boolean {
  return (l.status || "").trim().toLowerCase() === "dismissed";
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

  const qLetter = [...group]
    .reverse()
    .find((l) => !isObsoleteLetter(l) && Boolean(l.options?.length));
  const critLetter = [...group]
    .reverse()
    .find((l) => !isObsoleteLetter(l) && Boolean(l.critical));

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
      aggregatedAuditFindings.length > 0
        ? aggregatedAuditFindings
        : undefined,
    quarantined,
    supersededBy: task?.superseded_by ?? null,
    obsolete: Boolean(latest.obsolete),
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
        time: pending ? t("snapshot.timeNow") : formatShortTime(latest.created_at),
        state: pending ? "current" : "done",
      },
    ],
    liveRef: {
      taskId: task?.id ?? latest.task ?? undefined,
      letterId: (qLetter ?? critLetter ?? latest).id,
      options: qLetter?.options ?? undefined,
      optionImpacts:
        (qLetter &&
          (unblocksMap[`msg-${qLetter.id}`]?.by_option ??
            unblocksMap[`letter:${qLetter.id}`]?.by_option)) ||
        (task ? unblocksMap[task.id]?.by_option : undefined),
      answer: qLetter?.answer,
      critical: critLetter?.critical ?? null,
      markdownBody: latest.body || latest.title,
    },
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
  if (isObsoleteLetter(l)) return false;
  const st = (l.status || "").toLowerCase();
  return (
    Boolean(l.options?.length && !l.answer) ||
    Boolean(l.critical && !l.critical.verdict) ||
    pendingLetterStatuses.has(st)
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

function mapThreadLetters(
  letterProjs: ReturnType<typeof mapThreadProvenance>["letterProjs"],
): DeskThreadLetter[] {
  return letterProjs.map(({ letter: l, proj }) => ({
    id: l.id,
    parent: l.parent ?? null,
    sender: l.sender || "Vernier",
    senderKind: proj.threadSenderKind,
    channelLabel: proj.channelLabel,
    title: l.title,
    body: l.body || l.title,
    createdAt: l.created_at,
    timeLabel: formatShortTime(l.created_at),
    status: l.status,
    private: l.private,
    imported: Boolean(l.imported) || undefined,
    obsolete: Boolean(l.obsolete),
    provenance: l.provenance
      ? {
          channel: l.provenance.channel ?? null,
          sender_kind: l.provenance.sender_kind ?? null,
          integrity: l.provenance.integrity ?? null,
          confidentiality: l.provenance.confidentiality ?? null,
        }
      : undefined,
    suggestedTaskId: proj.suggestedTaskId,
    auditFindings: proj.auditFindings,
    quarantined: proj.quarantined || undefined,
    options: l.options,
    answer: l.answer,
    criterion: l.criterion ?? null,
  }));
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
  const task =
    (latest.task && taskById.get(latest.task)) ||
    (root.task && taskById.get(root.task)) ||
    undefined;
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
