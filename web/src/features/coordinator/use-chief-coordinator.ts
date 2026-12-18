import * as React from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  getGetCoordinatorCardsQueryKey,
  getGetCoordinatorChiefStatusQueryKey,
  getGetCoordinatorIntakeQueryKey,
  getGetCoordinatorStatusQueryKey,
  postCoordinatorCardDecide,
  postCoordinatorChiefSessionReset,
  postCoordinatorChiefWake,
  postCoordinatorDispatchResume,
  postCoordinatorIntakeEnqueue,
  useGetCoordinatorCards,
  useGetCoordinatorChiefStatus,
  useGetCoordinatorIntake,
} from "@/api/generated/desk";
import {
  attachChiefCoordinatorSSE,
  getChiefUnreadCount,
  incrementChiefUnread,
  markChiefRead,
  parseChiefSSEPayload,
  subscribeChiefUnread,
  subscribeSharedChiefSSE,
  type ChiefSSEEvent,
} from "./chief-sse";
import {
  getResumableDispatches,
  type ChiefChatEntry,
  type CoordinatorActionCardView,
  type CoordinatorCardDecideRequest,
  type CoordinatorCardDecideResponse,
  type CoordinatorChiefStatusResponse,
  type CoordinatorChiefWakeRequest,
  type CoordinatorChiefWakeResponse,
  type CoordinatorIntakeEnqueueRequest,
  type CoordinatorIntakeJobView,
  type CoordinatorSessionView,
  type Dispatch,
  type ResumeRequest,
} from "./types";
import { useCoordinatorUIStore } from "./ui-store";
import { useChiefChatHistory } from "./use-chief-chat-history";

export {
  attachChiefCoordinatorSSE,
  getChiefUnreadCount,
  incrementChiefUnread,
  markChiefRead,
  parseChiefSSEPayload,
  subscribeChiefUnread,
  type ChiefSSEEvent,
};

const CHIEF_PROFILE_STORAGE_KEY = "vrn.coordinator.chief_profile";
const INTAKE_PROFILE_STORAGE_KEY = "vrn.coordinator.intake_profile";

function readStoredProfile(key: string): string {
  try {
    return typeof window !== "undefined" && window.localStorage ? (window.localStorage.getItem(key) ?? "") : "";
  } catch {
    return "";
  }
}

function writeStoredProfile(key: string, value: string): void {
  try {
    if (typeof window === "undefined" || !window.localStorage) return;
    if (value) window.localStorage.setItem(key, value);
    else window.localStorage.removeItem(key);
  } catch {}
}

export function isConflict409Error(err: unknown): boolean {
  if (!err || typeof err !== "object") return false;
  const record = err as { status?: unknown; code?: unknown; message?: unknown };
  if (record.status === 409 || record.code === 409) return true;
  const msg = typeof record.message === "string" ? record.message.toLowerCase() : "";
  return (
    msg.includes("409") ||
    msg.includes("conflict") ||
    msg.includes("конфликт") ||
    msg.includes("устарел") ||
    msg.includes("expired") ||
    msg.includes("state_digest")
  );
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
  const summary =
    turn.turn_summary?.trim() ||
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

function useChiefTurnActions(
  queryClient: QueryClient,
  chiefProfile: string,
  setBusyAction: (v: string | null) => void,
  setChatEntries: React.Dispatch<React.SetStateAction<ChiefChatEntry[]>>,
  setExpiredCardIds: React.Dispatch<React.SetStateAction<Record<number, string>>>,
  onHistoryMutated: () => void,
) {
  const abortRef = React.useRef<AbortController | null>(null);
  const [runningSinceMs, setRunningSinceMs] = React.useState<number | null>(null);

  const abortWake = React.useCallback(() => {
    if (!abortRef.current) return;
    abortRef.current.abort();
    abortRef.current = null;
    setRunningSinceMs(null);
    setBusyAction(null);
    toast.info("Запрос к агенту прерван");
  }, [setBusyAction]);

  const wakeChief = React.useCallback(
    async (req: CoordinatorChiefWakeRequest): Promise<CoordinatorChiefWakeResponse | null> => {
      const instruction = req.instruction?.trim() ?? "";
      abortRef.current?.abort();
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
          {
            ...req,
            profile_id: req.profile_id || chiefProfile || undefined,
          },
          { signal: controller.signal },
        );
        setChatEntries((prev) => [...prev.filter((e) => e.turn?.id !== res.turn.id), buildTurnChatEntry(res.turn, res)]);
        setExpiredCardIds({});
        invalidateChiefQueries(queryClient);
        onHistoryMutated();
        return res;
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") {
          return null;
        }
        toast.error(err instanceof Error ? err.message : "Не удалось выполнить ход Шеф-Координатора");
        return null;
      } finally {
        if (abortRef.current === controller) {
          abortRef.current = null;
        }
        setRunningSinceMs(null);
        setBusyAction(null);
      }
    },
    [chiefProfile, queryClient, setBusyAction, setChatEntries, setExpiredCardIds, onHistoryMutated],
  );

  const resetSession = React.useCallback(
    async (reason?: string): Promise<CoordinatorChiefStatusResponse | null> => {
      setBusyAction("chief-reset");
      try {
        const res = await postCoordinatorChiefSessionReset({ reason: reason?.trim() || "Ручной сброс из UI" });
        queryClient.setQueryData(getGetCoordinatorChiefStatusQueryKey(), res);
        setChatEntries([
          {
            id: `sys-reset-${Date.now()}`,
            role: "system",
            text: "Начата новая сессия агента.",
            timestamp: new Date().toISOString(),
          },
        ]);
        invalidateChiefQueries(queryClient);
        onHistoryMutated();
        toast.success("Сессия агента сброшена");
        return res;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : "Ошибка сброса сессии Шефа");
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction, setChatEntries, onHistoryMutated],
  );

  return { wakeChief, abortWake, resetSession, runningSinceMs };
}

