import * as React from "react";
import { getBlob, getCoordinatorChiefSessions, getCoordinatorChiefTurns } from "@/api/generated/desk";
import { DeskApiError } from "@/api/mutator";
import type {
  ChiefChatEntry, ChiefSessionsListResponse, ChiefTurnsHistoryResponse,
  CoordinatorActionCardView, CoordinatorSessionView, CoordinatorTurnWithInstruction,
} from "./types";

export const DEFAULT_CHIEF_TURNS_PAGE_SIZE = 30;
export const MAX_CHIEF_HISTORY_CACHE_ENTRIES = 16;
const MAX_SESSIONS_CACHE_PROJECTS = 8;

interface CachedHistoryState {
  session: CoordinatorSessionView | null;
  turns: CoordinatorTurnWithInstruction[];
  cards: CoordinatorActionCardView[];
  hasMore: boolean;
  nextBeforeId: number | null;
}

interface CachedSessionsState {
  sessions: CoordinatorSessionView[];
  activeSessionId: number | null;
}

const EMPTY_HISTORY_STATE: CachedHistoryState = {
  session: null, turns: [], cards: [], hasMore: false, nextBeforeId: null,
};

const historyCache = new Map<string, CachedHistoryState>();
const sessionsCache = new Map<string, CachedSessionsState>();

const normalizeProjectKey = (projectKey?: string | null) =>
  projectKey?.trim() || "default";

const makeHistoryCacheKey = (projectKey: string, sessionId: number | null) =>
  `${projectKey}::${sessionId && sessionId > 0 ? sessionId : "active"}`;

function lruGet<V>(map: Map<string, V>, key: string): V | null {
  const existing = map.get(key);
  if (!existing) return null;
  map.delete(key);
  map.set(key, existing);
  return existing;
}

function lruSet<V>(map: Map<string, V>, key: string, value: V, maxEntries: number): void {
  if (map.has(key)) map.delete(key);
  map.set(key, value);
  while (map.size > maxEntries) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) break;
    map.delete(oldest);
  }
}

export function clearChiefChatHistoryCache(): void {
  historyCache.clear();
  sessionsCache.clear();
}

export function getChiefChatHistoryCacheSize(): number {
  return historyCache.size;
}

function readCachedHistory(
  projectKey: string,
  selectedSessionId: number | null,
  liveSessionId?: number | null,
): CachedHistoryState | null {
  if (selectedSessionId && selectedSessionId > 0) {
    return lruGet(historyCache, makeHistoryCacheKey(projectKey, selectedSessionId));
  }
  if (liveSessionId && liveSessionId > 0) {
    const byLive = lruGet(historyCache, makeHistoryCacheKey(projectKey, liveSessionId));
    if (byLive) return byLive;
  }
  return lruGet(historyCache, makeHistoryCacheKey(projectKey, null));
}

function writeCachedHistory(
  projectKey: string,
  selectedSessionId: number | null,
  state: CachedHistoryState,
): void {
  lruSet(historyCache, makeHistoryCacheKey(projectKey, selectedSessionId), state, MAX_CHIEF_HISTORY_CACHE_ENTRIES);
  if (!selectedSessionId && state.session?.id) {
    lruSet(historyCache, makeHistoryCacheKey(projectKey, state.session.id), state, MAX_CHIEF_HISTORY_CACHE_ENTRIES);
  }
}

export function mergeTurnsById(
  existing: CoordinatorTurnWithInstruction[],
  incoming: CoordinatorTurnWithInstruction[],
): CoordinatorTurnWithInstruction[] {
  if (existing.length === 0) return [...incoming].sort((a, b) => a.id - b.id);
  if (incoming.length === 0) return existing;
  const byId = new Map<number, CoordinatorTurnWithInstruction>();
  for (const turn of existing) byId.set(turn.id, turn);
  for (const turn of incoming) byId.set(turn.id, turn);
  return Array.from(byId.values()).sort((a, b) => a.id - b.id);
}

