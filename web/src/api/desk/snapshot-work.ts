import type { RiskLevel } from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import { summarizePlanOrText } from "@/lib/plan-rows";
import { formatTaskKey } from "@/lib/task-prefix";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import { formatShortTime, mapResultRisk, projectLetterProvenance, shortCommitRef } from "./snapshot-provenance";
import type { SnapshotContext } from "./snapshot";
import type { DeskDiffComment, DeskGitSnapshot, DeskInboxItem, DeskReviewItem, DeskTaskItem, RawDiffComment, RawGitSnapshot, RawTask } from "./types";

type SnapshotMerge = SnapshotContext["merges"][number];
type RawHistoryEntry = NonNullable<RawTask["history"]>[number];
type SnapshotTask = RawTask & { plan?: number | null };
type WorkTaskIdentity = { code: string; branch: string };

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

function mapGitSnapshot(raw?: RawGitSnapshot | null): DeskGitSnapshot | undefined {
  const headSha = raw?.head_sha?.trim();
  const treeSha = raw?.tree_sha?.trim();
  if (!headSha || !treeSha) return undefined;
  const fileBlobs: Record<string, string> = {};
  if (raw?.file_blobs && typeof raw.file_blobs === "object") {
    for (const [path, oid] of Object.entries(raw.file_blobs)) {
      if (typeof oid === "string") fileBlobs[path] = oid;
    }
  }
  return {
    repo: raw?.repo?.trim() || "",
    baseSha: raw?.base_sha?.trim() || undefined,
    baseTreeSha: raw?.base_tree_sha?.trim() || undefined,
    headSha,
    treeSha,
    fileBlobs,
  };
}

