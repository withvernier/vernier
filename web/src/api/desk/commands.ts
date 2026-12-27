import { getCommandStatus } from "@/api/generated/desk";
import type {
  Command,
  CommandRecord,
  DiffCommentInput,
  MergeBatchItem,
  MergeBatchRequest,
  MergeRequest,
  StateSnapshot,
} from "@/api/generated/model";
import {
  type DecideConflictRetryOptions,
  isConflictError,
  resolveExpectedCardIdentity,
  retryOnceOnGlobalRevDrift,
} from "./conflict-retry";
import type { DeskInboxItem } from "./types";

export { isConflictError };
export type { DecideConflictRetryOptions };

export const DEFAULT_COMMAND_POLL_INTERVAL_MS = 400;
export const DEFAULT_COMMAND_POLL_TIMEOUT_MS = 15 * 60 * 1000;

const PENDING_COMMAND_STATUSES = new Set([
  "reserved",
  "running",
  "queued",
  "pending",
]);
const SUCCEEDED_COMMAND_STATUSES = new Set(["succeeded", "done", "completed"]);
const FAILED_COMMAND_STATUSES = new Set([
  "failed",
  "error",
  "canceled",
  "cancelled",
  "uncertain",
]);

function createAbortError(): Error {
  const err = new Error("Aborted");
  err.name = "AbortError";
  return err;
}

export function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === "AbortError";
}