export function mergeCardsById(
  existing: CoordinatorActionCardView[],
  incoming: CoordinatorActionCardView[],
): CoordinatorActionCardView[] {
  if (existing.length === 0) return incoming;
  if (incoming.length === 0) return existing;
  const byId = new Map<number, CoordinatorActionCardView>();
  for (const card of existing) byId.set(card.id, card);
  for (const card of incoming) byId.set(card.id, card);
  return Array.from(byId.values()).sort(
    (a, b) => a.turn_id - b.turn_id || a.priority - b.priority || a.id - b.id,
  );
}

function computeNextBeforeId(
  hasMore: boolean,
  explicitNext: number | undefined,
  turns: CoordinatorTurnWithInstruction[],
): number | null {
  if (!hasMore) return null;
  if (typeof explicitNext === "number" && explicitNext > 0) return explicitNext;
  return turns[0]?.id ?? null;
}

function mergeHistoryState(
  prev: CachedHistoryState,
  res: ChiefTurnsHistoryResponse,
  mode: "replace" | "latest" | "older" | "after",
): CachedHistoryState {
  const incomingHasMore = Boolean(res.has_more);
  if (mode === "replace" || (prev.session?.id && res.session?.id && prev.session.id !== res.session.id)) {
    const turns = [...res.turns].sort((a, b) => a.id - b.id);
    return {
      session: res.session ?? null,
      turns,
      cards: res.cards,
      hasMore: incomingHasMore,
      nextBeforeId: computeNextBeforeId(incomingHasMore, res.next_before_id, turns),
    };
  }
  const turns = mergeTurnsById(prev.turns, res.turns);
  const cards = mergeCardsById(prev.cards, res.cards);
  const session = res.session ?? prev.session;
  if (mode === "after") {
    return { session, turns, cards, hasMore: prev.hasMore, nextBeforeId: prev.nextBeforeId };
  }
  if (mode === "older") {
    return {
      session, turns, cards, hasMore: incomingHasMore,
      nextBeforeId: computeNextBeforeId(incomingHasMore, res.next_before_id, turns),
    };
  }
  const keptOlder = prev.turns.length > 0 && res.turns.length > 0 && prev.turns[0].id < res.turns[0].id;
  return {
    session, turns, cards,
    hasMore: keptOlder ? prev.hasMore : incomingHasMore,
    nextBeforeId: keptOlder ? prev.nextBeforeId : computeNextBeforeId(incomingHasMore, res.next_before_id, turns),
  };
}

function isGracefulHistoryStatus(err: unknown): boolean {
  return (
    err instanceof DeskApiError &&
    (err.status === 404 || err.status === 405 || err.status === 501 || err.status === 503)
  );
}

export async function fetchChiefTurnsHistory(params?: {
  sessionId?: number | null;
  limit?: number;
  beforeId?: number | null;
  afterId?: number | null;
  signal?: AbortSignal;
}): Promise<ChiefTurnsHistoryResponse | null> {
  const queryParams = {
    ...(params?.sessionId && params.sessionId > 0 ? { session_id: params.sessionId } : {}),
    ...(params?.beforeId && params.beforeId > 0 ? { before_id: params.beforeId } : {}),
    ...(params?.afterId && params.afterId > 0 ? { after_id: params.afterId } : {}),
    limit: params?.limit ?? DEFAULT_CHIEF_TURNS_PAGE_SIZE,
  };
  try {
    const res = await getCoordinatorChiefTurns(
      queryParams,
      params?.signal ? { signal: params.signal } : undefined,
    );
    return {
      session: res?.session ?? null,
      turns: Array.isArray(res?.turns) ? res.turns : [],
      cards: Array.isArray(res?.cards) ? res.cards : [],
      has_more: Boolean(res?.has_more),
      next_before_id: res?.next_before_id,
      state_digest: res?.state_digest,
      rev: res?.rev,
    };
  } catch (err) {
    return isGracefulHistoryStatus(err) ? null : null;
  }
}

export async function fetchChiefSessions(
  limit = 20,
  signal?: AbortSignal,
): Promise<ChiefSessionsListResponse | null> {
  try {
    const res = await getCoordinatorChiefSessions(
      { limit },
      signal ? { signal } : undefined,
    );
    return {
      sessions: Array.isArray(res?.sessions) ? res.sessions : [],
      active_session_id: res?.active_session_id,
    };
  } catch (err) {
    return isGracefulHistoryStatus(err) ? null : null;
  }
}

