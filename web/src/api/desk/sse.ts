import * as React from "react";
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import {
  getGetClaimsQueryKey,
  getGetDaySummaryQueryKey,
  getGetKnowledgeQueryKey,
  getGetStateQueryKey,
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

export interface DeskEventSubscriptionHandlers {
  events?: readonly string[];
  onEvent?: (type: string, ev: MessageEvent) => void;
  onMessage?: (ev: MessageEvent) => void;
  onOpen?: (ev: Event) => void;
  onError?: (ev: Event) => void;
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
const NON_STATE_SSE_EVENT_KINDS = new Set([
  "connected",
  "ping",
  "heartbeat",
  "chat",
  "dispatch",
  "dispatches",
  "coordinator",
  "coordinator_log",
  "coordinator_turn",
  "coordinator_card",
  "coordinator_intake",
  "coordinator_journal",
  "autonomy",
  "intake_ready",
]);
const NON_CLAIMS_SSE_EVENT_KINDS = new Set([
  ...NON_STATE_SSE_EVENT_KINDS,
  "run",
  "runs",
  "progress",
  "mail",
]);
const IGNORED_SSE_EVENT_KINDS = new Set(["connected", "ping", "heartbeat"]);

export function shouldInvalidateStateForSSEKind(kind: string | undefined): boolean {
  const normalized = kind?.trim().toLowerCase() ?? "";
  if (!normalized) return false;
  return !NON_STATE_SSE_EVENT_KINDS.has(normalized);
}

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

export function isDeskDetailQueryKey(queryKey: readonly unknown[]): boolean {
  const first = queryKey[0];
  return (
    typeof first === "string" &&
    (first.startsWith("/api/tasks/") ||
      first.startsWith("/api/letters/") ||
      first.startsWith("/api/reviews/"))
  );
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

// Track active demo-mode hooks so detail queries stay silent in demo mode without leaking across tests.
const demoModeTokens = new Set<symbol>();

export function isDeskLiveMode(): boolean {
  return demoModeTokens.size === 0;
}

// Single shared EventSource("/api/events") transport hub driven strictly by subscribers.size.
interface HubEntry {
  listeners: Map<string, Set<EventListenerOrEventListenerObject>>;
  onMessage: ((ev: MessageEvent) => unknown) | null;
  onOpen: ((ev: Event) => unknown) | null;
  onError: ((ev: Event) => unknown) | null;
}

const hubEntries = new Set<HubEntry>();
const attachedEventTypes = new Map<string, EventListener>();
let sharedEventSource: DeskEventSourceLike | null = null;
let sharedConnected = false;

function invokeEventListener(listener: EventListenerOrEventListenerObject, ev: Event): void {
  if (typeof listener === "function") listener(ev);
  else listener.handleEvent(ev);
}

function ensureSharedEventType(source: DeskEventSourceLike, type: string): void {
  if (attachedEventTypes.has(type)) return;
  const dispatch: EventListener = (ev) => {
    for (const entry of Array.from(hubEntries)) {
      const set = entry.listeners.get(type);
      if (!set) continue;
      for (const listener of Array.from(set)) {
        invokeEventListener(listener, ev);
      }
    }
  };
  attachedEventTypes.set(type, dispatch);
  source.addEventListener(type, dispatch);
}

function ensureSharedEventSource(): DeskEventSourceLike | null {
  if (sharedEventSource) return sharedEventSource;
  if (typeof EventSource === "undefined") return null;
  const source = new EventSource("/api/events") as DeskEventSourceLike;
  sharedEventSource = source;
  sharedConnected = false;
  source.onopen = (ev) => {
    sharedConnected = true;
    for (const entry of Array.from(hubEntries)) entry.onOpen?.(ev);
  };
  source.onerror = (ev) => {
    sharedConnected = false;
    for (const entry of Array.from(hubEntries)) entry.onError?.(ev);
  };
  source.onmessage = (ev) => {
    for (const entry of Array.from(hubEntries)) entry.onMessage?.(ev);
  };
  return source;
}

function teardownSharedEventSource(): void {
  if (!sharedEventSource) return;
  const source = sharedEventSource;
  sharedEventSource = null;
  sharedConnected = false;
  for (const [type, dispatch] of attachedEventTypes) {
    source.removeEventListener(type, dispatch);
  }
  attachedEventTypes.clear();
  source.onopen = null;
  source.onerror = null;
  source.onmessage = null;
  source.close();
}

export function getSharedDeskEventSubscriberCount(): number {
  return hubEntries.size;
}

export function acquireSharedDeskEventSource(): DeskEventSourceLike {
  const entry: HubEntry = {
    listeners: new Map(),
    onMessage: null,
    onOpen: null,
    onError: null,
  };
  hubEntries.add(entry);
  ensureSharedEventSource();

  let closed = false;
  let notifiedInitialOpen = false;

  return {
    get onopen() {
      return entry.onOpen;
    },
    set onopen(fn) {
      entry.onOpen = fn;
      if (fn && !closed && sharedConnected && !notifiedInitialOpen) {
        notifiedInitialOpen = true;
        fn(new Event("open"));
      }
    },
    get onerror() {
      return entry.onError;
    },
    set onerror(fn) {
      entry.onError = fn;
    },
    get onmessage() {
      return entry.onMessage;
    },
    set onmessage(fn) {
      entry.onMessage = fn;
    },
    addEventListener(type, listener) {
      if (closed) return;
      let set = entry.listeners.get(type);
      if (!set) {
        set = new Set();
        entry.listeners.set(type, set);
      }
      set.add(listener);
      if (sharedEventSource) ensureSharedEventType(sharedEventSource, type);
    },
    removeEventListener(type, listener) {
      const set = entry.listeners.get(type);
      if (!set) return;
      set.delete(listener);
      if (set.size === 0) entry.listeners.delete(type);
    },
    close() {
      if (closed) return;
      closed = true;
      entry.listeners.clear();
      entry.onMessage = null;
      entry.onOpen = null;
      entry.onError = null;
      hubEntries.delete(entry);
      if (hubEntries.size === 0) {
        teardownSharedEventSource();
      }
    },
  };
}

export function subscribeDeskEvents(handlers: DeskEventSubscriptionHandlers): () => void {
  const source = acquireSharedDeskEventSource();
  const eventNames = handlers.events ?? ["update"];
  const bound: Array<[string, EventListener]> = [];

  if (handlers.onEvent) {
    for (const type of eventNames) {
      const listener: EventListener = (ev) => handlers.onEvent?.(type, ev as MessageEvent);
      bound.push([type, listener]);
      source.addEventListener(type, listener);
    }
  }
  source.onmessage = handlers.onMessage
    ? (ev) => handlers.onMessage?.(ev)
    : handlers.onEvent
      ? (ev) => handlers.onEvent?.("message", ev)
      : null;
  source.onopen = handlers.onOpen ? (ev) => handlers.onOpen?.(ev) : null;
  source.onerror = handlers.onError ? (ev) => handlers.onError?.(ev) : null;

  let active = true;
  return () => {
    if (!active) return;
    active = false;
    for (const [type, listener] of bound) {
      source.removeEventListener(type, listener);
    }
    source.close();
  };
}

export function subscribeDeskEvent(
  eventName: string,
  handler: (ev: MessageEvent) => void,
): () => void {
  return subscribeDeskEvents({
    events: [eventName],
    onEvent: (_type, ev) => handler(ev),
  });
}

// Token-tracked subscriber fanout driven by Map.size so duplicate listeners or repeated unsubscribes never leak.
export function createSharedSSEFanout<TListener>(
  connect: (forEachListener: (invoke: (listener: TListener) => void) => void) => () => void,
): (listener: TListener) => () => void {
  const listenerTokens = new Map<TListener, Set<symbol>>();
  let disconnect: (() => void) | null = null;

  const forEachListener = (invoke: (listener: TListener) => void) => {
    for (const listener of Array.from(listenerTokens.keys())) {
      if (listenerTokens.has(listener)) invoke(listener);
    }
  };

  return (listener: TListener) => {
    const token = Symbol();
    const wasEmpty = listenerTokens.size === 0;
    let tokens = listenerTokens.get(listener);
    if (!tokens) {
      tokens = new Set();
      listenerTokens.set(listener, tokens);
    }
    tokens.add(token);

    if (wasEmpty) {
      disconnect = connect(forEachListener);
    }

    let active = true;
    return () => {
      if (!active) return;
      active = false;
      const existing = listenerTokens.get(listener);
      if (existing) {
        existing.delete(token);
        if (existing.size === 0) listenerTokens.delete(listener);
      }
      if (listenerTokens.size === 0 && disconnect) {
        const cleanup = disconnect;
        disconnect = null;
        cleanup();
      }
    };
  };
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

    const hitState = shouldInvalidateStateForSSEKind(kind);
    const hitKnowledge = shouldInvalidateKnowledgeForSSEKind(kind);
    const hitClaims = shouldInvalidateClaimsForSSEKind(kind);
    if (!hitState && !hitKnowledge && !hitClaims) return;

    if (hitState) pendingState = true;
    if (hitKnowledge) pendingKnowledge = true;
    if (hitClaims) pendingClaims = true;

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
    void queryClient.invalidateQueries({
      predicate: (query) => isDeskDetailQueryKey(query.queryKey),
      refetchType: "active",
    });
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

  React.useEffect(() => {
    if (mode === "live") {
      const source = acquireSharedDeskEventSource();
      return attachDeskSSE(source, {
        invalidateState,
        invalidateKnowledge,
        invalidateClaims,
        onConnectionChange: setSseConnected,
      });
    }
    const token = Symbol("demo");
    demoModeTokens.add(token);
    setSseConnected(false);
    return () => {
      demoModeTokens.delete(token);
    };
  }, [mode, invalidateState, invalidateKnowledge, invalidateClaims]);

  return { sseConnected, invalidateAll };
}
