import * as React from "react";
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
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
  invalidateClaims?: () => void;
  onConnectionChange?: (connected: boolean) => void;
}

const KNOWLEDGE_SSE_EVENT_KINDS = new Set(["git", "catalog", "knowledge", "merge"]);
const CLAIMS_SSE_EVENT_KINDS = new Set([
  "claim",
  "claims",
  "review",
  "merge",
  "git",
  "knowledge",
  "catalog",
  "decision",
  "spec",
  "plan",
  "state",
  "refresh",
]);
const NON_CLAIMS_SSE_EVENT_KINDS = new Set([
  "chat",
  "run",
  "runs",
  "progress",
  "mail",
  "dispatch",
  "dispatches",
  "connected",
  "ping",
  "heartbeat",
]);
const IGNORED_SSE_EVENT_KINDS = new Set(["connected", "ping", "heartbeat"]);

export function shouldInvalidateKnowledgeForSSEKind(kind: string | undefined): boolean {
  if (!kind) return false;
  return KNOWLEDGE_SSE_EVENT_KINDS.has(kind.trim().toLowerCase());
}

export function shouldInvalidateClaimsForSSEKind(kind: string | undefined): boolean {
  const normalized = kind?.trim().toLowerCase() ?? "";
  if (!normalized) return true;
  if (NON_CLAIMS_SSE_EVENT_KINDS.has(normalized)) return false;
  if (CLAIMS_SSE_EVENT_KINDS.has(normalized)) return true;
  return true;
}

export const SSE_FALLBACK_POLL_MS = 5_000;

export function fallbackPollMs(raw: string | null): number {
  const ms = raw && /^\d+$/.test(raw) ? Number(raw) : 0;
  return ms >= 1_000 && ms <= 60_000 ? ms : SSE_FALLBACK_POLL_MS;
}

export function getLiveFallbackPollMs(mode: DataMode, sseConnected: boolean): number | false {
  if (mode !== "live" || sseConnected) return false;
  try {
    return fallbackPollMs(globalThis.localStorage?.getItem("vernier.sseFallbackMs") ?? null);
  } catch {
    return SSE_FALLBACK_POLL_MS;
  }
}

export function attachDeskSSE(
  source: DeskEventSourceLike,
  callbacks: DeskSSEInvalidationCallbacks,
  debounceMs = 200,
): () => void {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let pendingState = false;
  let pendingKnowledge = false;
  let pendingClaims = false;
  let hasOpened = false;
  let needsResync = false;

  const flush = () => {
    timer = null;
    const doState = pendingState;
    const doKnowledge = pendingKnowledge;
    const doClaims = pendingClaims;
    pendingState = false;
    pendingKnowledge = false;
    pendingClaims = false;
    if (doState) callbacks.invalidateState();
    if (doKnowledge) callbacks.invalidateKnowledge();
    if (doClaims) callbacks.invalidateClaims?.();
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
    if (shouldInvalidateClaimsForSSEKind(kind)) {
      pendingClaims = true;
    }

    // Bound the delay from the first event, even on a continuous stream.
    if (timer === null) timer = setTimeout(flush, debounceMs);
  };

  source.onopen = () => {
    const isReconnect = hasOpened || needsResync;
    hasOpened = true;
    needsResync = false;
    callbacks.onConnectionChange?.(true);
    if (isReconnect) {
      // The reconnect refresh covers events queued before disconnection.
      if (timer !== null) clearTimeout(timer);
      pendingState = pendingKnowledge = pendingClaims = true;
      flush();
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

// An update during a GET may be newer than that GET's snapshot. Join the
// in-flight request without cancelling it, then fetch once for all callers
// that arrived during it. A later wave must not delay those callers forever.
function createStateRefresh(client: QueryClient) {
  const filter = { queryKey: getGetStateQueryKey(), exact: true };
  const refresh = () => client.invalidateQueries(filter, { cancelRefetch: false });
  let queued: Promise<void> | undefined;
  return () => {
    if (queued) return queued;
    if (!client.isFetching(filter)) return refresh();
    queued = refresh().then(() => {
      queued = undefined;
      return refresh();
    });
    return queued;
  };
}

export function useDeskSync(mode: DataMode) {
  const queryClient = useQueryClient();
  const [sseConnected, setSseConnected] = React.useState(false);

  const refreshState = React.useMemo(() => createStateRefresh(queryClient), [queryClient]);
  const invalidateState = React.useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: getGetDaySummaryQueryKey() });
    return refreshState();
  }, [queryClient, refreshState]);

  const invalidateKnowledge = React.useCallback(() => {
    queryClient.invalidateQueries({ queryKey: getGetKnowledgeQueryKey() });
  }, [queryClient]);

  const invalidateClaims = React.useCallback(() => {
    queryClient.invalidateQueries({ queryKey: getGetClaimsQueryKey() });
  }, [queryClient]);

  const invalidateAll = React.useCallback(() => {
    const refreshed = invalidateState();
    invalidateKnowledge();
    invalidateClaims();
    return refreshed;
  }, [invalidateState, invalidateKnowledge, invalidateClaims]);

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
      invalidateClaims,
      onConnectionChange: setSseConnected,
    });
  }, [mode, invalidateState, invalidateKnowledge, invalidateClaims]);

  return { sseConnected, invalidateAll };
}
