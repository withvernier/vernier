import * as React from "react";
import { getBlob } from "@/api/generated/desk";
import deskFetch, { DeskApiError } from "@/api/mutator";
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
}): Promise<ChiefTurnsHistoryResponse | null> {
  const sp = new URLSearchParams();
  if (params?.sessionId && params.sessionId > 0) {
    sp.set("session_id", String(params.sessionId));
  }
  sp.set("limit", String(params?.limit ?? 100));
  try {
    const res = await deskFetch<ChiefTurnsHistoryResponse>(
      `/api/coordinator/chief/turns?${sp.toString()}`,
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

export async function fetchChiefSessions(limit = 20): Promise<ChiefSessionsListResponse | null> {
  try {
    const res = await deskFetch<ChiefSessionsListResponse>(
      `/api/coordinator/chief/sessions?limit=${limit}`,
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
  const [selectedSessionId, setSelectedSessionId] = React.useState<number | null>(null);
  const [historySession, setHistorySession] = React.useState<CoordinatorSessionView | null>(null);
  const [historyTurns, setHistoryTurns] = React.useState<CoordinatorTurnWithInstruction[]>([]);
  const [historyCards, setHistoryCards] = React.useState<CoordinatorActionCardView[]>([]);
  const [historyLoading, setHistoryLoading] = React.useState(false);

  const effectiveSessionId = selectedSessionId ?? liveSessionId ?? activeSessionId;

  const refetchHistory = React.useCallback(async () => {
    if (!enabled) return;
    setHistoryLoading(true);
    try {
      const [sessRes, turnsRes] = await Promise.all([
        fetchChiefSessions(20),
        fetchChiefTurnsHistory({ sessionId: selectedSessionId, limit: 100 }),
      ]);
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
      setHistoryLoading(false);
    }
  }, [enabled, selectedSessionId]);

  React.useEffect(() => {
    if (!enabled) {
      setSessions([]);
      setHistoryTurns([]);
      setHistoryCards([]);
      setHistorySession(null);
      return;
    }
    void refetchHistory();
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
