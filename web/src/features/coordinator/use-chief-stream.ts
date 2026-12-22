import * as React from "react";
import {
  isAuthRequired,
  probeAuthSession,
  resolveDeskUrl,
  useAuthRequired,
} from "@/api/desk/auth-session";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import {
  computeReconnectDelayMs,
  isBrowserOnline,
  useOnlineAndVisibility,
} from "@/api/desk/sse-resilience";
import { postCoordinatorChiefTurnCancel } from "@/api/generated/desk";
import type { CoordinatorChiefCancelTurnResponse } from "@/api/generated/model";
import {
  buildChiefStreamUrl,
  CHIEF_STREAM_EVENT_TYPES,
  type ChiefLivePhase,
  type ChiefLiveStep,
  type ChiefLiveTurnState,
  type ChiefLiveUsage,
  type ChiefStreamEvent,
  type ChiefStreamEventType,
  type ChiefStreamReducerState,
  type ChiefStreamStepKind,
  clearTurnCancelling,
  createInitialChiefStreamState,
  markTurnCancelling,
  parseChiefStreamEvent,
  reconcileSettledTurns,
  reduceChiefStreamState,
} from "./chief-stream-reducer";

export {
  buildChiefStreamUrl,
  CHIEF_STREAM_EVENT_TYPES,
  clearTurnCancelling,
  createInitialChiefStreamState,
  markTurnCancelling,
  parseChiefStreamEvent,
  reconcileSettledTurns,
  reduceChiefStreamState,
  type ChiefLivePhase,
  type ChiefLiveStep,
  type ChiefLiveTurnState,
  type ChiefLiveUsage,
  type ChiefStreamEvent,
  type ChiefStreamEventType,
  type ChiefStreamReducerState,
  type ChiefStreamStepKind,
};

export type { CoordinatorChiefCancelTurnResponse };

export interface ChiefStreamSSEHandlers {
  onEvent: (ev: ChiefStreamEvent) => void;
  onOpen?: () => void;
  onError?: () => void;
}

export function attachChiefStreamSSE(
  source: DeskEventSourceLike,
  handlers: ChiefStreamSSEHandlers,
): () => void {
  const bound = new Map<string, (ev: Event) => void>();

  for (const eventType of CHIEF_STREAM_EVENT_TYPES) {
    const listener = (ev: Event) => {
      const parsed = parseChiefStreamEvent(
        (ev as MessageEvent).data,
        eventType,
      );
      if (parsed) handlers.onEvent(parsed);
    };
    bound.set(eventType, listener);
    source.addEventListener(eventType, listener);
  }

  source.onmessage = (ev: MessageEvent) => {
    const parsed = parseChiefStreamEvent(ev.data);
    if (parsed) handlers.onEvent(parsed);
  };
  source.onopen = () => handlers.onOpen?.();
  source.onerror = () => handlers.onError?.();

  return () => {
    for (const [eventType, listener] of bound) {
      source.removeEventListener(eventType, listener);
    }
    source.onmessage = null;
    source.onopen = null;
    source.onerror = null;
    source.close();
  };
}

export async function cancelChiefTurn(
  turnId: number,
): Promise<CoordinatorChiefCancelTurnResponse> {
  const safeId = Number.isFinite(turnId) && turnId > 0 ? Math.floor(turnId) : 0;
  return postCoordinatorChiefTurnCancel(safeId);
}

export interface UseChiefStreamOptions {
  enabled: boolean;
  onTurnStart?: (ev: ChiefStreamEvent) => void;
  onTurnEnd?: (ev: ChiefStreamEvent) => void;
}

export interface UseChiefStreamResult {
  connected: boolean;
  activeTurn: ChiefLiveTurnState | null;
  liveTurns: Record<number, ChiefLiveTurnState>;
  cancelTurn: (
    turnId?: number,
  ) => Promise<CoordinatorChiefCancelTurnResponse | null>;
  reconcileTurns: (
    turns: ReadonlyArray<{ id: number; status: string }>,
  ) => void;
}

export { computeReconnectDelayMs };

