import type * as React from "react";
import { toast } from "sonner";
import type {
  Command,
  CommandRecord,
  DiffCommentInput,
  MergeBatchRequest,
  StateSnapshot,
} from "@/api/generated/model";
import {
  type DeskMergeRequest,
  isAbortError,
  isConflictError,
  isMergeBatchLimitError,
} from "./commands";
import { executeDeskDecisionWithOutcome } from "./decision-refresh";
import type { DeskInboxItem } from "./types";

const DEFAULT_ACTION_ERROR = "Ошибка отправки команды";

export type DecideVerdict = "approved" | "returned";

export interface DecideItemsOptions {
  cleanupWorktree?: boolean;
  diffComments?: DiffCommentInput[];
}

export interface DeskToastNotifier {
  success: (message: string, opts?: { description?: string }) => void;
  warning: (message: string, opts?: { description?: string }) => void;
  error: (message: string, opts?: { description?: string }) => void;
}

export interface RunDecideItemsDeps {
  liveReady: boolean;
  rev: number;
  snapshot?: StateSnapshot;
  defaultRepo: string;
  invalidateAll: (minRev?: number) => Promise<void> | void;
  invalidateState?: (minRev?: number) => Promise<void> | void;
  setDemoItems: React.Dispatch<React.SetStateAction<DeskInboxItem[]>>;
  setMergeErrorsByCode: React.Dispatch<React.SetStateAction<Record<string, string>>>;
  postAction: (data: Command) => Promise<unknown>;
  postMerge: (data: DeskMergeRequest) => Promise<unknown>;
  postMergeBatch?: (data: MergeBatchRequest) => Promise<unknown>;
  getCommandStatus?: (commandId: string, signal?: AbortSignal) => Promise<CommandRecord>;
  pollIntervalMs?: number;
  pollTimeoutMs?: number;
  signal?: AbortSignal;
  backgroundMerge?: boolean;
  notify?: DeskToastNotifier;
}

export function responseRev(res: unknown): number | undefined {
  const rev =
    res && typeof res === "object" && "rev" in res ? (res as { rev?: unknown }).rev : undefined;
  return typeof rev === "number" && Number.isSafeInteger(rev) && rev > 0 ? rev : undefined;
}

export function clearMergeErrorsForCodes(
  setMergeErrorsByCode: React.Dispatch<React.SetStateAction<Record<string, string>>>,
  codes: string[],
): void {
  if (codes.length === 0) return;
  setMergeErrorsByCode((prev) => {
    let changed = false;
    const next = { ...prev };
    for (const code of codes) {
      if (code in next) {
        delete next[code];
        changed = true;
      }
    }
    return changed ? next : prev;
  });
}

function formatMutationError(err: unknown): string {
  if (err instanceof Error && err.message.trim()) return err.message.trim();
  if (typeof err === "string" && err.trim()) return err.trim();
  return DEFAULT_ACTION_ERROR;
}

function isPendingProposalTarget(item: DeskInboxItem): boolean {
  const ref = item.liveRef;
  return Boolean(ref?.letterId) && !ref?.taskId && !ref?.requestId && !ref?.merge && !ref?.critical;
}

function formatReturnSuccessToast(count: number, allProposals: boolean): string {
  if (!allProposals) return `Возвращено на доработку (${count})`;
  return count > 1 ? `Отклонено предложений: ${count}` : "Предложение отклонено";
}

function formatDemoApproveToast(targets: DeskInboxItem[], count: number): string {
  return count > 1 ? `Утверждено писем: ${count}` : `Решение по ${targets[0]?.task} утверждено`;
}

function runDemoDecision(
  deps: RunDecideItemsDeps,
  targets: DeskInboxItem[],
  verdict: DecideVerdict,
  allProposals: boolean,
  notify: DeskToastNotifier,
): boolean {
  const ids = targets.map((t) => t.id);
  deps.setDemoItems((prev) =>
    prev.map((item) =>
      ids.includes(item.id) ? { ...item, status: verdict, unread: false } : item,
    ),
  );
  notify.success(
    verdict === "approved"
      ? formatDemoApproveToast(targets, ids.length)
      : formatReturnSuccessToast(ids.length, allProposals),
  );
  return true;
}