function useChiefCardAndIntakeActions(
  queryClient: QueryClient,
  setBusyAction: (v: string | null) => void,
  setExpiredCardIds: React.Dispatch<React.SetStateAction<Record<number, string>>>,
) {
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
        toast.success(req.decision === "accept" ? res.execution_note || "Карточка принята" : "Карточка отклонена");
        return res;
      } catch (err) {
        if (isConflict409Error(err)) {
          const msg = err instanceof Error ? err.message : "Состояние проекта изменилось (409). Пересоберите карточку.";
          setExpiredCardIds((prev) => ({ ...prev, [id]: msg }));
          invalidateChiefQueries(queryClient);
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
    async (req: CoordinatorIntakeEnqueueRequest): Promise<CoordinatorIntakeJobView | null> => {
      setBusyAction("intake-enqueue");
      try {
        const res = await postCoordinatorIntakeEnqueue(req);
        invalidateChiefQueries(queryClient);
        toast.success(`Intake #${res.id} поставлен в очередь`);
        return res;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : "Ошибка отправки в Intake");
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction],
  );

  const resumeDispatch = React.useCallback(
    async (id: number, req?: ResumeRequest): Promise<Dispatch | null> => {
      setBusyAction(`resume:${id}`);
      try {
        const res = await postCoordinatorDispatchResume(id, req ?? {});
        invalidateChiefQueries(queryClient);
        toast.success(`Запуск #${id} продолжен`);
        return res;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : `Ошибка продолжения запуска #${id}`);
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [queryClient, setBusyAction],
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
  expiredCardIds: Record<number, string>;
  unreadCount: number;
  busyAction: string | null;
  runningSinceMs: number | null;
  chiefProfile: string;
  intakeProfile: string;
  setChiefProfile: (profileId: string) => void;
  setIntakeProfile: (profileId: string) => void;
  markRead: () => void;
  wakeChief: (req: CoordinatorChiefWakeRequest) => Promise<CoordinatorChiefWakeResponse | null>;
  abortWake: () => void;
  resetSession: (reason?: string) => Promise<CoordinatorChiefStatusResponse | null>;
  decideCard: (id: number, req: CoordinatorCardDecideRequest) => Promise<CoordinatorCardDecideResponse | null>;
  rebuildExpiredCard: (card: CoordinatorActionCardView) => Promise<CoordinatorChiefWakeResponse | null>;
  enqueueIntake: (req: CoordinatorIntakeEnqueueRequest) => Promise<CoordinatorIntakeJobView | null>;
  resumeDispatch: (id: number, req?: ResumeRequest) => Promise<Dispatch | null>;
  resumeInterrupted: (dispatches: Dispatch[]) => Promise<number>;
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

export function useChiefCoordinator(enabled: boolean): UseChiefCoordinatorResult {
  const queryClient = useQueryClient();
  const [busyAction, setBusyAction] = React.useState<string | null>(null);
  const [localEntries, setLocalEntries] = React.useState<ChiefChatEntry[]>([]);
  const [expiredCardIds, setExpiredCardIds] = React.useState<Record<number, string>>({});
  const [historySeq, setHistorySeq] = React.useState(0);
  const unreadEvents = useCoordinatorUIStore((state) => state.chiefUnreadCount);

  const statusQuery = useGetCoordinatorChiefStatus({
    query: { enabled, staleTime: 8_000, retry: false, refetchOnWindowFocus: false },
  });
  const cardsQuery = useGetCoordinatorCards(undefined, {
    query: { enabled, staleTime: 8_000, retry: false, refetchOnWindowFocus: false },
  });
  const intakeQuery = useGetCoordinatorIntake(undefined, {
    query: { enabled, staleTime: 10_000, retry: false, refetchOnWindowFocus: false },
  });

  React.useEffect(() => {
    if (!enabled) return;
    return subscribeSharedChiefSSE((ev) => {
      if (ev.kind === "coordinator_intake") {
        void queryClient.invalidateQueries({ queryKey: getGetCoordinatorIntakeQueryKey() });
      }
      if (ev.kind === "coordinator_card" || ev.kind === "coordinator_turn") {
        void queryClient.invalidateQueries({ queryKey: getGetCoordinatorCardsQueryKey() });
        void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
        setHistorySeq((n) => n + 1);
      }
    });
  }, [enabled, queryClient]);

  const chiefStatus = enabled ? (statusQuery.data ?? null) : null;
  const history = useChiefChatHistory(enabled, chiefStatus?.session?.id ?? null, historySeq);
  const isViewingActiveSession =
    history.selectedSessionId === null ||
    history.selectedSessionId === (chiefStatus?.session?.id ?? history.activeSessionId);

  const cards = React.useMemo(() => {
    if (!enabled) return [];
    if (!isViewingActiveSession && history.historyCards.length > 0) return history.historyCards;
    return Array.isArray(cardsQuery.data?.cards) ? cardsQuery.data.cards : history.historyCards;
  }, [enabled, isViewingActiveSession, cardsQuery.data, history.historyCards]);

  const cardsStateDigest = cardsQuery.data?.state_digest || chiefStatus?.state_digest || "";
  const intakeJobs = React.useMemo(
    () => (enabled && Array.isArray(intakeQuery.data?.jobs) ? intakeQuery.data.jobs : []),
    [enabled, intakeQuery.data],
  );

  React.useEffect(() => {
    const latest = chiefStatus?.latest_turn;
    if (!latest) return;
    setLocalEntries((prev) =>
      prev.some((e) => e.turn?.id === latest.id) ? prev : [...prev, buildTurnChatEntry(latest)],
    );
  }, [chiefStatus?.latest_turn]);

  const chatEntries = React.useMemo(
    () => mergeChiefChatEntries(history.historyEntries, localEntries, isViewingActiveSession),
    [history.historyEntries, localEntries, isViewingActiveSession],
  );

  const bumpHistory = React.useCallback(() => setHistorySeq((n) => n + 1), []);
  const profiles = useChiefProfilePrefs(chiefStatus);
  const { wakeChief, abortWake, resetSession, runningSinceMs } = useChiefTurnActions(
    queryClient, profiles.chiefProfile, setBusyAction, setLocalEntries, setExpiredCardIds, bumpHistory,
  );
  const { decideCard, enqueueIntake, resumeDispatch, resumeInterrupted } = useChiefCardAndIntakeActions(
    queryClient, setBusyAction, setExpiredCardIds,
  );
  const rebuildExpiredCard = React.useCallback(
    (card: CoordinatorActionCardView) =>
      wakeChief({
        instruction: `Пересобери устаревшую карточку #${card.id} (${card.title}) с актуальным состоянием.`,
        force: true,
      }),
    [wakeChief],
  );
  const pendingCardsCount = chiefStatus?.pending_cards ?? cards.filter((c) => c.status === "pending").length;

  return {
    chiefStatus, cards, cardsStateDigest, intakeJobs, chatEntries,
    sessions: history.sessions, selectedSessionId: history.selectedSessionId,
    setSelectedSessionId: history.setSelectedSessionId, historySession: history.historySession,
    historyLoading: history.historyLoading, expiredCardIds,
    unreadCount: Math.max(unreadEvents, pendingCardsCount), busyAction, runningSinceMs,
    ...profiles, markRead: markChiefRead, wakeChief, abortWake, resetSession,
    decideCard, rebuildExpiredCard, enqueueIntake, resumeDispatch, resumeInterrupted,
  };
}
