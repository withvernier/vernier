import type { RiskLevel } from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import { summarizePlanOrText } from "@/lib/plan-rows";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import { formatShortTime, mapResultRisk, projectLetterProvenance, shortCommitRef } from "./snapshot-provenance";
import type { SnapshotContext } from "./snapshot";
import type { DeskDiffComment, DeskInboxItem, DeskReviewItem, DeskTaskItem, RawDiffComment, RawTask } from "./types";

type SnapshotMerge = SnapshotContext["merges"][number];
type RawHistoryEntry = NonNullable<RawTask["history"]>[number];

function resolveWorkBranch(
  branch?: string | null,
  runs?: RawTask["runs"],
  merges?: SnapshotMerge[],
): string {
  const direct = branch?.trim();
  if (direct) return direct;
  const runBase = runs?.find((r) => r.base?.trim())?.base?.trim();
  if (runBase) return runBase;
  const mergeTarget = merges?.find((m) => m.target?.trim())?.target?.trim();
  if (mergeTarget) return mergeTarget;
  return "";
}

const GENERIC_LOCAL_ACTORS = new Set(["local", "operator", "developer"]);

export function resolveActorLabel(
  actorName?: string | null,
  actorId?: string | null,
  fallback?: string,
): string | undefined {
  const name = actorName?.trim();
  if (name) return name;
  const id = actorId?.trim();
  if (id && !GENERIC_LOCAL_ACTORS.has(id.toLowerCase())) return id;
  return fallback;
}

export function mapDiffComments(raw?: RawDiffComment[] | null): DeskDiffComment[] | undefined {
  if (!raw?.length) return undefined;
  return raw.map((c) => ({
    id: c.id,
    filePath: c.file_path,
    lineNumber: c.line_number,
    lineKey: c.line_key || undefined,
    commitSha: c.commit_sha || undefined,
    body: c.body,
    author: resolveActorLabel(c.author || c.actor_name, c.actor_id, "Вы") ?? "Вы",
    createdAt: c.created_at || undefined,
  }));
}

export function mapTaskHistoryEntry(h: RawHistoryEntry, task?: Pick<RawTask, "repo" | "parts">) {
  const commitEntries = Object.entries(h.commits ?? {}).filter(
    ([, sha]) => typeof sha === "string" && sha.trim().length >= 7,
  );
  const commitRepo = commitEntries[0]?.[0] ?? task?.repo ?? undefined;
  const commitSha =
    commitEntries[0]?.[1]?.trim() ??
    (typeof h.proof === "string" && /^[0-9a-f]{7,40}$/i.test(h.proof.trim())
      ? h.proof.trim()
      : undefined);
  const baseSha = h.checkout?.base?.trim() || undefined;
  // Part outcomes only contain the latest attempt per check. Never transfer an
  // outcome to a different request for the same part or even the same commit.
  const part = task?.parts?.find((p) => p.key === h.key);
  const guard = part?.test_guard;
  const guardPassed = commitSha && guard?.request === h.id && guard.code_sha === commitSha
    ? guard.passed : undefined;
  const checkOutcomes = commitSha && h.checkout?.run
    ? part?.check_outcomes
        ?.filter((check) => check.run === h.checkout?.run && check.code_sha === commitSha)
        .map(({ source, check_key, passed, exit_code, duration_ms }) =>
          ({ source, check_key, passed, exit_code, duration_ms }))
    : undefined;
  return {
    id: h.id,
    key: h.key,
    decision: h.decision,
    at: formatShortTime(h.at),
    rawAt: h.at,
    reason: h.reason,
    ref: shortCommitRef(h.ref),
    repo: commitRepo,
    baseSha,
    commitSha,
    hasProof: Boolean(h.proof),
    checkOutcomes,
    guardPassed,
    evidence: h.evidence ?? undefined,
    resultRisk: mapResultRisk(h.result_risk),
    diffComments: mapDiffComments(h.diff_comments),
    actorId: h.actor_id?.trim() || undefined,
    actorName: resolveActorLabel(h.actor_name, h.actor_id),
  };
}