function hasExplicitRev(res: unknown): boolean {
  if (responseRev(res) !== undefined) return true;
  if (!res || typeof res !== "object" || !("result" in res)) return false;
  return responseRev((res as { result?: unknown }).result) !== undefined;
}

async function executeLiveDecision(
  deps: RunDecideItemsDeps,
  targets: DeskInboxItem[],
  verdict: DecideVerdict,
  reason?: string,
  options?: DecideItemsOptions,
): Promise<{
  nextRev: number;
  sawExplicitMergeRev: boolean;
  verified?: boolean;
  cleanupWarnings?: string[];
}> {
  let sawExplicitMergeRev = false;
  const trackRev = <T,>(res: T): T => {
    if (hasExplicitRev(res)) sawExplicitMergeRev = true;
    return res;
  };
  const getCommandStatus = deps.getCommandStatus;
  const postMergeBatch = deps.postMergeBatch;
  const outcome = await executeDeskDecisionWithOutcome(
    {
      targets,
      verdict,
      reason,
      initialRev: deps.rev,
      defaultRepo: deps.defaultRepo,
      cleanupWorktree: options?.cleanupWorktree,
      diffComments: options?.diffComments,
      backgroundMerge: deps.backgroundMerge,
      postAction: deps.postAction,
      postMerge: async (data) => trackRev(await deps.postMerge(data)),
      postMergeBatch: postMergeBatch
        ? async (data) => trackRev(await postMergeBatch(data))
        : undefined,
      getCommandStatus: getCommandStatus
        ? async (id, sig) => trackRev(await getCommandStatus(id, sig))
        : undefined,
      pollIntervalMs: deps.pollIntervalMs,
      pollTimeoutMs: deps.pollTimeoutMs,
      signal: deps.signal,
    },
    deps.snapshot,
  );
  return {
    nextRev: outcome.rev,
    sawExplicitMergeRev,
    verified: outcome.verified,
    cleanupWarnings: outcome.cleanupWarnings,
  };
}

async function invalidateAfterDecision(
  deps: RunDecideItemsDeps,
  targets: DeskInboxItem[],
  nextRev: number,
  sawExplicitMergeRev: boolean,
): Promise<void> {
  const hasMerge = targets.some((t) => Boolean(t.liveRef?.merge));
  if (hasMerge) {
    await deps.invalidateAll(sawExplicitMergeRev ? nextRev : undefined);
    return;
  }
  await (deps.invalidateState ?? deps.invalidateAll)(nextRev);
}

function resolveConflictTitle(targetCount: number, allProposals: boolean): string {
  if (targetCount > 1) return "Обработка остановлена";
  return allProposals ? "Предложение изменилось" : "Карточка изменилась";
}

function notifyConflictError(
  notify: DeskToastNotifier,
  targetCount: number,
  allProposals: boolean,
  msg: string,
): void {
  const detail = msg.replace(/\.+$/, "").trim();
  const generic = msg === DEFAULT_ACTION_ERROR || detail.startsWith("Карточка изменилась");
  const title = resolveConflictTitle(targetCount, allProposals);
  const guidance =
    targetCount > 1
      ? "Часть решений могла сохраниться. Проверьте оставшиеся карточки."
      : "Проверьте актуальную версию карточки и при необходимости повторите действие.";
  notify.warning(title, { description: generic ? guidance : `${detail}. ${guidance}` });
}

