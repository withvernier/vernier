import * as React from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { DeskApiError } from "@/api/mutator";
import { invalidateDeskState } from "@/api/desk/sse";
import {
  getGetCoordinatorCardsQueryKey, getGetCoordinatorChiefStatusQueryKey,
  getGetCoordinatorIntakeQueryKey, getGetCoordinatorStatusQueryKey, getGetStateQueryKey,
  postCoordinatorCardDecide, postCoordinatorChiefSessionReset, postCoordinatorChiefWake,
  postCoordinatorDispatchResume, postCoordinatorIntakeEnqueue,
  useGetCoordinatorCards, useGetCoordinatorChiefStatus, useGetCoordinatorIntake,
} from "@/api/generated/desk";
import {
  attachChiefCoordinatorSSE, getChiefUnreadCount, incrementChiefUnread,
  markChiefRead, parseChiefSSEPayload, subscribeChiefUnread, subscribeSharedChiefSSE,
  type ChiefSSEEvent,
} from "./chief-sse";
import { t } from "@/lib/i18n";
import { readScopedStorageItem, writeScopedStorageItem } from "@/lib/scoped-storage";
import { useChiefStream, type ChiefLiveTurnState, type CoordinatorChiefCancelTurnResponse } from "./use-chief-stream";
import {
  getResumableDispatches, type ChiefChatEntry, type CoordinatorActionCardView,
  type CoordinatorCardDecideRequest, type CoordinatorCardDecideResponse,
  type CoordinatorChiefStatusResponse, type CoordinatorChiefWakeRequest,
  type CoordinatorChiefWakeResponse, type CoordinatorIntakeEnqueueRequest,
  type CoordinatorIntakeJobView, type CoordinatorSessionView, type Dispatch, type ResumeRequest,
} from "./types";
import { useCoordinatorUIStore } from "./ui-store";
import { useChiefChatHistory, type ChiefHistorySyncReason } from "./use-chief-chat-history";

export {
  attachChiefCoordinatorSSE, getChiefUnreadCount, incrementChiefUnread,
  markChiefRead, parseChiefSSEPayload, subscribeChiefUnread, type ChiefSSEEvent,
};

const CHIEF_PROFILE_STORAGE_KEY = "vrn.coordinator.chief_profile";
const INTAKE_PROFILE_STORAGE_KEY = "vrn.coordinator.intake_profile";

function readStoredProfile(key: string): string {
  return readScopedStorageItem(key) ?? "";
}

function writeStoredProfile(key: string, value: string): void {
  writeScopedStorageItem(key, value || null);
}

export function isConflict409Error(err: unknown): boolean {
  if (err instanceof DeskApiError && err.status === 409) return true;
  if (!err || typeof err !== "object") return false;
  const record = err as { status?: unknown; code?: unknown; message?: unknown };
  if (record.status === 409 || record.code === 409) return true;
  if (typeof record.code === "string" && record.code.toLowerCase() === "conflict") return true;
  const msg = typeof record.message === "string" ? record.message.toLowerCase() : "";
  return msg.includes("409") || msg.includes("conflict") || msg.includes("expired") || msg.includes("state_digest");
}

function invalidateChiefQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorCardsQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorIntakeQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorStatusQueryKey() });
}

export function buildTurnChatEntry(
  turn: CoordinatorChiefWakeResponse["turn"],
  res?: CoordinatorChiefWakeResponse,
): ChiefChatEntry {
  const isRunningOrCancelled = turn.status === "running" || turn.status === "cancelled";
  const summary = isRunningOrCancelled
    ? turn.turn_summary?.trim() || ""
    : turn.turn_summary?.trim() ||
      turn.error_message?.trim() ||
      (res?.silent
        ? "Шеф-Координатор проверил состояние: вмешательство не требуется."
        : `Ход #${turn.id} (${turn.status})`);
  return {
    id: `turn-${turn.id}`,
    role: "chief",
    text: summary,
    timestamp: turn.ended_at || turn.started_at,
    turn,
    silent: res?.silent,
    deferredCount: res?.deferred_count,
    rejectedCards: Array.isArray(res?.rejected_cards) ? res.rejected_cards : undefined,
    cardsCount: Array.isArray(res?.cards) ? res.cards.length : undefined,
  };
}