function mapMergeInboxItem(
  m: SnapshotMerge,
  rawTaskByCode: Map<string, RawTask>,
): DeskInboxItem {
  const taskLabel = m.tasks?.[0] ?? "MERGE";
  const canMerge = Boolean(m.canMerge);
  const matchedTask = rawTaskByCode.get(taskLabel);
  const commitSet = new Set<string>([
    ...(m.commits ?? []),
    ...(m.sha ? [m.sha] : []),
  ]);
  const taskParts = matchedTask?.parts ?? [];
  const matchedPart =
    [...taskParts]
      .reverse()
      .find((p) => {
        const repoSha = m.repo ? p.commits?.[m.repo] : undefined;
        const anySha = Object.values(p.commits ?? {}).find((sha) => commitSet.has(sha));
        return Boolean(
          p.request &&
            p.request > 0 &&
            ((repoSha && commitSet.has(repoSha)) || anySha),
        );
      }) ??
    [...taskParts]
      .reverse()
      .find((p) => p.state === "accepted" && Boolean(p.request && p.request > 0)) ??
    [...taskParts].reverse().find((p) => Boolean(p.request && p.request > 0));
  const fallbackHistoryRequestId = matchedTask?.history
    ? [...matchedTask.history]
        .sort((a, b) => b.id - a.id)
        .find((h) => h.decision === "approve" && Boolean(h.key))?.id
    : undefined;
  const mergeRequestId = matchedPart?.request ?? fallbackHistoryRequestId;
  const matchedPaths = matchedPart?.paths?.length
    ? matchedPart.paths
    : taskParts.flatMap((p) => p.paths ?? []);

  return {
    id: `live-merge-${m.sha}`,
    task: taskLabel,
    part: matchedPart?.key,
    title: `Слияние ${m.source || m.sha.slice(0, 7)} → ${m.target}`,
    kind: "merge",
    level: "L4",
    risk: m.conflicts?.length ? "high" : "low",
    riskReason: m.mergeBlocked || (canMerge ? "Все проверки пройдены, готово к слиянию A4" : "Ожидает синхронизации ветки"),
    branch: m.source || m.target,
    commitSha: m.sha.slice(0, 7),
    unread: true,
    status: "pending",
    author: `Git · ${m.target}`,
    time: "готово",
    summary: `Коммитов: ${m.commits?.length ?? 1} · Задачи: ${(m.tasks ?? []).join(", ") || "—"}`,
    body: [
      m.mergeBlocked
        ? `Блокировка слияния: ${m.mergeBlocked}`
        : `Ветка готова к слиянию в **${m.target}** (режим: \`${m.mergeMode || "fast_forward"}\`).`,
    ],
    messages: [],
    unblocks: [],
    paths: matchedPaths,
    timeline: [
      { label: "Приёмка части A2", time: "готово", state: "done" },
      { label: "Слияние A4", time: "сейчас", state: "current" },
    ],
    liveRef: {
      taskId: matchedTask?.id,
      requestId: mergeRequestId,
      partKey: matchedPart?.key,
      merge: m,
      markdownBody: m.mergeBlocked
        ? `**Блокировка слияния:** ${m.mergeBlocked}`
        : `Готово к слиянию **${m.commits?.length ?? 1}** коммит(ов) в ветку \`${m.target}\` (режим \`${m.mergeMode || "fast_forward"}\`).`,
    },
  };
}