function recordMergeFailureErrors(
  setMergeErrorsByCode: RunDecideItemsDeps["setMergeErrorsByCode"],
  targets: DeskInboxItem[],
  verdict: DecideVerdict,
  msg: string,
): void {
  if (verdict !== "approved") return;
  const mergeCodes = targets
    .filter((t) => Boolean(t.liveRef?.merge))
    .map((t) => t.task)
    .filter(Boolean);
  if (mergeCodes.length === 0) return;
  setMergeErrorsByCode((prev) => {
    const next = { ...prev };
    for (const code of mergeCodes) next[code] = msg;
    return next;
  });
}

function formatFailureTitle(verdict: DecideVerdict, allProposals: boolean): string {
  if (verdict !== "returned") return "Не удалось выполнить действие";
  return allProposals ? "Не удалось отклонить предложение" : "Не удалось вернуть на доработку";
}

function notifyDecisionSuccess(
  notify: DeskToastNotifier,
  targetCount: number,
  verdict: DecideVerdict,
  allProposals: boolean,
  verified?: boolean,
  cleanupWarnings?: string[],
): void {
  if (verdict !== "approved") {
    notify.success(formatReturnSuccessToast(targetCount, allProposals));
    return;
  }
  const warnings = cleanupWarnings ?? [];
  if (verified === false) {
    const description =
      warnings.length > 0
        ? `Финальная проверка Git ещё не подтверждена — не повторяйте слияние. Предупреждения очистки: ${warnings.join("; ")}`
        : "Изменения применены, но финальная проверка Git ещё не подтверждена. Не повторяйте слияние — дождитесь обновления статуса или проверьте целевую ветку.";
    notify.warning(`Слияние применено, проверка Git не подтверждена (${targetCount})`, { description });
    return;
  }
  if (warnings.length > 0) {
    notify.warning(`Слияние применено с предупреждениями очистки (${targetCount})`, {
      description: `Не удалось завершить очистку worktree/ветки: ${warnings.join("; ")}`,
    });
    return;
  }
  notify.success(`Подтверждено в vrn-desk (${targetCount})`);
}

async function handleDecisionError(
  deps: RunDecideItemsDeps,
  targets: DeskInboxItem[],
  verdict: DecideVerdict,
  allProposals: boolean,
  notify: DeskToastNotifier,
  err: unknown,
): Promise<void> {
  const msg = formatMutationError(err);
  if (!isMergeBatchLimitError(err)) {
    await deps.invalidateAll();
  }
  if (isConflictError(err)) {
    notifyConflictError(notify, targets.length, allProposals, msg);
    return;
  }
  recordMergeFailureErrors(deps.setMergeErrorsByCode, targets, verdict, msg);
  notify.error(formatFailureTitle(verdict, allProposals), { description: msg });
}

export async function runDecideItems(
  deps: RunDecideItemsDeps,
  targets: DeskInboxItem[],
  verdict: DecideVerdict,
  reason?: string,
  options?: DecideItemsOptions,
): Promise<boolean> {
  const notify: DeskToastNotifier = deps.notify ?? toast;
  const allProposals = targets.length > 0 && targets.every(isPendingProposalTarget);

  if (!deps.liveReady) {
    return runDemoDecision(deps, targets, verdict, allProposals, notify);
  }

  const targetCodes = targets.map((t) => t.task).filter(Boolean);
  if (verdict === "approved") {
    clearMergeErrorsForCodes(deps.setMergeErrorsByCode, targetCodes);
  }

  try {
    const { nextRev, sawExplicitMergeRev, verified, cleanupWarnings } = await executeLiveDecision(
      deps,
      targets,
      verdict,
      reason,
      options,
    );
    clearMergeErrorsForCodes(deps.setMergeErrorsByCode, targetCodes);
    await invalidateAfterDecision(deps, targets, nextRev, sawExplicitMergeRev);
    notifyDecisionSuccess(notify, targets.length, verdict, allProposals, verified, cleanupWarnings);
    return true;
  } catch (err) {
    if (isAbortError(err) || deps.signal?.aborted) return false;
    await handleDecisionError(deps, targets, verdict, allProposals, notify, err);
    return false;
  }
}
