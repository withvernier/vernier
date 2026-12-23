import type { StateSnapshot } from "@/api/generated/model";
import type { DeskOobCommit, DeskSessionMode, RiskLevel } from "@/data/mock-desk-types";
import { formatTaskKey } from "@/lib/task-prefix";
import { mapRawOobCommit, resolveSessionMode } from "./snapshot-provenance";
import { mapSnapshotThreads } from "./snapshot-threads";
import { mapSnapshotWork } from "./snapshot-work";
import type { DeskOptionImpact, RawDeskData, RawLetter, RawTask, RawTopLevelRun } from "./types";

type SnapshotContext = ReturnType<typeof readSnapshot>;

function readSnapshot(snapshot: StateSnapshot) {
  const raw = (snapshot.data ?? {}) as RawDeskData;
  const tasks = Array.isArray(raw.tasks) ? raw.tasks : [];
  const letters = Array.isArray(raw.letters) ? raw.letters : [];
  const topRuns = Array.isArray(raw.runs) ? raw.runs : [];
  const rawOobCommits = Array.isArray(raw.oob_commits) ? raw.oob_commits : [];
  const merges = Array.isArray(snapshot.merges) ? snapshot.merges : [];
  const risks = (snapshot.risks ?? {}) as Record<string, { tier?: RiskLevel; changed_lines?: number; file_count?: number }>;
  const unblocksMap = (snapshot.unblocks ?? {}) as Record<
    string,
    {
      tasks?: { task: string; title: string; reason?: string }[];
      by_option?: DeskOptionImpact[];
    }
  >;
  const taskById = new Map(tasks.map((t) => [t.id, t]));
  const rev = raw.rev ?? 0;

  const oobByLetterId = new Map<number, DeskOobCommit>();
  const oobByTaskId = new Map<string, DeskOobCommit>();
  for (const rawOob of rawOobCommits) {
    const mappedOob = mapRawOobCommit(rawOob);
    if (typeof mappedOob.letterId === "number") {
      oobByLetterId.set(mappedOob.letterId, mappedOob);
    }
    if (mappedOob.linkedTaskId && !oobByTaskId.has(mappedOob.linkedTaskId)) {
      oobByTaskId.set(mappedOob.linkedTaskId, mappedOob);
    }
  }

  const topRunsByTaskKey = new Map<string, RawTopLevelRun[]>();
  for (const r of topRuns) {
    const keys = [r.task_id?.trim(), r.task?.trim()].filter((k): k is string => Boolean(k));
    for (const k of keys) {
      const list = topRunsByTaskKey.get(k) ?? [];
      list.push(r);
      topRunsByTaskKey.set(k, list);
    }
  }

  const sessionModeForTask = (t: RawTask): DeskSessionMode | undefined =>
    resolveSessionMode([
      ...(t.runs ?? []),
      ...(topRunsByTaskKey.get(t.id) ?? []),
      ...(topRunsByTaskKey.get(formatTaskKey(t.number, snapshot.task_prefix)) ??
        topRunsByTaskKey.get(formatTaskKey(t.number)) ?? []),
    ]);

  const lettersByTaskId = new Map<string, RawLetter[]>();
  for (const l of letters) {
    if (!l.task) continue;
    const arr = lettersByTaskId.get(l.task) ?? [];
    arr.push(l);
    lettersByTaskId.set(l.task, arr);
  }
  return {
    tasks, letters, merges, risks, unblocksMap, taskById, rev,
    oobByLetterId, oobByTaskId, sessionModeForTask, lettersByTaskId,
  };
}

export type { SnapshotContext };

export function mapSnapshotToLiveItems(snapshot: StateSnapshot) {
  const snapshotContext = readSnapshot(snapshot);
  const { items, reviews, tasks } = mapSnapshotWork(snapshotContext, snapshot.task_prefix);
  // The thread mapper emits default-prefix keys for task-backed threads.
  const taskCodes = new Map(tasks.map((task) => [formatTaskKey(task.number), task.code]));
  const threads = mapSnapshotThreads(snapshotContext).map((item) => {
    const code = taskCodes.get(item.task);
    return code && code !== item.task ? { ...item, task: code } : item;
  });
  return { items: [...items, ...threads], reviews, tasks };
}
