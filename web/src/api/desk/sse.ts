import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  getGetClaimsQueryKey, getGetDaySummaryQueryKey, getGetKnowledgeQueryKey, getGetStateQueryKey,
} from "@/api/generated/desk";
import { parseDeskSSEEvent } from "@/lib/runtime-schemas";
import type { DataMode } from "./types";

export interface DeskEventSourceLike {
  onopen: ((ev: Event) => unknown) | null;
  onerror: ((ev: Event) => unknown) | null;
  onmessage: ((ev: MessageEvent) => unknown) | null;
  addEventListener: (
    type: string,
    listener: EventListenerOrEventListenerObject,
  ) => void;
  removeEventListener: (
    type: string,
    listener: EventListenerOrEventListenerObject,
  ) => void;
  close: () => void;
}

export interface DeskSSEInvalidationCallbacks {
  invalidateState: () => void;
  invalidateKnowledge: () => void;
  onConnectionChange?: (connected: boolean) => void;
}

const KNOWLEDGE_SSE_EVENT_KINDS = new Set(["git", "catalog", "knowledge", "merge"]);
const IGNORED_SSE_EVENT_KINDS = new Set(["connected", "ping", "heartbeat"]);

export function shouldInvalidateKnowledgeForSSEKind(kind: string | undefined): boolean {
  if (!kind) return false;
  return KNOWLEDGE_SSE_EVENT_KINDS.has(kind.trim().toLowerCase());
}

export const SSE_FALLBACK_POLL_MS = 5_000;

export function getLiveFallbackPollMs(mode: DataMode, sseConnected: boolean): number | false {
  return mode === "live" && !sseConnected ? SSE_FALLBACK_POLL_MS : false;
}

export function attachDeskSSE(
  source: DeskEventSourceLike,
  callbacks: DeskSSEInvalidationCallbacks,
  debounceMs = 200,
): () => void {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let pendingState = false;
  let pendingKnowledge = false;
  let hasOpened = false;
  let needsResync = false;

  const flush = () => {
    timer = null;
    const doState = pendingState;
    const doKnowledge = pendingKnowledge;
    pendingState = false;
    pendingKnowledge = false;
    if (doState) callbacks.invalidateState();
    if (doKnowledge) callbacks.invalidateKnowledge();
  };

  const handleEvent = (ev: Event) => {
    const rawData = (ev as MessageEvent).data;
    const parsed = parseDeskSSEEvent(rawData);
    if (!parsed.ok) return;

    const { kind } = parsed.data;
    if (IGNORED_SSE_EVENT_KINDS.has(kind)) return;

    pendingState = true;
    if (shouldInvalidateKnowledgeForSSEKind(kind)) {
      pendingKnowledge = true;
    }

    if (timer !== null) {
      clearTimeout(timer);
    }
    timer = setTimeout(flush, debounceMs);
  };

  source.onopen = () => {
    const isReconnect = hasOpened || needsResync;
    hasOpened = true;
    needsResync = false;
    callbacks.onConnectionChange?.(true);
    if (isReconnect) {
      callbacks.invalidateState();
      callbacks.invalidateKnowledge();
    }
  };
  source.onerror = () => {
    needsResync = true;
    callbacks.onConnectionChange?.(false);
  };
  source.addEventListener("update", handleEvent);
  source.onmessage = handleEvent;

  return () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    source.removeEventListener("update", handleEvent);
    source.onmessage = null;
    source.onopen = null;
    source.onerror = null;
    source.close();
    callbacks.onConnectionChange?.(false);
  };
}

export function useDeskSync(mode: DataMode) {
  const queryClient = useQueryClient();
  const [sseConnected, setSseConnected] = React.useState(false);

  const invalidateState = React.useCallback(() => {
    queryClient.invalidateQueries({ queryKey: getGetStateQueryKey() });
    queryClient.invalidateQueries({ queryKey: getGetDaySummaryQueryKey() });
    queryClient.invalidateQueries({ queryKey: getGetClaimsQueryKey() });
  }, [queryClient]);

  const invalidateKnowledge = React.useCallback(() => {
    queryClient.invalidateQueries({ queryKey: getGetKnowledgeQueryKey() });
  }, [queryClient]);

  const invalidateAll = React.useCallback(() => {
    invalidateState();
    invalidateKnowledge();
  }, [invalidateState, invalidateKnowledge]);

  // Live SSE listener when connected to local vrn-desk via Vite proxy
  React.useEffect(() => {
    if (mode !== "live") {
      setSseConnected(false);
      return;
    }
    const source = new EventSource("/api/events");
    return attachDeskSSE(source, {
      invalidateState,
      invalidateKnowledge,
      onConnectionChange: setSseConnected,
    });
  }, [mode, invalidateState, invalidateKnowledge]);

  return { sseConnected, invalidateAll };
}