function useChiefProfilePrefs(chiefStatus: CoordinatorChiefStatusResponse | null) {
  const [storedChief, setStoredChief] = React.useState(() => readStoredProfile(CHIEF_PROFILE_STORAGE_KEY));
  const [storedIntake, setStoredIntake] = React.useState(() => readStoredProfile(INTAKE_PROFILE_STORAGE_KEY));
  const setChiefProfile = React.useCallback((profileId: string) => {
    const trimmed = profileId.trim();
    setStoredChief(trimmed);
    writeStoredProfile(CHIEF_PROFILE_STORAGE_KEY, trimmed);
  }, []);
  const setIntakeProfile = React.useCallback((profileId: string) => {
    const trimmed = profileId.trim();
    setStoredIntake(trimmed);
    writeStoredProfile(INTAKE_PROFILE_STORAGE_KEY, trimmed);
  }, []);
  return {
    chiefProfile: storedChief || chiefStatus?.settings?.chief_profile || "",
    intakeProfile: storedIntake || chiefStatus?.settings?.intake_profile || "",
    setChiefProfile,
    setIntakeProfile,
  };
}

function isTurnCancelError(err: unknown, cancelRequested: boolean): boolean {
  if (cancelRequested) return true;
  if (err instanceof DOMException && err.name === "AbortError") return true;
  return err instanceof Error && err.message.toLowerCase().includes("context canceled");
}

function useChiefTurnActions(
  queryClient: QueryClient,
  chiefProfile: string,
  setBusyAction: (v: string | null) => void,
  setChatEntries: React.Dispatch<React.SetStateAction<ChiefChatEntry[]>>,
  setExpiredCardIds: React.Dispatch<React.SetStateAction<Record<number, string>>>,
  onTurnMutated: (turn?: CoordinatorChiefWakeResponse["turn"], cards?: CoordinatorActionCardView[]) => void,
  onSessionReset: () => void,
  streamCancelTurn: (turnId?: number) => Promise<CoordinatorChiefCancelTurnResponse | null>,
) {
  const abortRef = React.useRef<AbortController | null>(null);
  const cancelRequestedRef = React.useRef(false);
  const [runningSinceMs, setRunningSinceMs] = React.useState<number | null>(null);

  const cancelTurn = React.useCallback(
    async (turnId?: number): Promise<CoordinatorChiefCancelTurnResponse | null> => {
      cancelRequestedRef.current = true;
      const res = await streamCancelTurn(turnId);
      if ((!res || !res.cancelled) && abortRef.current) {
        abortRef.current.abort();
        abortRef.current = null;
        setRunningSinceMs(null);
        setBusyAction(null);
      } else if (res === null) {
        cancelRequestedRef.current = false;
      }
      invalidateChiefQueries(queryClient);
      onTurnMutated();
      return res;
    },
    [streamCancelTurn, setBusyAction, queryClient, onTurnMutated],
  );

  const abortWake = React.useCallback(() => { void cancelTurn(); }, [cancelTurn]);

  const wakeChief = React.useCallback(
    async (req: CoordinatorChiefWakeRequest): Promise<CoordinatorChiefWakeResponse | null> => {
      const instruction = req.instruction?.trim() ?? "";
      abortRef.current?.abort();
      cancelRequestedRef.current = false;
      const controller = new AbortController();
      abortRef.current = controller;
      setBusyAction("chief-wake");
      setRunningSinceMs(Date.now());
      if (instruction) {
        setChatEntries((prev) => [
          ...prev,
          { id: `op-${Date.now()}`, role: "operator", text: instruction, timestamp: new Date().toISOString() },
        ]);
      }
      try {
        const res = await postCoordinatorChiefWake(
          { ...req, profile_id: req.profile_id || chiefProfile || undefined },
          { signal: controller.signal },
        );
        setChatEntries((prev) => [...prev.filter((e) => e.turn?.id !== res.turn.id), buildTurnChatEntry(res.turn, res)]);
        setExpiredCardIds({});
        invalidateChiefQueries(queryClient);
        onTurnMutated(res.turn, Array.isArray(res.cards) ? res.cards : undefined);
        return res;
      } catch (err) {
        if (isTurnCancelError(err, cancelRequestedRef.current)) {
          invalidateChiefQueries(queryClient);
          onTurnMutated();
          toast.info(t("coordinator.chatTurnCancelledToast"));
          return null;
        }
        toast.error(err instanceof Error ? err.message : "Не удалось выполнить ход Шеф-Координатора");
        return null;
      } finally {
        cancelRequestedRef.current = false;
        if (abortRef.current === controller) abortRef.current = null;
        setRunningSinceMs(null);
        setBusyAction(null);
      }
    },
    [chiefProfile, queryClient, setBusyAction, setChatEntries, setExpiredCardIds, onTurnMutated],
  );

  const resetSession = React.useCallback(
    async (reason?: string): Promise<CoordinatorChiefStatusResponse | null> => {
      setBusyAction("chief-reset");
      try {
        const res = await postCoordinatorChiefSessionReset({ reason: reason?.trim() || "Ручной сброс из UI" });
        queryClient.setQueryData(getGetCoordinatorChiefStatusQueryKey(), res);
        setChatEntries([{ id: `sys-reset-${Date.now()}`, role: "system", text: "Начата новая сессия агента.", timestamp: new Date().toISOString() }]);
        invalidateChiefQueries(queryClient);
        onSessionReset();
        toast.success("Сессия агента сброшена");
        return res;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : "Ошибка сброса сессии Шефа");
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction, setChatEntries, onSessionReset],
  );

  return { wakeChief, abortWake, cancelTurn, resetSession, runningSinceMs };
}