export function decodeBase64Utf8(b64: string): string {
  if (!b64) return "";
  try {
    const bin = atob(b64);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i += 1) bytes[i] = bin.charCodeAt(i);
    return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
  } catch {
    return b64;
  }
}

export async function fetchTurnRawOutput(sha256: string): Promise<string> {
  const blob = await getBlob(sha256);
  return decodeBase64Utf8(blob.data_base64 || "");
}

export function buildChatEntriesFromTurns(
  turns: CoordinatorTurnWithInstruction[],
): ChiefChatEntry[] {
  const sorted = [...turns].sort((a, b) => {
    const timeCmp = (a.started_at || "").localeCompare(b.started_at || "");
    return timeCmp !== 0 ? timeCmp : a.id - b.id;
  });
  const entries: ChiefChatEntry[] = [];
  for (const turn of sorted) {
    const opText = turn.operator_instruction?.trim();
    if (opText) {
      entries.push({ id: `turn-op-${turn.id}`, role: "operator", text: opText, timestamp: turn.started_at, turn });
    }
    const isRunningOrCancelled = turn.status === "running" || turn.status === "cancelled";
    const chiefText = isRunningOrCancelled
      ? turn.turn_summary?.trim() || ""
      : turn.turn_summary?.trim() || turn.error_message?.trim() || `Ход #${turn.id} (${turn.status})`;
    entries.push({ id: `turn-${turn.id}`, role: "chief", text: chiefText, timestamp: turn.ended_at || turn.started_at, turn });
  }
  return entries;
}

export type ChiefHistorySyncReason = "turn" | "card" | "reconnect";

export interface UseChiefChatHistoryResult {
  sessions: CoordinatorSessionView[];
  activeSessionId: number | null;
  selectedSessionId: number | null;
  setSelectedSessionId: (id: number | null) => void;
  historySession: CoordinatorSessionView | null;
  historyEntries: ChiefChatEntry[];
  historyCards: CoordinatorActionCardView[];
  historyLoading: boolean;
  hasMore: boolean;
  loadingMore: boolean;
  loadOlderTurns: () => Promise<boolean>;
  refetchHistory: () => Promise<void>;
  refreshSessions: () => Promise<void>;
  syncIncremental: (reason?: ChiefHistorySyncReason) => Promise<void>;
  upsertTurn: (turn: CoordinatorTurnWithInstruction, cards?: CoordinatorActionCardView[]) => void;
}

interface HistoryRefs {
  turnsSeq: React.MutableRefObject<number>;
  sessionsSeq: React.MutableRefObject<number>;
  turnsAbort: React.MutableRefObject<AbortController | null>;
  sessionsAbort: React.MutableRefObject<AbortController | null>;
  loadingMore: React.MutableRefObject<boolean>;
  selectedSessionId: React.MutableRefObject<number | null>;
  projectKey: React.MutableRefObject<string>;
  historyState: React.MutableRefObject<CachedHistoryState>;
  liveSessionId: React.MutableRefObject<number | null>;
  activeSessionId: React.MutableRefObject<number | null>;
}

