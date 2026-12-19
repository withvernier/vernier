import * as React from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  getCoordinatorDispatchLogs,
  getGetCoordinatorRunnersQueryKey,
  getGetCoordinatorStatusQueryKey,
  postCoordinatorDispatchesApprove,
  postCoordinatorDispatchesSkip,
  postCoordinatorDispatchRetry,
  postCoordinatorDispatchStop,
  postCoordinatorMode,
  postCoordinatorRefresh,
  postCoordinatorRunnerDryRun,
  postCoordinatorStopAll,
  putCoordinatorRunners,
  useGetCoordinatorRunners,
  useGetCoordinatorStatus,
} from "@/api/generated/desk";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import {
  normalizeDispatches,
  normalizeRunners,
  normalizeWaiting,
  type CoordinatorStatusResponse,
  type DryRunResult,
  type LogsResponse,
  type ModeRequest,
  type RunnersConfig,
} from "./types";

export interface CoordinatorLogStreamEvent {
  dispatchId: number;
  lines: string;
}

type CoordinatorLogListener = (event: CoordinatorLogStreamEvent) => void;
type CoordinatorRefreshListener = () => void;

const COORDINATOR_INVALIDATION_KINDS = new Set([
  "coordinator",
  "decision",
  "git",
  "revision",
  "pair_finish",
  "pair_abort",
  "runner",
]);

const MAX_BUFFER_CHARS = 120_000;

export const COORDINATOR_LIMITS_BOUNDS = {
  maxParallel: { min: 1, max: 32 },
  waveBudget: { min: 1, max: 100 },
} as const;

export interface CoordinatorLimitsValidation {
  valid: boolean;
  maxParallel: number | null;
  waveBudget: number | null;
  errors: {
    maxParallel?: string;
    waveBudget?: string;
  };
}

function parseLimitInt(raw: string | number): number | null {
  if (typeof raw === "number") return Number.isInteger(raw) ? raw : null;
  const trimmed = raw.trim();
  if (!/^-?\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export function validateCoordinatorLimits(
  maxParallelRaw: string | number,
  waveBudgetRaw: string | number,
): CoordinatorLimitsValidation {
  const maxParallel = parseLimitInt(maxParallelRaw);
  const waveBudget = parseLimitInt(waveBudgetRaw);
  const errors: CoordinatorLimitsValidation["errors"] = {};
  const mp = COORDINATOR_LIMITS_BOUNDS.maxParallel;
  const wb = COORDINATOR_LIMITS_BOUNDS.waveBudget;

  if (maxParallel === null || maxParallel < mp.min || maxParallel > mp.max) {
    errors.maxParallel = `Введите целое от ${mp.min} до ${mp.max}`;
  }
  if (waveBudget === null || waveBudget < wb.min || waveBudget > wb.max) {
    errors.waveBudget = `Введите целое от ${wb.min} до ${wb.max}`;
  }

  return {
    valid: !errors.maxParallel && !errors.waveBudget,
    maxParallel: errors.maxParallel ? null : maxParallel,
    waveBudget: errors.waveBudget ? null : waveBudget,
    errors,
  };
}

export function buildCoordinatorLimitsRequest(
  current: Pick<CoordinatorStatusResponse, "max_parallel" | "wave_budget"> | null | undefined,
  maxParallelRaw: string | number,
  waveBudgetRaw: string | number,
): ModeRequest | null {
  const check = validateCoordinatorLimits(maxParallelRaw, waveBudgetRaw);
  if (!check.valid || check.maxParallel === null || check.waveBudget === null) return null;
  if (
    current &&
    current.max_parallel === check.maxParallel &&
    current.wave_budget === check.waveBudget
  ) {
    return null;
  }
  return { max_parallel: check.maxParallel, wave_budget: check.waveBudget };
}

export function parseCoordinatorLogSSEPayload(
  rawData: unknown,
): CoordinatorLogStreamEvent | null {
  if (typeof rawData !== "string" || !rawData.trim()) return null;
  try {
    const parsed = JSON.parse(rawData) as {
      kind?: unknown;
      dispatch_id?: unknown;
      dispatchId?: unknown;
      id?: unknown;
      line?: unknown;
      lines?: unknown;
      chunk?: unknown;
      text?: unknown;
      stream?: unknown;
    };
    const rawId = parsed.dispatch_id ?? parsed.dispatchId ?? parsed.id;
    const dispatchId = typeof rawId === "number" ? rawId : Number(rawId);
    if (!Number.isFinite(dispatchId) || dispatchId <= 0) return null;
    const rawLine =
      typeof parsed.lines === "string"
        ? parsed.lines
        : typeof parsed.line === "string"
          ? parsed.line
          : typeof parsed.chunk === "string"
            ? parsed.chunk
            : typeof parsed.text === "string"
              ? parsed.text
              : "";
    if (!rawLine) return null;
    const prefix = parsed.stream === "stderr" && !rawLine.startsWith("[stderr]")
      ? "[stderr] "
      : "";
    return { dispatchId, lines: `${prefix}${rawLine}` };
  } catch {
    return null;
  }
}

export function attachCoordinatorSSE(
  source: DeskEventSourceLike,
  callbacks: {
    onStatusInvalidate: () => void;
    onLogChunk: (ev: CoordinatorLogStreamEvent) => void;
  },
  debounceMs = 180,
): () => void {
  let timer: ReturnType<typeof setTimeout> | null = null;

  const scheduleInvalidate = () => {
    if (timer !== null) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      callbacks.onStatusInvalidate();
    }, debounceMs);
  };

  const handleUpdate = (ev: Event) => {
    const rawData = (ev as MessageEvent).data;
    if (typeof rawData !== "string" || !rawData.trim()) return;
    try {
      const parsed = JSON.parse(rawData) as { kind?: unknown };
      const kind = typeof parsed.kind === "string" ? parsed.kind.trim().toLowerCase() : "";
      if (kind === "coordinator_log") {
        const logEvent = parseCoordinatorLogSSEPayload(rawData);
        if (logEvent) callbacks.onLogChunk(logEvent);
        return;
      }
      if (COORDINATOR_INVALIDATION_KINDS.has(kind)) {
        scheduleInvalidate();
      }
    } catch {
      // Ignore malformed SSE payloads
    }
  };

  const handleNamedLog = (ev: Event) => {
    const logEvent = parseCoordinatorLogSSEPayload((ev as MessageEvent).data);
    if (logEvent) callbacks.onLogChunk(logEvent);
  };

  source.addEventListener("update", handleUpdate);
  source.addEventListener("coordinator_log", handleNamedLog);
  source.onmessage = handleUpdate;

  return () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    source.removeEventListener("update", handleUpdate);
    source.removeEventListener("coordinator_log", handleNamedLog);
    source.onmessage = null;
    source.close();
  };
}