function sleepWithSignal(ms: number, signal?: AbortSignal): Promise<void> {
  if (signal?.aborted) return Promise.reject(createAbortError());
  return new Promise((resolve, reject) => {
    const onAbort = () => {
      clearTimeout(timer);
      reject(createAbortError());
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, Math.max(0, ms));
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

function extractCommandError(record: { error?: unknown; result?: unknown }, fallback: string): string {
  if (typeof record.error === "string" && record.error.trim()) {
    return record.error.trim();
  }
  if (record.result && typeof record.result === "object") {
    const res = record.result as { error?: unknown; detail?: unknown };
    if (typeof res.error === "string" && res.error.trim()) return res.error.trim();
    if (typeof res.detail === "string" && res.detail.trim()) return res.detail.trim();
  }
  return fallback;
}

function unwrapSucceededCommandResult(record: CommandRecord & { rev?: unknown }): unknown {
  const recRev = record.rev;
  if (record.result && typeof record.result === "object" && !Array.isArray(record.result)) {
    if (!("rev" in record.result) && typeof recRev === "number" && Number.isFinite(recRev)) {
      return { ...(record.result as Record<string, unknown>), rev: recRev };
    }
    return record.result;
  }
  return record.result !== undefined && record.result !== null ? record.result : record;
}

export async function pollBackgroundCommand(params: {
  commandId: string;
  getCommandStatus?: (commandId: string, signal?: AbortSignal) => Promise<CommandRecord>;
  intervalMs?: number;
  timeoutMs?: number;
  signal?: AbortSignal;
}): Promise<unknown> {
  const {
    commandId,
    getCommandStatus: fetchStatus = (id, sig) =>
      getCommandStatus(id, sig ? { signal: sig } : undefined),
    intervalMs = DEFAULT_COMMAND_POLL_INTERVAL_MS,
    timeoutMs = DEFAULT_COMMAND_POLL_TIMEOUT_MS,
    signal,
  } = params;
  if (signal?.aborted) throw createAbortError();
  const deadline = Date.now() + Math.max(1, timeoutMs);
  const maxAttempts = Math.max(20, Math.ceil(Math.max(1, timeoutMs) / Math.max(1, intervalMs)) + 5);

  for (let attempt = 0; attempt < maxAttempts; attempt += 1) {
    if (signal?.aborted) throw createAbortError();
    const record = await fetchStatus(commandId, signal);
    const status = String(record?.status ?? "").trim().toLowerCase();
    if (SUCCEEDED_COMMAND_STATUSES.has(status)) {
      return unwrapSucceededCommandResult(record as CommandRecord & { rev?: unknown });
    }
    if (FAILED_COMMAND_STATUSES.has(status)) {
      throw new Error(extractCommandError(record, "Команда слияния завершилась ошибкой"));
    }
    if (!PENDING_COMMAND_STATUSES.has(status)) {
      throw new Error(
        extractCommandError(
          record,
          `Неизвестный статус команды слияния: ${record?.status || "empty"}`,
        ),
      );
    }
    const remaining = deadline - Date.now();
    if (remaining <= 0) {
      throw new Error("Превышено время ожидания фонового слияния. Проверьте статус в Git.");
    }
    await sleepWithSignal(Math.min(intervalMs, remaining), signal);
  }
  throw new Error("Превышено время ожидания фонового слияния. Проверьте статус в Git.");
}

export async function resolveMergeCommandResult(params: {
  response: unknown;
  commandId?: string;
  getCommandStatus?: (commandId: string, signal?: AbortSignal) => Promise<CommandRecord>;
  pollIntervalMs?: number;
  pollTimeoutMs?: number;
  signal?: AbortSignal;
  conflictRetry?: DecideConflictRetryOptions;
}): Promise<unknown> {
  const { response, commandId, getCommandStatus: fetchStatus, pollIntervalMs, pollTimeoutMs, signal } = params;
  if (!response || typeof response !== "object") return response;
  const r = response as Record<string, unknown>;
  const responseCommandId =
    typeof r.command_id === "string" && r.command_id.trim() ? r.command_id.trim() : undefined;
  const rawStatus = typeof r.status === "string" ? r.status.trim().toLowerCase() : "";

  if (rawStatus && SUCCEEDED_COMMAND_STATUSES.has(rawStatus)) {
    return unwrapSucceededCommandResult(r as unknown as CommandRecord & { rev?: unknown });
  }
  if (rawStatus && FAILED_COMMAND_STATUSES.has(rawStatus)) {
    throw new Error(extractCommandError(r, "Команда слияния завершилась ошибкой"));
  }

  const shouldPoll =
    r.pending === true ||
    (rawStatus !== "" && PENDING_COMMAND_STATUSES.has(rawStatus)) ||
    Boolean(responseCommandId && r.merged !== true && r.rev === undefined && r.pending !== false);

  if (!shouldPoll) return response;

  const targetCommandId = responseCommandId || commandId?.trim();
  if (!targetCommandId) {
    throw new Error("Не удалось определить command_id для фонового слияния");
  }
  return pollBackgroundCommand({
    commandId: targetCommandId,
    getCommandStatus: fetchStatus,
    intervalMs: pollIntervalMs,
    timeoutMs: pollTimeoutMs,
    signal,
  });
}

export function makeCommand(partial: Partial<Command> & { Action: string; Rev: number }): Command {
  return {
    Action: partial.Action,
    Answer: partial.Answer ?? "",
    Body: partial.Body ?? "",
    Branch: partial.Branch ?? "",
    Change: partial.Change ?? "",
    Decisions: partial.Decisions ?? null,
    Group: partial.Group ?? false,
    Holder: partial.Holder ?? "",
    ID: partial.ID ?? 0,
    Issue: partial.Issue ?? "",
    JiraBody: partial.JiraBody ?? "",
    Options: partial.Options ?? null,
    PDF: partial.PDF ?? null,
    Parent: partial.Parent ?? "",
    Part: partial.Part ?? "",
    Plan: partial.Plan ?? 0,
    Private: partial.Private ?? false,
    Publish: partial.Publish ?? false,
    Recipient: partial.Recipient ?? "",
    Replace: partial.Replace ?? false,
    Repo: partial.Repo ?? "",
    Rev: partial.Rev,
    Root: partial.Root ?? "",
    Rows: partial.Rows ?? null,
    Run: partial.Run ?? 0,
    SHA: partial.SHA ?? "",
    Sender: partial.Sender ?? "",
    Spec: partial.Spec ?? "",
    Task: partial.Task ?? "",
    Title: partial.Title ?? "",
    Verdict: partial.Verdict ?? "",
    command_id:
      partial.command_id ??
      (typeof crypto !== "undefined" && crypto.randomUUID
        ? crypto.randomUUID()
        : `cmd-${Date.now()}-${Math.random().toString(36).slice(2)}`),
    reason: partial.reason,
    status: partial.status,
    confirm_l3: partial.confirm_l3,
    page_sha256: partial.page_sha256,
    diff_comments: partial.diff_comments,
    ...(partial.approve_plan !== undefined
      ? { approve_plan: partial.approve_plan }
      : {}),
  };
}

function nextRevFromResponse(res: unknown, fallbackRev: number): number {
  if (res && typeof res === "object" && "rev" in res) {
    const candidate = (res as { rev?: unknown }).rev;
    if (typeof candidate === "number" && Number.isFinite(candidate)) {
      return candidate;
    }
  }
  return fallbackRev + 1;
}

export function resolveDefaultRepo(snap?: StateSnapshot): string {
  const project = snap?.project?.trim() ?? "";
  if (!project) return "";
  const repos = snap?.repos;
  if (
    repos &&
    Object.keys(repos).length > 0 &&
    !Object.hasOwn(repos, project)
  ) {
    return "";
  }
  return project;
}

export type DeskMergeRequest = MergeRequest & {
  cleanup_worktree?: boolean;
  background?: boolean;
};

function generateMergeCommandId(): string {
  return typeof crypto !== "undefined" && crypto.randomUUID
    ? crypto.randomUUID()
    : `merge-${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

function buildMergeRequest(params: {
  merge: NonNullable<NonNullable<DeskInboxItem["liveRef"]>["merge"]>;
  rev: number;
  cleanupWorktree: boolean;
  background: boolean;
}): DeskMergeRequest {
  const { merge: m, rev, cleanupWorktree, background } = params;
  return {
    repo: m.repo,
    target: m.target,
    sha: m.sha,
    source: m.source,
    targetHead: m.targetHead,
    syncHead: m.syncHead,
    updateCheckout: m.updateCheckout,
    rev,
    confirm_l4: true,
    cleanup_worktree: cleanupWorktree,
    background,
    command_id: generateMergeCommandId(),
  };
}

export function resolveMergeTaskKeys(targets: DeskInboxItem[]): string[] {
  return targets
    .filter((t) => Boolean(t.liveRef?.merge))
    .map((t) => t.task?.trim() || t.liveRef?.taskId?.trim() || t.id)
    .filter(Boolean);
}

function buildReturnMergeCommand(params: {
  item: DeskInboxItem;
  reason?: string;
  rev: number;
  defaultRepo?: string;
  diffComments?: DiffCommentInput[];
}): Command {
  const { item, reason, rev, defaultRepo, diffComments } = params;
  const merge = item.liveRef?.merge;
  const task = item.liveRef?.taskId?.trim() || merge?.tasks?.[0]?.trim() || "";
  const id = item.liveRef?.requestId ?? 0;
  const sha = merge?.sha?.trim() || merge?.commits?.[0]?.trim() || "";
  if (!task && id <= 0 && !sha) {
    throw new Error(
      `Не удалось определить целевой запрос для ${item.task || "элемента"} (нет task/requestId/sha)`,
    );
  }
  return makeCommand({
    Action: "return_merge",
    Task: task,
    Part: item.liveRef?.partKey?.trim() || item.part?.trim() || "",
    ID: id,
    SHA: sha,
    Repo: merge?.repo?.trim() || defaultRepo?.trim() || "",
    Body: reason ?? "",
    Rev: rev,
    diff_comments: diffComments?.length ? diffComments : undefined,
  });
}

export const MAX_ATOMIC_MERGE_BATCH_ITEMS = 24;

export class MergeBatchLimitError extends Error {
  constructor(count: number, limit = MAX_ATOMIC_MERGE_BATCH_ITEMS) {
    super(`Превышен лимит пакетного слияния: выбрано ${count} веток (максимум ${limit}). Выберите не более ${limit} веток и повторите слияние.`);
    this.name = "MergeBatchLimitError";
  }
}

export function isMergeBatchLimitError(err: unknown): boolean {
  return err instanceof MergeBatchLimitError || (err instanceof Error && err.name === "MergeBatchLimitError");
}

export interface DecideItemsBatchOutcome {
  rev: number;
  verified?: boolean;
  cleanupWarnings?: string[];
}

function sharedMergeTargetHeader(targets: DeskInboxItem[]) {
  if (targets.length < 2) return null;
  const first = targets[0]?.liveRef?.merge;
  const repo = first?.repo?.trim() ?? "";
  const target = first?.target?.trim() ?? "";
  const targetHead = first?.targetHead?.trim() ?? "";
  return repo && target && targetHead
    ? { repo, target, targetHead, updateCheckout: Boolean(first?.updateCheckout) }
    : null;
}

function hasSharedMergeTargetHead(targets: DeskInboxItem[]): boolean {
  const header = sharedMergeTargetHeader(targets);
  return Boolean(
    header &&
      targets.every((item) => {
        const m = item.liveRef?.merge;
        return (m?.repo?.trim() ?? "") === header.repo && (m?.target?.trim() ?? "") === header.target && (m?.targetHead?.trim() ?? "") === header.targetHead;
      }),
  );
}

function isCompatibleBatchMergeItem(
  item: DeskInboxItem,
  expected: { repo: string; target: string; targetHead: string; updateCheckout: boolean },
  seenSources: Set<string>,
): boolean {
  const merge = item.liveRef?.merge;
  if (!merge) return false;
  if (merge.canMerge === false) return false;
  if (merge.mergeBlocked?.trim()) return false;
  if (Array.isArray(merge.conflicts) && merge.conflicts.length > 0) return false;
  if (Array.isArray(merge.warnings) && merge.warnings.length > 0) return false;
  if ((merge.repo?.trim() ?? "") !== expected.repo) return false;
  if ((merge.target?.trim() ?? "") !== expected.target) return false;
  if ((merge.targetHead?.trim() ?? "") !== expected.targetHead) return false;
  if (Boolean(merge.updateCheckout) !== expected.updateCheckout) return false;
  const source = merge.source?.trim() ?? "";
  const sha = merge.sha?.trim() ?? "";
  if (!source || !sha || seenSources.has(source)) return false;
  seenSources.add(source);
  return true;
}

export function canUseAtomicMergeBatch(
  targets: DeskInboxItem[],
  verdict: "approved" | "returned",
): boolean {
  if (verdict !== "approved" || targets.length > MAX_ATOMIC_MERGE_BATCH_ITEMS) return false;
  const expected = sharedMergeTargetHeader(targets);
  if (!expected) return false;
  const seenSources = new Set<string>();
  return targets.every((item) => isCompatibleBatchMergeItem(item, expected, seenSources));
}

export function buildTaskMergeBatchRequest(params: {
  targets: DeskInboxItem[];
  rev: number;
  cleanupWorktree?: boolean;
  commandId?: string;
}): MergeBatchRequest {
  const { targets, rev, cleanupWorktree = false, commandId } = params;
  const first = targets[0]?.liveRef?.merge;
  if (!first) {
    throw new Error("Не удалось сформировать пакетное слияние: отсутствуют данные merge");
  }
  const items: MergeBatchItem[] = targets.map((item) => {
    const merge = item.liveRef?.merge;
    if (!merge) {
      throw new Error("Не удалось сформировать пакетное слияние: отсутствуют данные merge");
    }
    const syncHead = merge.syncHead?.trim();
    return {
      source: (merge.source ?? "").trim(),
      sha: merge.sha.trim(),
      ...(syncHead ? { syncHead } : {}),
    };
  });
  return {
    command_id: commandId ?? generateMergeCommandId(),
    rev,
    repo: first.repo.trim(),
    target: first.target.trim(),
    targetHead: (first.targetHead ?? "").trim(),
    updateCheckout: Boolean(first.updateCheckout),
    confirm_l4: true,
    cleanup_worktree: cleanupWorktree,
    items,
  };
}

export interface ExecuteDecideItemsBatchParams {
  targets: DeskInboxItem[];
  verdict: "approved" | "returned";
  reason?: string;
  initialRev: number;
  defaultRepo?: string;
  cleanupWorktree?: boolean;
  diffComments?: DiffCommentInput[];
  backgroundMerge?: boolean;
  postAction: (data: Command) => Promise<unknown>;
  postMerge: (data: DeskMergeRequest) => Promise<unknown>;
  postMergeBatch?: (data: MergeBatchRequest) => Promise<unknown>;
  getCommandStatus?: (commandId: string, signal?: AbortSignal) => Promise<CommandRecord>;
  pollIntervalMs?: number;
  pollTimeoutMs?: number;
  signal?: AbortSignal;
  conflictRetry?: DecideConflictRetryOptions;
}

function pushUniqueWarning(list: string[], raw: unknown, source?: string): void {
  const text = typeof raw === "string" ? raw.trim() : "";
  if (!text) return;
  const entry = source ? `${source}: ${text}` : text;
  if (!list.includes(entry)) list.push(entry);
}

function extractMergeOutcome(res: unknown, fallbackSource?: string): { verified?: boolean; cleanupWarnings: string[]; targetHead?: string } {
  if (!res || typeof res !== "object") return { cleanupWarnings: [] };
  const r = res as Record<string, unknown>;
  const verified = typeof r.verified === "boolean" ? r.verified : undefined;
  const targetHead = typeof r.targetHead === "string" && r.targetHead.trim() ? r.targetHead.trim() : undefined;
  const cleanupWarnings: string[] = [];
  pushUniqueWarning(cleanupWarnings, r.cleanup_warning, fallbackSource);
  const items = Array.isArray(r.mergedItems) ? r.mergedItems : Array.isArray(r.merged_items) ? r.merged_items : [];
  for (const item of items) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    const src = typeof rec.source === "string" ? rec.source.trim() : "";
    pushUniqueWarning(cleanupWarnings, rec.cleanup_warning, src || undefined);
  }
  return { verified, cleanupWarnings, targetHead };
}

function buildBatchOutcome(rev: number, verified?: boolean, cleanupWarnings?: string[]): DecideItemsBatchOutcome {
  return { rev, ...(verified !== undefined ? { verified } : {}), ...(cleanupWarnings && cleanupWarnings.length > 0 ? { cleanupWarnings } : {}) };
}

type SingleStepOutcome = DecideItemsBatchOutcome & { targetHead?: string };

async function executeSingleDecideItemAttempt(item: DeskInboxItem, curRev: number, params: ExecuteDecideItemsBatchParams): Promise<SingleStepOutcome> {
  const { verdict, reason, defaultRepo, cleanupWorktree = false, diffComments, backgroundMerge = true, postAction, postMerge, getCommandStatus: fetchCommandStatus, pollIntervalMs, pollTimeoutMs, signal } = params;
  if (item.liveRef?.merge) {
    if (verdict === "approved") {
      const req = buildMergeRequest({ merge: item.liveRef.merge, rev: curRev, cleanupWorktree, background: backgroundMerge });
      const initialRes = await postMerge(req);
      const res = await resolveMergeCommandResult({ response: initialRes, commandId: req.command_id, getCommandStatus: fetchCommandStatus, pollIntervalMs, pollTimeoutMs, signal });
      const { verified, cleanupWarnings, targetHead } = extractMergeOutcome(res, item.liveRef.merge.source?.trim() || undefined);
      return { ...buildBatchOutcome(nextRevFromResponse(res, curRev), verified, cleanupWarnings), targetHead };
    }
    const res = await postAction(buildReturnMergeCommand({ item, reason, rev: curRev, defaultRepo, diffComments }));
    return { rev: nextRevFromResponse(res, curRev) };
  }
  if (item.liveRef?.requestId) {
    const res = await postAction(makeCommand({ Action: verdict === "approved" ? "approve" : "return", ID: item.liveRef.requestId, Body: reason ?? "", Rev: curRev, confirm_l3: item.level === "L3" ? true : undefined, diff_comments: verdict === "returned" && diffComments?.length ? diffComments : undefined }));
    return { rev: nextRevFromResponse(res, curRev) };
  }
  if (item.liveRef?.critical && item.liveRef?.letterId) {
    if (verdict === "returned" && !reason?.trim()) throw new Error("Укажите, что доработать");
    const res = await postAction(makeCommand({ Action: "decide_critical", ID: item.liveRef.letterId, Task: item.liveRef.taskId ?? "", Plan: item.liveRef.critical.plan ?? 1, Part: item.liveRef.critical.part, Verdict: verdict === "approved" ? "approve" : "return", Body: reason ?? "", Rev: curRev, page_sha256: item.liveRef.critical.page_sha256 ?? "", confirm_l3: true }));
    return { rev: nextRevFromResponse(res, curRev) };
  }
  if (item.liveRef?.letterId) {
    const res = await postAction(makeCommand({ Action: verdict === "approved" ? "take" : "dismiss", ID: item.liveRef.letterId, Task: item.liveRef.taskId ?? "", Repo: verdict === "approved" ? (defaultRepo ?? "") : "", Body: reason ?? "", Rev: curRev }));
    return { rev: nextRevFromResponse(res, curRev) };
  }
  throw new Error(`Не удалось определить целевой запрос для ${item.task || "элемента"} (нет requestId/letterId)`);
}

async function executeSingleDecideItem(item: DeskInboxItem, curRev: number, params: ExecuteDecideItemsBatchParams): Promise<SingleStepOutcome> {
  const { conflictRetry, verdict } = params;
  if (!conflictRetry || (item.liveRef?.merge && verdict === "approved")) {
    return executeSingleDecideItemAttempt(item, curRev, params);
  }
  const expectedIdentity = resolveExpectedCardIdentity(item, conflictRetry);
  return retryOnceOnGlobalRevDrift({
    initialRev: curRev,
    expectedIdentity,
    targetItem: item,
    fetchFreshState: () => conflictRetry.fetchFreshState(item),
    execute: (rev) => executeSingleDecideItemAttempt(item, rev, params),
  });
}

export async function executeDecideItemsBatchWithOutcome(params: ExecuteDecideItemsBatchParams): Promise<DecideItemsBatchOutcome> {
  const { targets, verdict, initialRev, cleanupWorktree = false, postMergeBatch, getCommandStatus: fetchCommandStatus, pollIntervalMs, pollTimeoutMs, signal } = params;
  if (verdict === "approved" && targets.length > MAX_ATOMIC_MERGE_BATCH_ITEMS && hasSharedMergeTargetHead(targets)) {
    throw new MergeBatchLimitError(targets.length);
  }
  let curRev = initialRev;
  if (postMergeBatch && canUseAtomicMergeBatch(targets, verdict)) {
    const req = buildTaskMergeBatchRequest({ targets, rev: curRev, cleanupWorktree });
    const initialRes = await postMergeBatch(req);
    const res = await resolveMergeCommandResult({ response: initialRes, commandId: req.command_id, getCommandStatus: fetchCommandStatus, pollIntervalMs, pollTimeoutMs, signal });
    const { verified, cleanupWarnings } = extractMergeOutcome(res);
    return buildBatchOutcome(nextRevFromResponse(res, curRev), verified, cleanupWarnings);
  }
  let verified: boolean | undefined;
  const cleanupWarnings: string[] = [];
  const latestTargetHead = new Map<string, string>();
  for (const item of targets) {
    const merge = item.liveRef?.merge;
    const repo = merge?.repo?.trim() ?? "";
    const target = merge?.target?.trim() ?? "";
    const mergeKey = repo && target ? `${repo}\0${target}` : "";
    const freshHead = mergeKey ? latestTargetHead.get(mergeKey) : undefined;
    const effectiveItem = merge && freshHead ? { ...item, liveRef: { ...item.liveRef, merge: { ...merge, targetHead: freshHead } } } : item;
    const step = await executeSingleDecideItem(effectiveItem, curRev, params);
    curRev = step.rev;
    if (mergeKey && step.targetHead) latestTargetHead.set(mergeKey, step.targetHead);
    if (step.verified === false) verified = false;
    else if (step.verified === true && verified === undefined) verified = true;
    for (const warning of step.cleanupWarnings ?? []) {
      if (!cleanupWarnings.includes(warning)) cleanupWarnings.push(warning);
    }
  }
  return buildBatchOutcome(curRev, verified, cleanupWarnings);
}

export async function executeDecideItemsBatch(params: ExecuteDecideItemsBatchParams): Promise<number> {
  return (await executeDecideItemsBatchWithOutcome(params)).rev;
}