function useChiefHistoryFetchers(
  enabled: boolean,
  refs: HistoryRefs,
  commitHistoryState: (next: CachedHistoryState, pKey: string, targetId: number | null) => void,
  setSessions: React.Dispatch<React.SetStateAction<CoordinatorSessionView[]>>,
  setActiveSessionId: React.Dispatch<React.SetStateAction<number | null>>,
  setHistoryLoading: React.Dispatch<React.SetStateAction<boolean>>,
  setLoadingMore: React.Dispatch<React.SetStateAction<boolean>>,
) {
  const refreshSessions = React.useCallback(async () => {
    if (!enabled) return;
    refs.sessionsAbort.current?.abort();
    const controller = new AbortController();
    refs.sessionsAbort.current = controller;
    const seq = ++refs.sessionsSeq.current;
    const pKey = refs.projectKey.current;
    try {
      const sessRes = await fetchChiefSessions(20, controller.signal);
      if (seq !== refs.sessionsSeq.current || controller.signal.aborted || !sessRes) return;
      setSessions(sessRes.sessions);
      const nextActive = sessRes.active_session_id ?? null;
      if (nextActive) setActiveSessionId(nextActive);
      lruSet(sessionsCache, pKey, { sessions: sessRes.sessions, activeSessionId: nextActive }, MAX_SESSIONS_CACHE_PROJECTS);
    } finally {
      if (refs.sessionsAbort.current === controller) refs.sessionsAbort.current = null;
    }
  }, [enabled, refs, setSessions, setActiveSessionId]);

  const fetchLatestTurns = React.useCallback(
    async (opts?: { background?: boolean; replace?: boolean }) => {
      if (!enabled) return;
      refs.turnsAbort.current?.abort();
      const controller = new AbortController();
      refs.turnsAbort.current = controller;
      const seq = ++refs.turnsSeq.current;
      const targetId = refs.selectedSessionId.current;
      const pKey = refs.projectKey.current;
      if (!opts?.background) setHistoryLoading(true);
      try {
        const res = await fetchChiefTurnsHistory({
          sessionId: targetId,
          limit: DEFAULT_CHIEF_TURNS_PAGE_SIZE,
          signal: controller.signal,
        });
        if (seq !== refs.turnsSeq.current || controller.signal.aborted) return;
        if (res) {
          commitHistoryState(mergeHistoryState(refs.historyState.current, res, opts?.replace ? "replace" : "latest"), pKey, targetId);
        }
      } finally {
        if (refs.turnsAbort.current === controller) refs.turnsAbort.current = null;
        if (seq === refs.turnsSeq.current && !controller.signal.aborted) setHistoryLoading(false);
      }
    },
    [enabled, refs, commitHistoryState, setHistoryLoading],
  );

  const loadOlderTurns = React.useCallback(async (): Promise<boolean> => {
    if (!enabled || refs.loadingMore.current) return false;
    const cur = refs.historyState.current;
    const cursor = cur.hasMore ? (cur.nextBeforeId ?? cur.turns[0]?.id ?? null) : null;
    if (!cursor || cursor <= 0) return false;
    refs.loadingMore.current = true;
    setLoadingMore(true);
    const seq = refs.turnsSeq.current;
    const targetId = refs.selectedSessionId.current;
    const pKey = refs.projectKey.current;
    try {
      const res = await fetchChiefTurnsHistory({
        sessionId: targetId,
        beforeId: cursor,
        limit: DEFAULT_CHIEF_TURNS_PAGE_SIZE,
      });
      if (seq !== refs.turnsSeq.current || !res) return false;
      commitHistoryState(mergeHistoryState(refs.historyState.current, res, "older"), pKey, targetId);
      return res.turns.length > 0;
    } finally {
      refs.loadingMore.current = false;
      setLoadingMore(false);
    }
  }, [enabled, refs, commitHistoryState, setLoadingMore]);

  const syncIncremental = React.useCallback(
    async (reason: ChiefHistorySyncReason = "turn") => {
      if (!enabled) return;
      const targetId = refs.selectedSessionId.current;
      const activeId = refs.liveSessionId.current ?? refs.activeSessionId.current;
      if (targetId !== null && targetId !== activeId) return;
      if (reason === "reconnect") void refreshSessions();
      const cur = refs.historyState.current;
      if (cur.turns.length === 0 || reason === "card") {
        await fetchLatestTurns({ background: cur.turns.length > 0 });
        return;
      }
      const last = cur.turns[cur.turns.length - 1];
      const afterId = last.status === "running" ? Math.max(0, last.id - 1) : last.id;
      if (afterId <= 0) {
        await fetchLatestTurns({ background: true });
        return;
      }
      const seq = refs.turnsSeq.current;
      const pKey = refs.projectKey.current;
      const res = await fetchChiefTurnsHistory({ sessionId: targetId, afterId, limit: DEFAULT_CHIEF_TURNS_PAGE_SIZE });
      if (seq !== refs.turnsSeq.current || !res) return;
      if (res.has_more) {
        await fetchLatestTurns({ background: true });
        return;
      }
      if (res.turns.length > 0 || res.cards.length > 0 || res.session) {
        commitHistoryState(mergeHistoryState(refs.historyState.current, res, "after"), pKey, targetId);
      }
    },
    [enabled, refs, refreshSessions, fetchLatestTurns, commitHistoryState],
  );

  return { refreshSessions, fetchLatestTurns, loadOlderTurns, syncIncremental };
}