// Module-level ref-counted SSE hub so multiple coordinator UI surfaces share one EventSource.
let sharedSSECount = 0;
let sharedSSECleanup: (() => void) | null = null;
const refreshListeners = new Set<CoordinatorRefreshListener>();
const logListeners = new Set<CoordinatorLogListener>();

function subscribeSharedCoordinatorSSE(
  onRefresh: CoordinatorRefreshListener,
  onLog?: CoordinatorLogListener,
): () => void {
  refreshListeners.add(onRefresh);
  if (onLog) logListeners.add(onLog);
  sharedSSECount += 1;

  if (sharedSSECount === 1 && typeof EventSource !== "undefined") {
    const source = new EventSource("/api/events");
    sharedSSECleanup = attachCoordinatorSSE(source, {
      onStatusInvalidate: () => {
        refreshListeners.forEach((fn) => fn());
      },
      onLogChunk: (ev) => {
        logListeners.forEach((fn) => fn(ev));
      },
    });
  }

  return () => {
    refreshListeners.delete(onRefresh);
    if (onLog) logListeners.delete(onLog);
    sharedSSECount = Math.max(0, sharedSSECount - 1);
    if (sharedSSECount === 0 && sharedSSECleanup) {
      sharedSSECleanup();
      sharedSSECleanup = null;
    }
  };
}

export interface DispatchApprovalSelection {
  id: number;
  profileId: string;
}

interface ApprovalSummary {
  started: number;
  queued: number;
  failed: number;
}

function approvalMessage({ started, queued, failed }: ApprovalSummary, total: number) {
  const parts = [`Запущено ${started} из ${total}.`];
  if (queued) parts.push(`В очереди ${queued}.`);
  if (failed) parts.push(`Ошибок запуска ${failed}.`);
  if (started + queued + failed < total) parts.push("Подтверждены не все результаты. Проверьте список задач.");
  return parts.join(" ");
}