export function mapTaskParts(rawParts?: RawTask["parts"]): DeskTaskItem["parts"] {
  return (rawParts ?? []).map((p) => ({
    key: p.key,
    text: p.text,
    body: p.body ?? null,
    state: p.state || "open",
    paths: p.paths ?? [],
    requiredChecks: p.required_checks ?? [],
    requestId: p.request,
    testGuardPassed: p.test_guard ? Boolean(p.test_guard.passed) : null,
    inputs: (p.inputs ?? [])
      .filter((inp): inp is { task: string; part: string } => Boolean(inp?.task && inp?.part))
      .map((inp) => ({ task: inp.task, part: inp.part })),
    diffComments: mapDiffComments(p.diff_comments),
  }));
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

function mapTask(t: RawTask, context: SnapshotContext): DeskTaskItem {
  const { lettersByTaskId, oobByTaskId, oobByLetterId, sessionModeForTask, risks, unblocksMap } = context;
  const sortedHistory = [...(t.history ?? [])].sort((a, b) => b.id - a.id);
  const specReview = sortedHistory.find((h) => h.openspec?.files?.length);
  const rawTaskLetters = lettersByTaskId.get(t.id) ?? [];
  const taskOob =
    oobByTaskId.get(t.id) ??
    oobByTaskId.get(`VRN-${t.number}`) ??
    rawTaskLetters.map((l) => oobByLetterId.get(l.id)).find(Boolean);
  const taskSessionMode = sessionModeForTask(t);
  const taskLetters = [...rawTaskLetters]
    .sort((a, b) => compareLetterChronology(a.created_at, a.id, b.created_at, b.id))
    .map<DeskThreadLetter>((l) => {
      const prov = projectLetterProvenance(l, oobByLetterId.get(l.id));
      return {
        id: l.id,
        parent: l.parent ?? null,
        sender: l.sender || "Vernier",
        senderKind: prov.threadSenderKind,
        channelLabel: prov.channelLabel,
        title: l.title || t.title,
        body: l.body || "",
        createdAt: l.created_at,
        timeLabel: formatShortTime(l.created_at),
        status: l.status || "open",
        private: Boolean(l.private),
        obsolete: Boolean(l.obsolete),
        suggestedTaskId: prov.suggestedTaskId,
        auditFindings: prov.auditFindings,
        quarantined: prov.quarantined || undefined,
        criterion: l.criterion ?? null,
      };
    });
  const latestTaskResultRisk = sortedHistory
    .map((h) => mapResultRisk(h.result_risk))
    .find(Boolean);

  const rawRisk = risks[`task:${t.id}`] ?? risks[t.id];
  const reviewUnblocks = sortedHistory.flatMap(
    (h) => (unblocksMap[`review-${h.id}`]?.tasks ?? []).map((u) => u.task),
  );
  const letterUnblocks = taskLetters.flatMap(
    (l) => (unblocksMap[`msg-${l.id}`]?.tasks ?? []).map((u) => u.task),
  );
  const taskUnblocks = Array.from(
    new Set([
      ...((unblocksMap[t.id]?.tasks ?? []).map((u) => u.task)),
      ...reviewUnblocks,
      ...letterUnblocks,
    ]),
  );
  const activityCandidates = [
    t.closed_at ?? "",
    ...sortedHistory.map((h) => h.at ?? ""),
    ...taskLetters.map((l) => l.createdAt ?? ""),
  ].filter(Boolean);
  const lastActivityAt =
    activityCandidates.sort((a, b) => (a < b ? 1 : a > b ? -1 : 0))[0] || undefined;

  return {
    id: t.id,
    code: `VRN-${t.number}`,
    number: t.number,
    title: t.title,
    kind: t.kind,
    parent: t.parent ?? null,
    supersededBy: t.superseded_by ?? null,
    lastActivityAt,
    state: t.state || (t.kind === "group" ? "group" : "open"),
    closedStatus: t.closed_status,
    closedReason: t.closed_reason,
    verdict: t.verdict,
    branch: resolveWorkBranch(t.branch, t.runs, context.merges),
    risk: rawRisk?.tier ?? "low",
    resultRisk: latestTaskResultRisk,
    oobCommit: taskOob,
    sessionMode: taskSessionMode,
    unblocks: taskUnblocks,
    mergeCheckWarnings: t.merge_check_warnings,
    parts: mapTaskParts(t.parts),
    runs: t.runs ?? [],
    inputChecks: t.input_checks ?? [],
    openspecChange: specReview?.openspec?.change ?? null,
    openspecFiles: specReview?.openspec?.files ?? [],
    letters: taskLetters,
    history: sortedHistory.map((h) => mapTaskHistoryEntry(h, t)),
  };
}

function appendTaskReviews(
  task: RawTask,
  { risks, unblocksMap, rev, sessionModeForTask, merges }: SnapshotContext,
  items: DeskInboxItem[],
  reviews: DeskReviewItem[],
) {
  const isTaskDone = task.state === "evidence_complete" || task.state === "done";
  const history = [...(task.history ?? [])].sort((a, b) => b.id - a.id);
  const riskObj = risks[`task:${task.id}`] ?? risks[task.id];
  const risk: RiskLevel = riskObj?.tier ?? "low";
  const taskPaths = (task.parts ?? []).flatMap((p) => p.paths ?? []);
  const unblocks = Array.from(
    new Set([
      ...(unblocksMap[task.id]?.tasks ?? []).map((u) => `${u.task} · ${u.title}`),
      ...history.flatMap((h) =>
        (unblocksMap[`review-${h.id}`]?.tasks ?? []).map((u) => `${u.task} · ${u.title}`),
      ),
    ]),
  );
  const activeRequestIds = new Set<number>();
  if (task.request) activeRequestIds.add(task.request);
  for (const p of task.parts ?? []) {
    if (p.request) activeRequestIds.add(p.request);
  }

  for (const r of history) {
    const isPending = !isTaskDone && !r.decision && activeRequestIds.has(r.id);
    const isPlan = !r.key;
    // Per ADR-0002: both CP1 (plan) and CP2 (part review) are L2; L3 is reserved for critical_gate
    const level: DecisionLevel = "L2";
    const code = `VRN-${task.number}${r.key ? ` · ${r.key}` : ""}`;
    const resultRisk = mapResultRisk(r.result_risk);
    const reviewRisk: RiskLevel =
      riskObj?.tier ??
      (resultRisk?.tier === "high" ||
      resultRisk?.tier === "medium" ||
      resultRisk?.tier === "low"
        ? resultRisk.tier
        : risk);

    reviews.push({
      id: `rev-${r.id}`,
      code,
      taskId: task.id,
      requestId: r.id,
      title: task.title,
      branch:
        r.checkout?.branch?.trim() ||
        resolveWorkBranch(task.branch, task.runs, merges),
      sha: shortCommitRef(r.ref),
      rev,
      level,
      risk: reviewRisk,
      resultRisk,
      state: r.decision || (isPending ? "pending" : "archived"),
      paths: taskPaths,
      body: r.body || r.spec || "",
      openspec: r.openspec,
      evidence: r.evidence ?? [],
      isLive: true,
    });

    if (isPending) {
      items.push({
        id: `live-req-${r.id}`,
        task: `VRN-${task.number}`,
        part: r.key ?? undefined,
        title: task.title,
        kind: "review",
        level,
        risk: reviewRisk,
        riskReason:
          resultRisk?.reason ??
          (riskObj
            ? `Файлов: ${riskObj.file_count ?? 0}, строк: ${riskObj.changed_lines ?? 0}`
            : `Ожидает решения ${level}`),
        resultRisk,
        sessionMode: sessionModeForTask(task),
        supersededBy: task.superseded_by ?? null,
        branch: r.checkout?.branch || task.branch,
        commitSha: shortCommitRef(r.ref),
        unread: true,
        status: "pending",
        author: isPlan ? "План OpenSpec" : `Сдача ${r.key}`,
        time: formatShortTime(r.at),
        summary: summarizePlanOrText(r.body || r.spec, task.title),
        body: (r.body || r.spec || "").split(/\n{2,}/).filter(Boolean),
        messages: [],
        unblocks,
        paths: taskPaths.slice(0, 8),
        timeline: [
          { label: "Задача", time: `VRN-${task.number}`, state: "done" },
          { label: isPlan ? "План A2" : "Приёмка части A2", time: formatShortTime(r.at), state: "current" },
          { label: "Слияние A4", time: "далее", state: "next" },
        ],
        liveRef: {
          taskId: task.id,
          requestId: r.id,
          partKey: r.key ?? undefined,
          openspec: r.openspec,
          evidence: r.evidence ?? [],
          markdownBody: r.body || r.spec || task.title,
        },
      });
    }
  }
}

export function mapSnapshotWork(context: SnapshotContext) {
  const { tasks, merges, rev, risks } = context;
  const items: DeskInboxItem[] = [];
  const reviews: DeskReviewItem[] = [];

  const sortedTasks = [...tasks].sort((a, b) => b.number - a.number);
  const mappedTasks = sortedTasks.map((task) => mapTask(task, context));

  // 1. L4 Merge integrations ready from snapshot.merges
  const rawTaskByCode = new Map(tasks.map((t) => [`VRN-${t.number}`, t]));
  for (const m of merges) {
    items.push(mapMergeInboxItem(m, rawTaskByCode));
  }

  // 2. Pending & recent task reviews (CP1 plan & CP2 part review — both L2 per ADR-0002)
  for (const task of sortedTasks) {
    if (!task.closed_status) appendTaskReviews(task, context, items, reviews);
  }

  // Sort reviews: pending first, then newest requestId
  reviews.sort((a, b) => {
    const ap = a.state === "pending" ? 0 : 1;
    const bp = b.state === "pending" ? 0 : 1;
    if (ap !== bp) return ap - bp;
    return (b.requestId ?? 0) - (a.requestId ?? 0);
  });
  // Ensure reviews always has at least one entry from active tasks if live history empty
  if (reviews.length === 0 && tasks.length > 0) {
    const t = tasks.find((x) => !x.closed_status) ?? tasks[0];
    reviews.push({
      id: `task-rev-${t.id}`,
      code: `VRN-${t.number}`,
      taskId: t.id,
      title: t.title,
      branch: resolveWorkBranch(t.branch, t.runs, merges),
      rev,
      level: "L2",
      risk: risks[`task:${t.id}`]?.tier ?? risks[t.id]?.tier ?? "low",
      state: t.state,
      paths: (t.parts ?? []).flatMap((p) => p.paths ?? []),
      body: `Текущее состояние: ${t.state}`,
      evidence: [],
      isLive: true,
    });
  }

  return { items, reviews, tasks: mappedTasks };
}