function useChiefHistoryLifecycle(params: {
  enabled: boolean;
  liveSessionId?: number | null;
  projectKey: string;
  selectedSessionId: number | null;
  refreshToken: number;
  refs: HistoryRefs;
  setSessions: React.Dispatch<React.SetStateAction<CoordinatorSessionView[]>>;
  setActiveSessionId: React.Dispatch<React.SetStateAction<number | null>>;
  setHistoryState: React.Dispatch<React.SetStateAction<CachedHistoryState>>;
  setHistoryLoading: React.Dispatch<React.SetStateAction<boolean>>;
  setLoadingMore: React.Dispatch<React.SetStateAction<boolean>>;
  refreshSessions: () => Promise<void>;
  fetchLatestTurns: (opts?: { background?: boolean; replace?: boolean }) => Promise<void>;
}) {
  const {
    enabled, liveSessionId, projectKey, selectedSessionId, refreshToken, refs: r,
    setSessions, setActiveSessionId, setHistoryState, setHistoryLoading, setLoadingMore,
    refreshSessions, fetchLatestTurns,
  } = params;
  const prevNonNullLiveRef = React.useRef<number | null>(liveSessionId ?? null);

  React.useEffect(() => {
    const nextLive = liveSessionId ?? null;
    const prevNonNull = prevNonNullLiveRef.current;
    r.liveSessionId.current = nextLive;
    if (nextLive !== null) {
      setActiveSessionId(nextLive);
      prevNonNullLiveRef.current = nextLive;
    }
    if (enabled && r.selectedSessionId.current === null && prevNonNull !== null && nextLive !== null && prevNonNull !== nextLive) {
      void fetchLatestTurns({ background: false, replace: true });
      void refreshSessions();
    }
  }, [enabled, liveSessionId, r, setActiveSessionId, fetchLatestTurns, refreshSessions]);

  React.useEffect(() => {
    const abortAll = () => {
      r.turnsAbort.current?.abort();
      r.turnsAbort.current = null;
      r.sessionsAbort.current?.abort();
      r.sessionsAbort.current = null;
      r.loadingMore.current = false;
      r.turnsSeq.current += 1;
      r.sessionsSeq.current += 1;
    };
    if (!enabled) {
      abortAll();
      setSessions([]);
      r.historyState.current = EMPTY_HISTORY_STATE;
      setHistoryState(EMPTY_HISTORY_STATE);
      setHistoryLoading(false);
      setLoadingMore(false);
      return;
    }
    const cachedSess = lruGet(sessionsCache, projectKey);
    if (cachedSess) {
      setSessions(cachedSess.sessions);
      if (cachedSess.activeSessionId) setActiveSessionId(cachedSess.activeSessionId);
    }
    const cachedTurns = readCachedHistory(projectKey, selectedSessionId, r.liveSessionId.current);
    r.historyState.current = cachedTurns ?? EMPTY_HISTORY_STATE;
    setHistoryState(cachedTurns ?? EMPTY_HISTORY_STATE);
    if (cachedTurns) setHistoryLoading(false);
    void refreshSessions();
    void fetchLatestTurns({ background: Boolean(cachedTurns) });
    return abortAll;
  }, [
    enabled, projectKey, selectedSessionId, refreshToken, r,
    setSessions, setActiveSessionId, setHistoryState, setHistoryLoading, setLoadingMore,
    refreshSessions, fetchLatestTurns,
  ]);
}