export async function approveDispatchesByProfile(
  selections: DispatchApprovalSelection[],
): Promise<ApprovalSummary> {
  const byProfile = new Map<string, number[]>();
  for (const item of selections) {
    const key = item.profileId.trim();
    const list = byProfile.get(key) ?? [];
    list.push(item.id);
    byProfile.set(key, list);
  }
  const summary = { started: 0, queued: 0, failed: 0 };
  for (const [profileId, ids] of byProfile) {
    try {
      const res = await postCoordinatorDispatchesApprove({ ids, profile_id: profileId || undefined });
      const pending = new Set(ids);
      for (const row of res.dispatches ?? []) {
        if (!pending.delete(row.id)) continue;
        if (["running", "completed", "stalled"].includes(row.status)) summary.started++;
        else if (row.status === "queued") summary.queued++;
        else if (row.status === "failed") summary.failed++;
      }
    } catch (err) {
      const reason = err instanceof Error ? err.message : "Ошибка запроса на запуск";
      throw new Error(`${approvalMessage(summary, selections.length)} ${reason}`);
    }
  }
  return summary;
}

function invalidateCoordinatorQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorStatusQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorRunnersQueryKey() });
}

type ActionRunner = <T>(
  actionKey: string,
  fn: () => Promise<T>,
  successMsg?: string,
) => Promise<T | null>;

function useActionRunner(): { busyAction: string | null; runAction: ActionRunner } {
  const [busyAction, setBusyAction] = React.useState<string | null>(null);
  const runAction = React.useCallback<ActionRunner>(async (actionKey, fn, successMsg) => {
    setBusyAction(actionKey);
    try {
      const result = await fn();
      if (successMsg) toast.success(successMsg);
      return result;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Ошибка операции координатора");
      return null;
    } finally {
      setBusyAction(null);
    }
  }, []);
  return { busyAction, runAction };
}

function useCoordinatorDispatchActions(queryClient: QueryClient, runAction: ActionRunner) {
  const approveSelections = React.useCallback(
    (selections: DispatchApprovalSelection[]) =>
      runAction("approve", async () => {
        try {
          const summary = await approveDispatchesByProfile(selections);
          const message = approvalMessage(summary, selections.length);
          if (summary.started === selections.length) toast.success(message);
          else if (summary.failed === selections.length) toast.error(message);
          else toast.warning(message);
          return summary.started;
        } finally {
          invalidateCoordinatorQueries(queryClient);
        }
      }),
    [queryClient, runAction],
  );

  const skipDispatches = React.useCallback(
    (ids: number[]) =>
      runAction(
        "skip",
        async () => {
          const res = await postCoordinatorDispatchesSkip({ ids });
          invalidateCoordinatorQueries(queryClient);
          return res;
        },
        ids.length === 1 ? "Предложение пропущено" : `Пропущено задач: ${ids.length}`,
      ),
    [queryClient, runAction],
  );

  const stopDispatch = React.useCallback(
    (id: number) =>
      runAction(
        `stop:${id}`,
        async () => {
          const res = await postCoordinatorDispatchStop(id);
          invalidateCoordinatorQueries(queryClient);
          return res;
        },
        `Запуск #${id} остановлен`,
      ),
    [queryClient, runAction],
  );

  const retryDispatch = React.useCallback(
    (id: number, profileId?: string) =>
      runAction(
        `retry:${id}`,
        async () => {
          const res = await postCoordinatorDispatchRetry(id, {
            profile_id: profileId || undefined,
          });
          invalidateCoordinatorQueries(queryClient);
          return res;
        },
        `Запуск #${id} отправлен на повтор`,
      ),
    [queryClient, runAction],
  );

  return { approveSelections, skipDispatches, stopDispatch, retryDispatch };
}