function connectChiefStreamSource(params: {
  url: string;
  attemptRef: React.MutableRefObject<number>;
  onConnected: (connected: boolean) => void;
  onEvent: (ev: ChiefStreamEvent) => void;
  onReconnect: () => void;
}): () => void {
  const { url, attemptRef, onConnected, onEvent, onReconnect } = params;
  const source = new EventSource(url);
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let disposed = false;

  const scheduleReconnect = () => {
    if (disposed || reconnectTimer !== null || isAuthRequired() || !isBrowserOnline()) {
      return;
    }
    const delay = computeReconnectDelayMs(attemptRef.current);
    attemptRef.current += 1;
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (!disposed && !isAuthRequired() && isBrowserOnline()) onReconnect();
    }, delay);
  };

  const detach = attachChiefStreamSSE(source, {
    onOpen: () => {
      attemptRef.current = 0;
      onConnected(true);
    },
    onError: () => {
      onConnected(false);
      if (disposed || reconnectTimer !== null) return;
      detach();
      if (isAuthRequired() || !isBrowserOnline()) return;
      void probeAuthSession().then((probe) => {
        if (!disposed && probe !== "unauthorized" && !isAuthRequired()) {
          scheduleReconnect();
        }
      });
    },
    onEvent,
  });

  return () => {
    disposed = true;
    if (reconnectTimer !== null) clearTimeout(reconnectTimer);
    detach();
  };
}

export function useChiefStream(
  options: UseChiefStreamOptions,
): UseChiefStreamResult {
  const { enabled, onTurnStart, onTurnEnd } = options;
  const [state, setState] = React.useState<ChiefStreamReducerState>(
    createInitialChiefStreamState,
  );
  const [reconnectNonce, setReconnectNonce] = React.useState(0);
  const { authRequired } = useAuthRequired();
  const attemptRef = React.useRef(0);
  const stateRef = React.useRef(state);
  stateRef.current = state;
  const onTurnStartRef = React.useRef(onTurnStart);
  onTurnStartRef.current = onTurnStart;
  const onTurnEndRef = React.useRef(onTurnEnd);
  onTurnEndRef.current = onTurnEnd;

  const { online } = useOnlineAndVisibility(
    enabled && !authRequired,
    React.useCallback(() => {
      attemptRef.current = 0;
      setReconnectNonce((n) => n + 1);
    }, []),
  );

  React.useEffect(() => {
    if (!enabled || authRequired || !online || typeof EventSource === "undefined") {
      setState((prev) => (prev.connected ? { ...prev, connected: false } : prev));
      return;
    }
    const snap = stateRef.current;
    const afterSeq = snap.activeTurnId ? snap.lastSeqByTurn[snap.activeTurnId] : undefined;
    const url = resolveDeskUrl(
      buildChiefStreamUrl({ afterSeq: reconnectNonce > 0 ? afterSeq : undefined }),
    );
    return connectChiefStreamSource({
      url,
      attemptRef,
      onConnected: (connected) =>
        setState((prev) => (prev.connected === connected ? prev : { ...prev, connected })),
      onEvent: (ev) => {
        setState((prev) => reduceChiefStreamState(prev, ev));
        if (ev.type === "turn_start") onTurnStartRef.current?.(ev);
        if (ev.type === "turn_end") onTurnEndRef.current?.(ev);
      },
      onReconnect: () => setReconnectNonce((n) => n + 1),
    });
  }, [enabled, authRequired, online, reconnectNonce]);

  const cancelTurn = React.useCallback(
    async (
      turnId?: number,
    ): Promise<CoordinatorChiefCancelTurnResponse | null> => {
      const targetId =
        typeof turnId === "number" && turnId > 0
          ? turnId
          : (stateRef.current.activeTurnId ?? 0);
      setState((prev) => markTurnCancelling(prev, targetId));
      try {
        const res = await cancelChiefTurn(targetId);
        if (!res.cancelled) {
          onTurnEndRef.current?.({
            type: "turn_end",
            turn_id: res.turn_id || targetId,
            status: "cancelled",
          });
        }
        return res;
      } catch {
        setState((prev) => clearTurnCancelling(prev, targetId));
        return null;
      }
    },
    [],
  );

  const reconcileTurns = React.useCallback(
    (turns: ReadonlyArray<{ id: number; status: string }>) => {
      setState((prev) => reconcileSettledTurns(prev, turns));
    },
    [],
  );

  const activeTurn = React.useMemo(() => {
    if (state.activeTurnId && state.turns[state.activeTurnId]) {
      const candidate = state.turns[state.activeTurnId];
      if (candidate.phase !== "done") return candidate;
    }
    return null;
  }, [state.activeTurnId, state.turns]);

  return {
    connected: state.connected,
    activeTurn,
    liveTurns: state.turns,
    cancelTurn,
    reconcileTurns,
  };
}