function useChiefCardAndIntakeActions(
  queryClient: QueryClient,
  setBusyAction: (v: string | null) => void,
  setExpiredCardIds: React.Dispatch<React.SetStateAction<Record<number, string>>>,
) {
  const runSimple = React.useCallback(
    async <T,>(key: string, fn: () => Promise<T>, okMsg: (res: T) => string, errMsg: string): Promise<T | null> => {
      setBusyAction(key);
      try {
        const res = await fn();
        invalidateChiefQueries(queryClient);
        toast.success(okMsg(res));
        return res;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : errMsg);
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction],
  );

  const decideCard = React.useCallback(
    async (id: number, req: CoordinatorCardDecideRequest): Promise<CoordinatorCardDecideResponse | null> => {
      setBusyAction(`card:${id}`);
      try {
        const res = await postCoordinatorCardDecide(id, req);
        setExpiredCardIds((prev) => {
          if (!(id in prev)) return prev;
          const next = { ...prev };
          delete next[id];
          return next;
        });
        invalidateChiefQueries(queryClient);
        if (req.decision === "accept") void invalidateDeskState(queryClient);
        toast.success(req.decision === "accept" ? res.execution_note || "Карточка принята" : "Карточка отклонена");
        return res;
      } catch (err) {
        if (isConflict409Error(err)) {
          const msg = err instanceof Error ? err.message : "Состояние проекта изменилось (409). Пересоберите карточку.";
          setExpiredCardIds((prev) => ({ ...prev, [id]: msg }));
          invalidateChiefQueries(queryClient);
          void invalidateDeskState(queryClient);
          toast.warning("Карточка устарела (409) — пересоберите план Шефа");
          return null;
        }
        toast.error(err instanceof Error ? err.message : "Ошибка решения по карточке");
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction, setExpiredCardIds],
  );

  const enqueueIntake = React.useCallback(
    (req: CoordinatorIntakeEnqueueRequest) =>
      runSimple("intake-enqueue", () => postCoordinatorIntakeEnqueue(req), (r) => `Intake #${r.id} поставлен в очередь`, "Ошибка отправки в Intake"),
    [runSimple],
  );

  const resumeDispatch = React.useCallback(
    (id: number, req?: ResumeRequest) =>
      runSimple(`resume:${id}`, () => postCoordinatorDispatchResume(id, req ?? {}), () => `Запуск #${id} продолжен`, `Ошибка продолжения запуска #${id}`),
    [runSimple],
  );

  const resumeInterrupted = React.useCallback(
    async (dispatches: Dispatch[]): Promise<number> => {
      const targets = getResumableDispatches(dispatches);
      if (targets.length === 0) return 0;
      setBusyAction("resume-all");
      let resumed = 0;
      try {
        for (const d of targets) {
          await postCoordinatorDispatchResume(d.id, { profile_id: d.profile_id || undefined });
          resumed += 1;
        }
        invalidateChiefQueries(queryClient);
        toast.success(`Продолжено прерванных запусков: ${resumed}`);
        return resumed;
      } catch (err) {
        invalidateChiefQueries(queryClient);
        toast.error(err instanceof Error ? err.message : "Ошибка группового продолжения");
        return resumed;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction],
  );

  return { decideCard, enqueueIntake, resumeDispatch, resumeInterrupted };
}

export interface UseChiefCoordinatorOptions {
  streamEnabled?: boolean;
  loadHistory?: boolean;
  loadCards?: boolean;
  loadIntake?: boolean;
  projectKey?: string | null;
}

export interface UseChiefCoordinatorResult {
  chiefStatus: CoordinatorChiefStatusResponse | null;
  cards: CoordinatorActionCardView[];
  cardsStateDigest: string;
  intakeJobs: CoordinatorIntakeJobView[];
  chatEntries: ChiefChatEntry[];
  sessions: CoordinatorSessionView[];
  selectedSessionId: number | null;
  setSelectedSessionId: (id: number | null) => void;
  historySession: CoordinatorSessionView | null;
  historyLoading: boolean;
  hasMoreHistory: boolean;
  loadingMoreHistory: boolean;
  loadOlderHistory: () => Promise<boolean>;
  expiredCardIds: Record<number, string>;
  unreadCount: number;
  busyAction: string | null;
  runningSinceMs: number | null;
  liveTurn: ChiefLiveTurnState | null;
  liveTurns: Record<number, ChiefLiveTurnState>;
  streamConnected: boolean;
  chiefProfile: string;
  intakeProfile: string;
  setChiefProfile: (profileId: string) => void;
  setIntakeProfile: (profileId: string) => void;
  markRead: () => void;
  wakeChief: (req: CoordinatorChiefWakeRequest) => Promise<CoordinatorChiefWakeResponse | null>;
  abortWake: () => void;
  cancelTurn: (turnId?: number) => Promise<CoordinatorChiefCancelTurnResponse | null>;
  resetSession: (reason?: string) => Promise<CoordinatorChiefStatusResponse | null>;
  decideCard: (id: number, req: CoordinatorCardDecideRequest) => Promise<CoordinatorCardDecideResponse | null>;
  rebuildExpiredCard: (card: CoordinatorActionCardView) => Promise<CoordinatorChiefWakeResponse | null>;
  enqueueIntake: (req: CoordinatorIntakeEnqueueRequest) => Promise<CoordinatorIntakeJobView | null>;
  resumeDispatch: (id: number, req?: ResumeRequest) => Promise<Dispatch | null>;
  resumeInterrupted: (dispatches: Dispatch[]) => Promise<number>;
}

export function useChiefCoordinatorBadge(enabled: boolean) {
  const queryClient = useQueryClient();
  const unreadEvents = useCoordinatorUIStore((s) => s.chiefUnreadCount);
  const statusQuery = useGetCoordinatorChiefStatus({
    query: { enabled, staleTime: 8_000, retry: false, refetchOnWindowFocus: false },
  });
  React.useEffect(() => {
    if (!enabled) return;
    return subscribeSharedChiefSSE((ev) => {
      if (ev.kind === "coordinator_card" || ev.kind === "coordinator_turn") {
        void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
      }
    });
  }, [enabled, queryClient]);
  const chiefStatus = enabled ? (statusQuery.data ?? null) : null;
  const pendingCards = chiefStatus?.pending_cards ?? 0;
  return { chiefStatus, pendingCards, unreadCount: Math.max(unreadEvents, pendingCards) };
}

function mergeChiefChatEntries(
  historyEntries: ChiefChatEntry[],
  localEntries: ChiefChatEntry[],
  isViewingActiveSession: boolean,
): ChiefChatEntry[] {
  if (historyEntries.length === 0) return isViewingActiveSession ? localEntries : [];
  if (!isViewingActiveSession) return historyEntries;
  const seenTurnIds = new Set(
    historyEntries.map((e) => e.turn?.id).filter((id): id is number => typeof id === "number"),
  );
  const seenOpTexts = new Set(
    historyEntries.filter((e) => e.role === "operator").map((e) => e.text.trim()),
  );
  const pendingLocals = localEntries.filter((e) => {
    if (e.turn?.id && seenTurnIds.has(e.turn.id)) return false;
    if (e.role === "operator" && seenOpTexts.has(e.text.trim())) return false;
    return true;
  });
  return [...historyEntries, ...pendingLocals];
}

function useChiefStreamFallbackSync(params: {
  streamEnabled: boolean;
  connected: boolean;
  busyAction: string | null;
  hasActiveLiveTurn: boolean;
  chatEntries: ChiefChatEntry[];
  latestTurn?: CoordinatorChiefStatusResponse["latest_turn"];
  reconcileTurns: (turns: ReadonlyArray<{ id: number; status: string }>) => void;
  queryClient: QueryClient;
  bumpHistory: () => void;
}) {
  const {
    streamEnabled, connected, busyAction, hasActiveLiveTurn,
    chatEntries, latestTurn, reconcileTurns, queryClient, bumpHistory,
  } = params;
  React.useEffect(() => {
    const known: Array<{ id: number; status: string }> = [];
    for (const entry of chatEntries) {
      if (entry.turn?.id) known.push({ id: entry.turn.id, status: entry.turn.status });
    }
    if (latestTurn?.id) known.push({ id: latestTurn.id, status: latestTurn.status });
    if (known.length > 0) reconcileTurns(known);
  }, [chatEntries, latestTurn, reconcileTurns]);

  const hasRunningHistoryTurn = chatEntries.some(
    (e) => e.role === "chief" && e.turn?.status === "running",
  );
  React.useEffect(() => {
    if (!streamEnabled || connected) return;
    if (busyAction !== "chief-wake" && !hasActiveLiveTurn && !hasRunningHistoryTurn) return;
    const timer = setInterval(() => {
      invalidateChiefQueries(queryClient);
      bumpHistory();
    }, 3000);
    return () => clearInterval(timer);
  }, [streamEnabled, connected, busyAction, hasActiveLiveTurn, hasRunningHistoryTurn, queryClient, bumpHistory]);
}

function useChiefDataAndSSE(
  queryClient: QueryClient,
  flags: { enabled: boolean; loadCards: boolean; loadHistory: boolean; loadIntake: boolean },
  syncHistory: (reason?: ChiefHistorySyncReason) => void,
) {
  const { enabled, loadCards, loadHistory, loadIntake } = flags;
  const statusQuery = useGetCoordinatorChiefStatus({
    query: { enabled, staleTime: 8_000, retry: false, refetchOnWindowFocus: false },
  });
  const cardsQuery = useGetCoordinatorCards(undefined, {
    query: { enabled: loadCards, staleTime: 8_000, retry: false, refetchOnWindowFocus: false },
  });
  const intakeQuery = useGetCoordinatorIntake(undefined, {
    query: { enabled: loadIntake, staleTime: 10_000, retry: false, refetchOnWindowFocus: false },
  });

  React.useEffect(() => {
    if (!enabled) return;
    return subscribeSharedChiefSSE(
      (ev) => {
        if (ev.kind === "coordinator_intake" && loadIntake) {
          void queryClient.invalidateQueries({ queryKey: getGetCoordinatorIntakeQueryKey() });
        }
        if (ev.kind === "coordinator_card" || ev.kind === "coordinator_turn") {
          if (loadCards) void queryClient.invalidateQueries({ queryKey: getGetCoordinatorCardsQueryKey() });
          void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
          if (loadHistory) syncHistory(ev.kind === "coordinator_card" ? "card" : "turn");
        }
      },
      () => {
        void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
        if (loadCards) void queryClient.invalidateQueries({ queryKey: getGetCoordinatorCardsQueryKey() });
        if (loadHistory) syncHistory("reconnect");
      },
    );
  }, [enabled, loadCards, loadHistory, loadIntake, queryClient, syncHistory]);

  return { statusQuery, cardsQuery, intakeQuery };
}

export function useChiefCoordinator(
  enabled: boolean,
  options?: UseChiefCoordinatorOptions,
): UseChiefCoordinatorResult {
  const queryClient = useQueryClient();
  const [busyAction, setBusyAction] = React.useState<string | null>(null);
  const [localEntries, setLocalEntries] = React.useState<ChiefChatEntry[]>([]);
  const [expiredCardIds, setExpiredCardIds] = React.useState<Record<number, string>>({});
  const unreadEvents = useCoordinatorUIStore((state) => state.chiefUnreadCount);
  const hasOptions = options !== undefined;
  const loadHistory = enabled && (options?.loadHistory ?? hasOptions);
  const loadCards = enabled && (options?.loadCards ?? true);
  const loadIntake = enabled && (options?.loadIntake ?? Boolean(options?.streamEnabled));
  const streamEnabled = enabled && Boolean(options?.streamEnabled);
  const syncHistoryRef = React.useRef<(reason?: ChiefHistorySyncReason) => Promise<void>>(async () => {});
  const syncHistory = React.useCallback((reason: ChiefHistorySyncReason = "turn") => {
    void syncHistoryRef.current(reason);
  }, []);

  const stream = useChiefStream({
    enabled: streamEnabled,
    onTurnEnd: React.useCallback(() => {
      invalidateChiefQueries(queryClient);
      syncHistory("turn");
    }, [queryClient, syncHistory]),
  });

  const { statusQuery, cardsQuery, intakeQuery } = useChiefDataAndSSE(
    queryClient,
    { enabled, loadCards, loadHistory, loadIntake },
    syncHistory,
  );
  const chiefStatus = enabled ? (statusQuery.data ?? null) : null;
  const stateProject = queryClient.getQueryData<{ project?: string }>(getGetStateQueryKey())?.project;
  const projectKey = options?.projectKey ?? chiefStatus?.session?.project_key ?? stateProject ?? null;
  const history = useChiefChatHistory(loadHistory, chiefStatus?.session?.id ?? null, 0, projectKey);
  syncHistoryRef.current = history.syncIncremental;
  const isViewingActiveSession =
    history.selectedSessionId === null ||
    history.selectedSessionId === (chiefStatus?.session?.id ?? history.activeSessionId);

  const cards = React.useMemo(() => {
    if (!enabled) return [];
    if (!isViewingActiveSession) {
      return history.historySession?.id === history.selectedSessionId ? history.historyCards : [];
    }
    return Array.isArray(cardsQuery.data?.cards) ? cardsQuery.data.cards : history.historyCards;
  }, [enabled, isViewingActiveSession, cardsQuery.data, history.historyCards, history.historySession?.id, history.selectedSessionId]);

  const cardsStateDigest = cardsQuery.data?.state_digest || chiefStatus?.state_digest || "";
  const intakeJobs = React.useMemo(
    () => (loadIntake && Array.isArray(intakeQuery.data?.jobs) ? intakeQuery.data.jobs : []),
    [loadIntake, intakeQuery.data],
  );

  React.useEffect(() => {
    const latest = chiefStatus?.latest_turn;
    if (!latest || !loadHistory) return;
    setLocalEntries((prev) =>
      prev.some((e) => e.turn?.id === latest.id) ? prev : [...prev, buildTurnChatEntry(latest)],
    );
  }, [chiefStatus?.latest_turn, loadHistory]);

  const chatEntries = React.useMemo(
    () => mergeChiefChatEntries(history.historyEntries, localEntries, isViewingActiveSession),
    [history.historyEntries, localEntries, isViewingActiveSession],
  );

  useChiefStreamFallbackSync({
    streamEnabled, connected: stream.connected, busyAction, hasActiveLiveTurn: Boolean(stream.activeTurn),
    chatEntries, latestTurn: chiefStatus?.latest_turn, reconcileTurns: stream.reconcileTurns,
    queryClient, bumpHistory: React.useCallback(() => syncHistory("turn"), [syncHistory]),
  });

  const profiles = useChiefProfilePrefs(chiefStatus);
  const handleTurnMutated = React.useCallback(
    (turn?: CoordinatorChiefWakeResponse["turn"], turnCards?: CoordinatorActionCardView[]) => {
      if (!loadHistory) return;
      if (turn) {
        history.upsertTurn(turn, turnCards);
        void history.refreshSessions();
      } else {
        void history.syncIncremental("turn");
      }
    },
    [loadHistory, history.upsertTurn, history.refreshSessions, history.syncIncremental],
  );
  const handleSessionReset = React.useCallback(() => {
    if (loadHistory) void history.refetchHistory();
  }, [loadHistory, history.refetchHistory]);
  const { wakeChief, abortWake, cancelTurn, resetSession, runningSinceMs } = useChiefTurnActions(
    queryClient, profiles.chiefProfile, setBusyAction, setLocalEntries, setExpiredCardIds,
    handleTurnMutated, handleSessionReset, stream.cancelTurn,
  );
  const { decideCard, enqueueIntake, resumeDispatch, resumeInterrupted } = useChiefCardAndIntakeActions(
    queryClient, setBusyAction, setExpiredCardIds,
  );
  const rebuildExpiredCard = React.useCallback(
    (card: CoordinatorActionCardView) =>
      wakeChief({ instruction: `Пересобери устаревшую карточку #${card.id} (${card.title}) с актуальным состоянием.`, force: true }),
    [wakeChief],
  );
  const pendingCardsCount = chiefStatus?.pending_cards ?? cards.filter((c) => c.status === "pending").length;

  return {
    chiefStatus, cards, cardsStateDigest, intakeJobs, chatEntries,
    sessions: history.sessions, selectedSessionId: history.selectedSessionId,
    setSelectedSessionId: history.setSelectedSessionId, historySession: history.historySession,
    historyLoading: history.historyLoading, hasMoreHistory: history.hasMore,
    loadingMoreHistory: history.loadingMore, loadOlderHistory: history.loadOlderTurns,
    expiredCardIds, unreadCount: Math.max(unreadEvents, pendingCardsCount), busyAction,
    runningSinceMs, liveTurn: stream.activeTurn, liveTurns: stream.liveTurns,
    streamConnected: stream.connected, ...profiles, markRead: markChiefRead,
    wakeChief, abortWake, cancelTurn, resetSession, decideCard, rebuildExpiredCard,
    enqueueIntake, resumeDispatch, resumeInterrupted,
  };
}
