import type { StateSnapshot } from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import type { DeskInboxItem, RawDeskData, RawTask } from "./types";

type RawTaskWithUpdatedRev = RawTask & {
  updated_rev?: number | null;
};

export interface CardConflictIdentity {
  taskId?: string | null;
  partKey?: string | null;
  requestId?: number | null;
  taskUpdatedRev?: number | null;
}

export interface FreshConflictState {
  rev: number;
  identity?: CardConflictIdentity | null;
}

export interface DecideConflictRetryOptions {
  /** Expected identity of the card before the mutation (or per-item resolver). */
  expectedIdentity?:
    | CardConflictIdentity
    | ((item: DeskInboxItem) => CardConflictIdentity | null | undefined);
  /** Baseline snapshot used to derive expected card identity when expectedIdentity is omitted. */
  snapshot?: StateSnapshot;
  /** Fetches fresh global rev + card identity (or a fresh StateSnapshot) after a 409 Conflict. */
  fetchFreshState: (
    item: DeskInboxItem,
  ) => Promise<FreshConflictState | StateSnapshot | null | undefined>;
}

export interface RetryOnceOnGlobalRevDriftParams<T> {
  initialRev: number;
  expectedIdentity?: CardConflictIdentity | null;
  targetItem?: DeskInboxItem;
  fetchFreshState?: () => Promise<FreshConflictState | StateSnapshot | null | undefined>;
  execute: (rev: number, attempt: 1 | 2) => Promise<T>;
}

export function isConflictError(err: unknown): boolean {
  if (err instanceof DeskApiError) return err.status === 409;
  if (typeof err === "object" && err !== null && "status" in err) {
    return (err as { status?: unknown }).status === 409;
  }
  return false;
}