export function mapTaskHistoryEntry(h: RawHistoryEntry, task?: Pick<RawTask, "repo" | "parts">) {
  // Part outcomes only contain the latest attempt per check. Never transfer an
  // outcome to a different request for the same part or even the same commit.
  const part = task?.parts?.find((p) => p.key === h.key);
  const guard = part?.test_guard;
  const guardSha = guard?.request === h.id ? guard.code_sha : undefined;
  const runChecks = h.checkout?.run
    ? part?.check_outcomes?.filter((check) => check.run === h.checkout?.run)
    : undefined;
  const commitEntries = Object.entries(h.commits ?? {})
    .map(([repo, sha]) => [repo, typeof sha === "string" ? sha.trim() : ""] as const)
    .filter(([, sha]) => sha.length >= 7)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  const commit =
    commitEntries.find(([repo]) => repo === task?.repo) ??
    commitEntries.find(([, sha]) => sha === guardSha) ??
    commitEntries.find(([, sha]) => runChecks?.some((check) => check.code_sha === sha)) ??
    commitEntries[0];
  const commitSha =
    commit?.[1] ??
    (typeof h.proof === "string" && /^[0-9a-f]{7,40}$/i.test(h.proof.trim())
      ? h.proof.trim()
      : undefined);
  const gitSnapshot = mapGitSnapshot(h.git_snapshot);
  const baseSha = h.checkout?.base?.trim() || gitSnapshot?.baseSha || undefined;
  const guardPassed = commitSha && guard?.request === h.id && guard.code_sha === commitSha
    ? guard.passed : undefined;
  const checkOutcomes = commitSha
    ? runChecks
        ?.filter((check) => check.code_sha === commitSha)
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
    repo: commit?.[0] ?? gitSnapshot?.repo ?? task?.repo,
    baseSha,
    commitSha,
    gitSnapshot,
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
  rawTaskByCode: Map<string, { task: RawTask; code: string }>,
): DeskInboxItem {
  const integrationKey = [m.repo, m.source ?? "", m.target, m.sha]
    .map((value) => encodeURIComponent(value))
    .join(":");
  const taskLabel = m.tasks?.[0]?.trim();
  const matchedTask = taskLabel ? rawTaskByCode.get(taskLabel) : undefined;
  const commitSet = new Set([m.sha, ...(m.commits ?? [])]);
  const matchedPart = [...(matchedTask?.task.parts ?? [])].reverse().find((p) => {
    const repoSha = m.repo && p.commits?.[m.repo];
    return Boolean(p.request && p.request > 0 && repoSha && commitSet.has(repoSha));
  });
  const blockedReason = m.mergeBlocked?.trim() || (!m.canMerge ? "Ожидает синхронизации ветки" : undefined);

  return {
    id: `live-merge-${integrationKey}`,
    task: matchedTask?.code ?? (taskLabel || `MERGE-${integrationKey}`),
    part: matchedPart?.key,
    title: `Слияние ${m.source || m.sha.slice(0, 7)} → ${m.target}`,
    kind: "merge",
    level: "L4",
    risk: m.conflicts?.length ? "high" : "low",
    riskReason: blockedReason ?? "Все проверки пройдены, готово к слиянию A4",
    branch: m.source || m.target,
    commitSha: m.sha.slice(0, 7),
    unread: true,
    status: "pending",
    author: `Git · ${m.target}`,
    time: blockedReason ? "ожидает" : "готово",
    summary: `Коммитов: ${m.commits?.length ?? 1} · Задачи: ${(m.tasks ?? []).join(", ") || "—"}`,
    body: [
      blockedReason
        ? `Блокировка слияния: ${blockedReason}`
        : `Ветка готова к слиянию в **${m.target}** (режим: \`${m.mergeMode || "fast_forward"}\`).`,
    ],
    messages: [],
    unblocks: [],
    paths: matchedPart?.paths ?? [],
    timeline: [
      { label: "Приёмка части A2", time: "готово", state: "done" },
      { label: "Слияние A4", time: "сейчас", state: "current" },
    ],
    liveRef: {
      taskId: matchedTask?.task.id,
      requestId: matchedPart?.request ?? undefined,
      partKey: matchedPart?.key,
      merge: m,
      markdownBody: blockedReason
        ? `**Блокировка слияния:** ${blockedReason}`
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

function latestActivityAt(timestamps: (string | null | undefined)[]): string | undefined {
  let latest: string | undefined;
  let latestMs = -Infinity;
  for (const timestamp of timestamps) {
    if (!timestamp) continue;
    const ms = Date.parse(timestamp);
    if (ms > latestMs) {
      latest = timestamp;
      latestMs = ms;
    }
  }
  return latest;
}

function mapTask(t: RawTask, { code, branch }: WorkTaskIdentity, context: SnapshotContext): DeskTaskItem {
  const { lettersByTaskId, oobByTaskId, oobByLetterId, sessionModeForTask, risks, unblocksMap } = context;
  const sortedHistory = [...(t.history ?? [])].sort((a, b) => b.id - a.id);
  const specReview = sortedHistory.find((h) => h.openspec?.files?.length);
  const rawTaskLetters = lettersByTaskId.get(t.id) ?? [];
  const taskOob =
    oobByTaskId.get(t.id) ??
    oobByTaskId.get(code) ??
    oobByTaskId.get(formatTaskKey(t.number)) ??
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
  return {
    id: t.id,
    code,
    number: t.number,
    title: t.title,
    kind: t.kind,
    parent: t.parent ?? null,
    supersededBy: t.superseded_by ?? null,
    lastActivityAt: latestActivityAt([
      t.closed_at,
      ...sortedHistory.map((h) => h.at),
      ...taskLetters.map((l) => l.createdAt),
    ]),
    state: t.state || (t.kind === "group" ? "group" : "open"),
    closedStatus: t.closed_status,
    closedReason: t.closed_reason,
    verdict: t.verdict,
    branch,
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
  task: SnapshotTask,
  { code: taskCode, branch }: WorkTaskIdentity,
  { risks, unblocksMap, rev, sessionModeForTask }: SnapshotContext,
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
  const pendingParts = new Map(
    (task.parts ?? []).filter((p) => p.state === "review").map((p) => [p.key, p.request]),
  );

  for (const r of history) {
    const isPlan = !r.key;
    const activeRequestId = r.key ? pendingParts.get(r.key) : task.request;
    const isPending = !isTaskDone && !r.decision && activeRequestId === r.id &&
      (task.plan == null || r.plan === task.plan);
    // Per ADR-0002: both CP1 (plan) and CP2 (part review) are L2; L3 is reserved for critical_gate
    const level: DecisionLevel = "L2";
    const code = r.key ? `${taskCode} · ${r.key}` : taskCode;
    const reviewBranch = r.checkout?.branch?.trim() || branch;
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
      branch: reviewBranch,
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
        task: taskCode,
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
        branch: reviewBranch,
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
          { label: "Задача", time: taskCode, state: "done" },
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

export function mapSnapshotWork(context: SnapshotContext, taskPrefix?: string) {
  const { tasks, merges } = context;
  const items: DeskInboxItem[] = [];
  const reviews: DeskReviewItem[] = [];

  const sortedTasks = [...tasks].sort((a, b) => b.number - a.number);
  const rawTaskByCode = new Map<string, { task: RawTask; code: string }>();
  const mergeTargetByTaskCode = new Map<string, string>();
  for (const task of sortedTasks) {
    const code = formatTaskKey(task.number, taskPrefix);
    const entry = { task, code };
    rawTaskByCode.set(code, entry);
    rawTaskByCode.set(formatTaskKey(task.number), entry);
  }
  for (const m of merges) {
    items.push(mapMergeInboxItem(m, rawTaskByCode));
    const target = m.target?.trim();
    if (!target) continue;
    for (const label of m.tasks ?? []) {
      const code = rawTaskByCode.get(label.trim())?.code;
      if (code && !mergeTargetByTaskCode.has(code)) mergeTargetByTaskCode.set(code, target);
    }
  }

  const mappedTasks = sortedTasks.map((task) => {
    const code = formatTaskKey(task.number, taskPrefix);
    const branch = task.branch?.trim() ||
      task.runs?.find((run) => run.branch?.trim())?.branch.trim() ||
      mergeTargetByTaskCode.get(code) || "";
    const identity = { code, branch };
    if (!task.closed_status) appendTaskReviews(task, identity, context, items, reviews);
    return mapTask(task, identity, context);
  });

  // Sort reviews: pending first, then newest requestId
  reviews.sort((a, b) => {
    const ap = a.state === "pending" ? 0 : 1;
    const bp = b.state === "pending" ? 0 : 1;
    if (ap !== bp) return ap - bp;
    return (b.requestId ?? 0) - (a.requestId ?? 0);
  });
  return { items, reviews, tasks: mappedTasks };
}
