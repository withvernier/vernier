import { getState } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import {
  type DecideItemsBatchOutcome,
  executeDecideItemsBatchWithOutcome,
  isConflictError,
} from "./commands";
import { DEFAULT_DESK_STATE_PARAMS } from "./detail";
import type { DeskInboxItem, RawDeskData } from "./types";

type Decision = Parameters<typeof executeDecideItemsBatchWithOutcome>[0];

function normalizeContextValue(value: unknown): unknown {
  if (value === null || value === undefined) return null;
  if (Array.isArray(value)) return value.map(normalizeContextValue);
  if (typeof value !== "object") return value;
  const out: Record<string, unknown> = {};
  for (const key of Object.keys(value).sort()) {
    const entry = (value as Record<string, unknown>)[key];
    if (entry !== null && entry !== undefined) {
      out[key] = normalizeContextValue(entry);
    }
  }
  return out;
}

// Compare the reviewed input, never just the label, part number or abbreviated SHA.
// Including the entire task also preserves the server's updated_rev check for
// new context on that task. Taking a proposal links the entire thread.
function decisionContext(snapshot: StateSnapshot, item: DeskInboxItem): string | undefined {
  const ref = item.liveRef;
  if (!snapshot.project || !ref || ref.merge || ref.critical || item.status !== "pending" ||
      item.quarantined || item.obsolete || item.oobCommit || item.supersededBy) return;

  const data = snapshot.data as RawDeskData;
  const scope = [
    snapshot.project, snapshot.projectId, snapshot.repositoryId, snapshot.scope,
    snapshot.active_branch, snapshot.base_branch, snapshot.repos?.[snapshot.project],
  ];
  if (item.level === "L2" && ref.requestId && ref.taskId && !ref.letterId) {
    const task = data.tasks?.find(t => t.id === ref.taskId);
    if (!task || task.closed_status || task.superseded_by) return;
    const review = task.history?.find(r => r.id === ref.requestId);
    if (!review || review.decision || (review.key || "") !== (ref.partKey || "")) return;
    const active = review.key
      ? task.parts?.find(p => p.key === review.key)?.request
      : task.request;
    if (active !== review.id) return;
    return JSON.stringify(normalizeContextValue([scope, task, data.letters?.filter(l => l.task === task.id),
      snapshot.risks?.[task.id], snapshot.risks?.[`task:${task.id}`]]));
  }
  if (item.level !== "L1" || !ref.letterId || ref.taskId || ref.requestId || ref.options?.length) return;
  const letter = data.letters?.find(l => l.id === ref.letterId);
  if (!letter || letter.status !== "pending" || letter.task || letter.obsolete || letter.private ||
      letter.critical || letter.options?.length || !letter.thread?.trim()) return;
  const thread = data.letters?.filter(l => l.thread?.trim() === letter.thread?.trim());
  if (data.oob_commits?.some(c => thread?.some(l => l.id === c.letter_id))) return;
  return JSON.stringify(normalizeContextValue([scope, thread]));
}

export async function executeDeskDecisionWithOutcome(
  input: Decision,
  snapshot?: StateSnapshot,
): Promise<DecideItemsBatchOutcome> {
  try {
    return await executeDecideItemsBatchWithOutcome(input);
  } catch (error) {
    if (!snapshot || input.verdict !== "approved" || input.targets.length !== 1 ||
        !isConflictError(error) || !(error instanceof Error) ||
        !error.message.startsWith("Карточка изменилась.")) throw error;

    const [item] = input.targets;
    const original = decisionContext(snapshot, item);
    if (!original || (snapshot.data as RawDeskData).rev !== input.initialRev) throw error;

    // An in-flight query may predate the rejected POST. Read a fresh snapshot
    // with the same summary params without changing the revision on the stale cache entry.
    const fresh = await getState(DEFAULT_DESK_STATE_PARAMS, { cache: "no-store" }).catch(() => undefined);
    const rev = (fresh?.data as RawDeskData | undefined)?.rev;
    if (!fresh || !rev || !Number.isSafeInteger(rev) || rev <= input.initialRev ||
        decisionContext(fresh, item) !== original) throw error;

    // A changed Rev needs a new command_id. This call cannot recursively retry.
    return executeDecideItemsBatchWithOutcome({ ...input, initialRev: rev });
  }
}

export async function executeDeskDecision(
  input: Decision,
  snapshot?: StateSnapshot,
): Promise<number> {
  const outcome = await executeDeskDecisionWithOutcome(input, snapshot);
  return outcome.rev;
}
