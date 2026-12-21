import * as React from "react";
import {
  getBlob,
  getCoordinatorChiefSessions,
  getCoordinatorChiefTurns,
} from "@/api/generated/desk";
import { DeskApiError } from "@/api/mutator";
import type {
  ChiefChatEntry,
  ChiefSessionsListResponse,
  ChiefTurnsHistoryResponse,
  CoordinatorActionCardView,
  CoordinatorSessionView,
  CoordinatorTurnWithInstruction,
} from "./types";

function isGracefulHistoryStatus(err: unknown): boolean {
  return (
    err instanceof DeskApiError &&
    (err.status === 404 || err.status === 405 || err.status === 501 || err.status === 503)
  );
}

export async function fetchChiefTurnsHistory(params?: {
  sessionId?: number | null;
  limit?: number;
  signal?: AbortSignal;
}): Promise<ChiefTurnsHistoryResponse | null> {
  const queryParams = {
    ...(params?.sessionId && params.sessionId > 0
      ? { session_id: params.sessionId }
      : {}),
    limit: params?.limit ?? 100,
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
      state_digest: res?.state_digest,
      rev: res?.rev,
    };
  } catch (err) {
    if (isGracefulHistoryStatus(err)) return null;
    return null;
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
    if (isGracefulHistoryStatus(err)) return null;
    return null;
  }
}

export function decodeBase64Utf8(b64: string): string {
  if (!b64) return "";
  try {
    const bin = atob(b64);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i += 1) {
      bytes[i] = bin.charCodeAt(i);
    }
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
      entries.push({
        id: `turn-op-${turn.id}`,
        role: "operator",
        text: opText,
        timestamp: turn.started_at,
        turn,
      });
    }
    const isRunningOrCancelled =
      turn.status === "running" || turn.status === "cancelled";
    const chiefText = isRunningOrCancelled
      ? turn.turn_summary?.trim() || ""
      : turn.turn_summary?.trim() ||
        turn.error_message?.trim() ||
        `Ход #${turn.id} (${turn.status})`;
    entries.push({
      id: `turn-${turn.id}`,
      role: "chief",
      text: chiefText,
      timestamp: turn.ended_at || turn.started_at,
      turn,
    });
  }
  return entries;
}

export interface UseChiefChatHistoryResult {
  sessions: CoordinatorSessionView[];
  activeSessionId: number | null;
  selectedSessionId: number | null;
  setSelectedSessionId: (id: number | null) => void;
  historySession: CoordinatorSessionView | null;
  historyEntries: ChiefChatEntry[];
  historyCards: CoordinatorActionCardView[];
  historyLoading: boolean;
  refetchHistory: () => Promise<void>;
}

export function useChiefChatHistory(
  enabled: boolean,
  liveSessionId?: number | null,
  refreshToken = 0,
): UseChiefChatHistoryResult {
  const [sessions, setSessions] = React.useState<CoordinatorSessionView[]>([]);
  const [activeSessionId, setActiveSessionId] = React.useState<number | null>(liveSessionId ?? null);
  const [selectedSessionId, setSelectedSessionIdState] = React.useState<number | null>(null);
  const [historySession, setHistorySession] = React.useState<CoordinatorSessionView | null>(null);
  const [historyTurns, setHistoryTurns] = React.useState<CoordinatorTurnWithInstruction[]>([]);
  const [historyCards, setHistoryCards] = React.useState<CoordinatorActionCardView[]>([]);
  const [historyLoading, setHistoryLoading] = React.useState(false);

  const requestSeqRef = React.useRef(0);
  const abortRef = React.useRef<AbortController | null>(null);
  const selectedSessionIdRef = React.useRef<number | null>(selectedSessionId);
  selectedSessionIdRef.current = selectedSessionId;

  const setSelectedSessionId = React.useCallback((id: number | null) => {
    if (selectedSessionIdRef.current === id) return;
    selectedSessionIdRef.current = id;
    abortRef.current?.abort();
    abortRef.current = null;
    requestSeqRef.current += 1;
    setSelectedSessionIdState(id);
    setHistorySession(null);
    setHistoryTurns([]);
    setHistoryCards([]);
  }, []);

  const effectiveSessionId = selectedSessionId ?? liveSessionId ?? activeSessionId;

  const refetchHistory = React.useCallback(async () => {
    if (!enabled) return;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    const seq = ++requestSeqRef.current;
    setHistoryLoading(true);
    try {
      const [sessRes, turnsRes] = await Promise.all([
        fetchChiefSessions(20, controller.signal),
        fetchChiefTurnsHistory({
          sessionId: selectedSessionId,
          limit: 100,
          signal: controller.signal,
        }),
      ]);
      if (seq !== requestSeqRef.current || controller.signal.aborted) return;
      if (sessRes) {
        setSessions(sessRes.sessions);
        if (sessRes.active_session_id) {
          setActiveSessionId(sessRes.active_session_id);
        }
      }
      if (turnsRes) {
        setHistorySession(turnsRes.session ?? null);
        setHistoryTurns(turnsRes.turns);
        setHistoryCards(turnsRes.cards);
      }
    } finally {
      if (abortRef.current === controller) {
        abortRef.current = null;
      }
      if (seq === requestSeqRef.current && !controller.signal.aborted) {
        setHistoryLoading(false);
      }
    }
  }, [enabled, selectedSessionId]);

  React.useEffect(() => {
    if (!enabled) {
      abortRef.current?.abort();
      abortRef.current = null;
      requestSeqRef.current += 1;
      setSessions([]);
      setHistoryTurns([]);
      setHistoryCards([]);
      setHistorySession(null);
      setHistoryLoading(false);
      return;
    }
    void refetchHistory();
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
      requestSeqRef.current += 1;
    };
  }, [enabled, effectiveSessionId, refreshToken, refetchHistory]);

  const historyEntries = React.useMemo(
    () => buildChatEntriesFromTurns(historyTurns),
    [historyTurns],
  );

  return {
    sessions,
    activeSessionId: liveSessionId ?? activeSessionId,
    selectedSessionId,
    setSelectedSessionId,
    historySession,
    historyEntries,
    historyCards,
    historyLoading,
    refetchHistory,
  };
}