export function useChiefChatHistory(
  enabled: boolean,
  liveSessionId?: number | null,
  refreshToken = 0,
  projectKeyProp?: string | null,
): UseChiefChatHistoryResult {
  const projectKey = normalizeProjectKey(projectKeyProp);
  const [sessions, setSessions] = React.useState<CoordinatorSessionView[]>(() =>
    enabled ? (lruGet(sessionsCache, projectKey)?.sessions ?? []) : [],
  );
  const [activeSessionId, setActiveSessionId] = React.useState<number | null>(
    liveSessionId ?? (enabled ? (lruGet(sessionsCache, projectKey)?.activeSessionId ?? null) : null),
  );
  const [selectedSessionId, setSelectedSessionIdState] = React.useState<number | null>(null);
  const [historyState, setHistoryState] = React.useState<CachedHistoryState>(() =>
    enabled ? (readCachedHistory(projectKey, null, liveSessionId) ?? EMPTY_HISTORY_STATE) : EMPTY_HISTORY_STATE,
  );
  const [historyLoading, setHistoryLoading] = React.useState(false);
  const [loadingMore, setLoadingMore] = React.useState(false);

  const refs = React.useRef<HistoryRefs | null>(null);
  if (!refs.current) {
    refs.current = {
      turnsSeq: { current: 0 }, sessionsSeq: { current: 0 },
      turnsAbort: { current: null }, sessionsAbort: { current: null },
      loadingMore: { current: false }, selectedSessionId: { current: selectedSessionId },
      projectKey: { current: projectKey }, historyState: { current: historyState },
      liveSessionId: { current: liveSessionId ?? null }, activeSessionId: { current: activeSessionId },
    };
  }
  const r = refs.current;
  r.selectedSessionId.current = selectedSessionId;
  r.projectKey.current = projectKey;
  r.historyState.current = historyState;
  r.activeSessionId.current = activeSessionId;

  const commitHistoryState = React.useCallback((next: CachedHistoryState, pKey: string, targetId: number | null) => {
    r.historyState.current = next;
    setHistoryState(next);
    writeCachedHistory(pKey, targetId, next);
  }, [r]);

  const { refreshSessions, fetchLatestTurns, loadOlderTurns, syncIncremental } = useChiefHistoryFetchers(
    enabled, r, commitHistoryState, setSessions, setActiveSessionId, setHistoryLoading, setLoadingMore,
  );

  const setSelectedSessionId = React.useCallback((id: number | null) => {
    if (r.selectedSessionId.current === id) return;
    r.selectedSessionId.current = id;
    r.turnsAbort.current?.abort();
    r.turnsAbort.current = null;
    r.loadingMore.current = false;
    setLoadingMore(false);
    r.turnsSeq.current += 1;
    setSelectedSessionIdState(id);
    const cached = readCachedHistory(r.projectKey.current, id, r.liveSessionId.current);
    r.historyState.current = cached ?? EMPTY_HISTORY_STATE;
    setHistoryState(cached ?? EMPTY_HISTORY_STATE);
    if (cached) setHistoryLoading(false);
  }, [r]);

  const refetchHistory = React.useCallback(async () => {
    if (!enabled) return;
    const hasCached = Boolean(readCachedHistory(r.projectKey.current, r.selectedSessionId.current, r.liveSessionId.current));
    void refreshSessions();
    await fetchLatestTurns({ background: hasCached });
  }, [enabled, r, refreshSessions, fetchLatestTurns]);

  const upsertTurn = React.useCallback(
    (turn: CoordinatorTurnWithInstruction, cards?: CoordinatorActionCardView[]) => {
      const cur = r.historyState.current;
      const next: CachedHistoryState = {
        ...cur,
        turns: mergeTurnsById(cur.turns, [turn]),
        cards: cards && cards.length > 0 ? mergeCardsById(cur.cards, cards) : cur.cards,
      };
      commitHistoryState(next, r.projectKey.current, r.selectedSessionId.current);
    },
    [r, commitHistoryState],
  );

  useChiefHistoryLifecycle({
    enabled, liveSessionId, projectKey, selectedSessionId, refreshToken, refs: r,
    setSessions, setActiveSessionId, setHistoryState, setHistoryLoading, setLoadingMore,
    refreshSessions, fetchLatestTurns,
  });

  const historyEntries = React.useMemo(() => buildChatEntriesFromTurns(historyState.turns), [historyState.turns]);

  return {
    sessions, activeSessionId: liveSessionId ?? activeSessionId, selectedSessionId,
    setSelectedSessionId, historySession: historyState.session, historyEntries,
    historyCards: historyState.cards, historyLoading, hasMore: historyState.hasMore,
    loadingMore, loadOlderTurns, refetchHistory, refreshSessions, syncIncremental, upsertTurn,
  };
}