function isPositiveSafeInt(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function isNonNegativeSafeInt(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function normalizeOptionalString(value?: string | null): string {
  return (value ?? "").trim();
}

function isStateSnapshotLike(value: unknown): value is StateSnapshot {
  if (!value || typeof value !== "object") return false;
  const candidate = value as Record<string, unknown>;
  return "data" in candidate && typeof candidate.data === "object" && candidate.data !== null;
}

function isDeskInboxItem(
  target: Pick<CardConflictIdentity, "taskId" | "partKey"> | DeskInboxItem,
): target is DeskInboxItem {
  return "id" in target && "status" in target;
}

function resolveTargetIds(
  target: Pick<CardConflictIdentity, "taskId" | "partKey"> | DeskInboxItem,
): { taskId: string; partKey: string } {
  if (isDeskInboxItem(target)) {
    return {
      taskId: normalizeOptionalString(target.liveRef?.taskId),
      partKey: normalizeOptionalString(target.liveRef?.partKey ?? target.part),
    };
  }
  return {
    taskId: normalizeOptionalString(target.taskId),
    partKey: normalizeOptionalString(target.partKey),
  };
}

/**
 * Extracts `{ rev, identity }` for a target card from a `StateSnapshot`.
 * Fails closed (`identity: null`) if the task or target part is missing, closed, or superseded.
 */
export function extractCardConflictIdentityFromSnapshot(
  snapshot: StateSnapshot,
  target: Pick<CardConflictIdentity, "taskId" | "partKey"> | DeskInboxItem,
): FreshConflictState | null {
  const data = snapshot.data as RawDeskData | undefined;
  const rev = data?.rev;
  if (!isPositiveSafeInt(rev)) return null;

  const { taskId, partKey } = resolveTargetIds(target);
  if (!taskId) return null;

  const tasks = Array.isArray(data?.tasks) ? (data.tasks as RawTaskWithUpdatedRev[]) : [];
  const task = tasks.find((entry) => entry.id === taskId);
  if (!task || normalizeOptionalString(task.closed_status) || normalizeOptionalString(task.superseded_by)) {
    return { rev, identity: null };
  }

  let requestId: number | null = null;
  if (partKey && partKey.toLowerCase() !== "plan") {
    const part = Array.isArray(task.parts)
      ? task.parts.find((entry) => entry.key === partKey)
      : undefined;
    if (!part) {
      return { rev, identity: null };
    }
    requestId = isPositiveSafeInt(part.request) ? part.request : null;
  } else {
    requestId = isPositiveSafeInt(task.request) ? task.request : null;
  }

  const taskUpdatedRev = isNonNegativeSafeInt(task.updated_rev) ? task.updated_rev : null;

  return {
    rev,
    identity: {
      taskId,
      partKey: partKey || null,
      requestId,
      taskUpdatedRev,
    },
  };
}

/**
 * Fail-closed check: returns true ONLY when global `rev` strictly advanced
 * while the target card's `requestId` and `taskUpdatedRev` remained unchanged.
 */
export function isSafeGlobalRevDrift(
  currentRev: number,
  expected: CardConflictIdentity | null | undefined,
  fresh: FreshConflictState | null | undefined,
): boolean {
  if (!isNonNegativeSafeInt(currentRev) || !expected || !fresh) return false;
  if (!isPositiveSafeInt(fresh.rev) || fresh.rev <= currentRev) return false;
  if (!fresh.identity) return false;

  const expectedTaskId = normalizeOptionalString(expected.taskId);
  if (expectedTaskId && normalizeOptionalString(fresh.identity.taskId) !== expectedTaskId) {
    return false;
  }

  const expectedPartKey = normalizeOptionalString(expected.partKey);
  if (
    expectedPartKey &&
    fresh.identity.partKey !== undefined &&
    normalizeOptionalString(fresh.identity.partKey) !== expectedPartKey
  ) {
    return false;
  }

  const hasRequestAnchor = isPositiveSafeInt(expected.requestId);
  const hasUpdatedRevAnchor = isNonNegativeSafeInt(expected.taskUpdatedRev);
  if (!hasRequestAnchor && !hasUpdatedRevAnchor) {
    return false;
  }
  if (hasRequestAnchor && fresh.identity.requestId !== expected.requestId) {
    return false;
  }
  if (hasUpdatedRevAnchor && fresh.identity.taskUpdatedRev !== expected.taskUpdatedRev) {
    return false;
  }

  return true;
}

export function resolveExpectedCardIdentity(
  item: DeskInboxItem,
  options?: DecideConflictRetryOptions,
): CardConflictIdentity | null {
  if (!options) return null;
  if (typeof options.expectedIdentity === "function") {
    return options.expectedIdentity(item) ?? null;
  }
  if (options.expectedIdentity) {
    return options.expectedIdentity;
  }
  if (options.snapshot) {
    const extracted = extractCardConflictIdentityFromSnapshot(options.snapshot, item)?.identity;
    if (!extracted) return null;
    if (
      isPositiveSafeInt(item.liveRef?.requestId) &&
      isPositiveSafeInt(extracted.requestId) &&
      extracted.requestId !== item.liveRef.requestId
    ) {
      return null;
    }
    return extracted;
  }
  return null;
}

/**
 * Executes a mutation and, on `409 Conflict`, retries ONCE with a fresh global `rev`
 * if and only if the target card's `requestId` / `taskUpdatedRev` did not change.
 * Any real conflict, missing/stale fresh state, or second failure fails closed.
 */
export async function retryOnceOnGlobalRevDrift<T>(
  params: RetryOnceOnGlobalRevDriftParams<T>,
): Promise<T> {
  const { initialRev, expectedIdentity, targetItem, fetchFreshState, execute } = params;
  try {
    return await execute(initialRev, 1);
  } catch (err) {
    if (!isConflictError(err) || !fetchFreshState || !expectedIdentity) {
      throw err;
    }

    let rawFresh: FreshConflictState | StateSnapshot | null | undefined;
    try {
      rawFresh = await fetchFreshState();
    } catch {
      throw err;
    }

    const fresh = isStateSnapshotLike(rawFresh)
      ? extractCardConflictIdentityFromSnapshot(rawFresh, targetItem ?? expectedIdentity)
      : (rawFresh ?? null);

    if (!isSafeGlobalRevDrift(initialRev, expectedIdentity, fresh) || !fresh) {
      throw err;
    }

    return execute(fresh.rev, 2);
  }
}