function useCoordinatorActions(queryClient: QueryClient) {
  const { busyAction, runAction } = useActionRunner();
  const dispatchActions = useCoordinatorDispatchActions(queryClient, runAction);

  const setStatusCache = React.useCallback(
    (next: CoordinatorStatusResponse) => {
      queryClient.setQueryData<CoordinatorStatusResponse>(
        getGetCoordinatorStatusQueryKey(),
        next,
      );
      return next;
    },
    [queryClient],
  );

  const setMode = React.useCallback(
    (req: ModeRequest) => {
      const isLimitsOnly =
        !req.mode && (req.max_parallel !== undefined || req.wave_budget !== undefined);
      return runAction(
        isLimitsOnly ? "limits" : "mode",
        async () => setStatusCache(await postCoordinatorMode(req)),
        isLimitsOnly ? "Лимиты координатора сохранены" : undefined,
      );
    },
    [runAction, setStatusCache],
  );

  const refreshPlan = React.useCallback(
    () =>
      runAction(
        "refresh",
        async () => setStatusCache(await postCoordinatorRefresh()),
        "План координатора обновлён",
      ),
    [runAction, setStatusCache],
  );

  const stopAll = React.useCallback(
    () =>
      runAction(
        "stop-all",
        async () => setStatusCache(await postCoordinatorStopAll()),
        "Все активные запуски остановлены, координатор на паузе",
      ),
    [runAction, setStatusCache],
  );

  const saveRunners = React.useCallback(
    (cfg: RunnersConfig) =>
      runAction(
        "save-runners",
        async () => {
          const res = await putCoordinatorRunners(cfg);
          queryClient.setQueryData(getGetCoordinatorRunnersQueryKey(), res);
          invalidateCoordinatorQueries(queryClient);
          return res;
        },
        "Настройки CLI-агентов сохранены",
      ),
    [queryClient, runAction],
  );

  const dryRunRunner = React.useCallback(
    (id: string): Promise<DryRunResult | null> =>
      runAction(`dry-run:${id}`, () => postCoordinatorRunnerDryRun(id)),
    [runAction],
  );

  return {
    busyAction,
    setMode,
    refreshPlan,
    stopAll,
    ...dispatchActions,
    saveRunners,
    dryRunRunner,
  };
}

export function useCoordinator(enabled: boolean) {
  const queryClient = useQueryClient();

  const statusQuery = useGetCoordinatorStatus({
    query: { enabled, retry: false, staleTime: 10_000 },
  });

  const runnersQuery = useGetCoordinatorRunners({
    query: { enabled, retry: false, staleTime: 20_000 },
  });

  React.useEffect(() => {
    if (!enabled) return;
    return subscribeSharedCoordinatorSSE(() => {
      invalidateCoordinatorQueries(queryClient);
    });
  }, [enabled, queryClient]);

  const status = enabled ? statusQuery.data ?? null : null;
  const dispatches = React.useMemo(() => normalizeDispatches(status), [status]);
  const waiting = React.useMemo(() => normalizeWaiting(status), [status]);
  const runners = React.useMemo(() => {
    const fromRunnersApi = normalizeRunners(runnersQuery.data?.runners);
    if (fromRunnersApi.length > 0) return fromRunnersApi;
    return normalizeRunners(status?.runners);
  }, [runnersQuery.data, status]);

  const defaultProfile =
    runnersQuery.data?.default_profile || status?.default_profile || "";
  const actions = useCoordinatorActions(queryClient);

  return {
    enabled,
    status,
    dispatches,
    waiting,
    runners,
    defaultProfile,
    isLoading: enabled && statusQuery.isPending && !statusQuery.isError,
    isError: enabled && statusQuery.isError,
    ...actions,
  };
}

export function appendLiveLogChunk(existing: string, chunk: string): string {
  if (!chunk) return existing;
  const separator = existing && !existing.endsWith("\n") ? "\n" : "";
  const combined = `${existing}${separator}${chunk}`;
  if (combined.length <= MAX_BUFFER_CHARS) return combined;
  return combined.slice(combined.length - MAX_BUFFER_CHARS);
}

export function useCoordinatorDispatchLogs(
  dispatchId: number | null,
  enabled: boolean,
  initialLogs?: LogsResponse | null,
) {
  const [logData, setLogData] = React.useState<LogsResponse | null>(
    () => initialLogs ?? null,
  );
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  const reload = React.useCallback(async () => {
    if (!enabled || !dispatchId) return;
    setLoading(true);
    setError(null);
    try {
      const res = await getCoordinatorDispatchLogs(dispatchId, { tail: 200 });
      setLogData(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Не удалось загрузить логи запуска");
    } finally {
      setLoading(false);
    }
  }, [dispatchId, enabled]);

  React.useEffect(() => {
    if (!dispatchId) {
      setLogData(initialLogs ?? null);
      setError(null);
      return;
    }
    if (initialLogs && initialLogs.dispatch_id === dispatchId) {
      setLogData(initialLogs);
      return;
    }
    void reload();
  }, [dispatchId, initialLogs, reload]);

  React.useEffect(() => {
    if (!enabled || !dispatchId) return;
    return subscribeSharedCoordinatorSSE(
      () => {
        void reload();
      },
      (chunk) => {
        if (chunk.dispatchId !== dispatchId) return;
        setLogData((prev) => ({
          dispatch_id: dispatchId,
          status: prev?.status ?? "running",
          log_path: prev?.log_path,
          lines: appendLiveLogChunk(prev?.lines ?? "", chunk.lines),
        }));
      },
    );
  }, [dispatchId, enabled, reload]);

  return { logData, loading, error, reload };
}
