import * as React from "react";
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import {
  getGetClaimsQueryKey,
  getGetDaySummaryQueryKey,
  getGetKnowledgeQueryKey,
  getGetStateQueryKey,
} from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { parseDeskSSEEvent } from "@/lib/runtime-schemas";
import {
  isAuthRequired,
  probeAuthSession,
  resolveDeskUrl,
  subscribeAuthRequired,
  useAuthRequired,
} from "./auth-session";
import {
  fallbackPollMs,
  isBrowserOnline,
  isDeskDetailQueryKey,
  isDocumentVisible,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
  useOnlineAndVisibility,
} from "./sse-resilience";
import type { DataMode } from "./types";

export {
  fallbackPollMs,
  isDeskDetailQueryKey,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
};

export interface DeskEventSourceLike {
  readonly readyState?: number;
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
  invalidateState: (minRev?: number) => void;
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

const IGNORED_SSE_EVENT_KINDS = new Set(["ping", "heartbeat"]);

export interface LiveFallbackPollOptions {
  online?: boolean;
  visible?: boolean;
  authRequired?: boolean;
}

export function getLiveFallbackPollMs(
  mode: DataMode,
  sseConnected: boolean,
  opts?: LiveFallbackPollOptions,
): number | false {
  if (mode !== "live" || sseConnected) return false;
  if (opts?.authRequired ?? isAuthRequired()) return false;
  if ((opts?.online ?? isBrowserOnline()) === false) return false;
  if ((opts?.visible ?? isDocumentVisible()) === false) return false;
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
const EVENT_SOURCE_CLOSED = 2;
let sharedEventSource: DeskEventSourceLike | null = null;
let sharedConnected = false;
let authResetSubscribed = false;

function ensureAuthResetSubscription(): void {
  if (authResetSubscribed) return;
  authResetSubscribed = true;
  subscribeAuthRequired(() => {
    if (isAuthRequired()) teardownSharedEventSource();
    else if (hubEntries.size > 0) ensureSharedEventSource();
  });
}

function attachAllHubEventTypes(source: DeskEventSourceLike): void {
  for (const entry of hubEntries) {
    for (const type of entry.listeners.keys()) ensureSharedEventType(source, type);
  }
}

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
  ensureAuthResetSubscription();
  if (isAuthRequired()) return null;
  if (sharedEventSource?.readyState === EVENT_SOURCE_CLOSED) {
    teardownSharedEventSource();
  }
  if (sharedEventSource) return sharedEventSource;
  if (typeof EventSource === "undefined") return null;
  const source = new EventSource(resolveDeskUrl("/api/events")) as DeskEventSourceLike;
  sharedEventSource = source;
  sharedConnected = false;
  source.onopen = (ev) => {
    sharedConnected = true;
    for (const entry of Array.from(hubEntries)) entry.onOpen?.(ev);
  };
  source.onerror = (ev) => {
    sharedConnected = false;
    if (isBrowserOnline() && !isAuthRequired()) {
      void probeAuthSession();
    }
    for (const entry of Array.from(hubEntries)) entry.onError?.(ev);
  };
  source.onmessage = (ev) => {
    for (const entry of Array.from(hubEntries)) entry.onMessage?.(ev);
  };
  attachAllHubEventTypes(source);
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
  let pendingStateMinRev: number | undefined;
  let pendingStateForce = false;
  let pendingKnowledge = false;
  let pendingClaims = false;
  let hasOpened = false;
  let needsResync = false;

  const flush = () => {
    timer = null;
    const doState = pendingState;
    const minRev = pendingStateForce ? undefined : pendingStateMinRev;
    const doKnowledge = pendingKnowledge;
    const doClaims = pendingClaims;
    pendingState = false;
    pendingStateMinRev = undefined;
    pendingStateForce = false;
    pendingKnowledge = false;
    pendingClaims = false;
    if (doState) callbacks.invalidateState(minRev);
    if (doKnowledge) callbacks.invalidateKnowledge();
    if (doClaims) callbacks.invalidateClaims?.();
  };

  const handleEvent = (ev: Event) => {
    const rawData = (ev as MessageEvent).data;
    const parsed = parseDeskSSEEvent(rawData);
    if (!parsed.ok) return;

    const { kind } = parsed.data;
    if (IGNORED_SSE_EVENT_KINDS.has(kind)) return;

    const evRev = normalizeMinRev(parsed.data.rev);
    const hitConnectedRev = kind === "connected" && evRev !== undefined;
    const hitState = hitConnectedRev || shouldInvalidateStateForSSEKind(kind);
    const hitKnowledge = shouldInvalidateKnowledgeForSSEKind(kind);
    const hitClaims = shouldInvalidateClaimsForSSEKind(kind);
    if (!hitState && !hitKnowledge && !hitClaims) return;

    if (hitState) {
      pendingState = true;
      if (evRev !== undefined) {
        pendingStateMinRev =
          pendingStateMinRev === undefined ? evRev : Math.max(pendingStateMinRev, evRev);
      } else {
        pendingStateForce = true;
      }
    }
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
      pendingStateForce = true;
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

function normalizeMinRev(minRev: unknown): number | undefined {
  return typeof minRev === "number" && Number.isSafeInteger(minRev) && minRev > 0
    ? minRev
    : undefined;
}

function readQueryRev(data: unknown): number | null {
  if (!data || typeof data !== "object") return null;
  const raw = data as { rev?: unknown; data?: { rev?: unknown } };
  return normalizeMinRev(raw.rev ?? raw.data?.rev) ?? null;
}

function readLoadedStateRev(client: QueryClient): number | null {
  return readQueryRev(client.getQueryData<StateSnapshot>(getGetStateQueryKey()));
}

// An update during a GET may be newer than that GET's snapshot. Join the
// in-flight request without cancelling it, then fetch once only if the loaded
// snapshot is still older than targetRev (or an unconditional refresh arrived).
export function createStateRefresh(client: QueryClient) {
  const filter = { queryKey: getGetStateQueryKey(), exact: true };
  const refresh = () => client.invalidateQueries(filter, { cancelRefetch: false });
  let queued: Promise<void> | undefined;
  let queuedForce = false;
  let queuedTargetRev: number | undefined;

  return (minRev?: number): Promise<void> => {
    const targetRev = normalizeMinRev(minRev);
    if (targetRev !== undefined) {
      const loadedRev = readLoadedStateRev(client);
      if (loadedRev !== null && loadedRev >= targetRev) return Promise.resolve();
    }
    if (queued) {
      if (targetRev === undefined) queuedForce = true;
      else queuedTargetRev = queuedTargetRev === undefined ? targetRev : Math.max(queuedTargetRev, targetRev);
      return queued;
    }
    if (!client.isFetching(filter)) return refresh();

    queuedForce = targetRev === undefined;
    queuedTargetRev = targetRev;
    queued = refresh().then(
      () => {
        const needForce = queuedForce;
        const needRev = queuedTargetRev;
        queued = undefined;
        queuedForce = false;
        queuedTargetRev = undefined;
        if (!needForce && needRev !== undefined) {
          const loadedRev = readLoadedStateRev(client);
          if (loadedRev !== null && loadedRev >= needRev) return;
        }
        return refresh();
      },
      (err) => {
        queued = undefined;
        queuedForce = false;
        queuedTargetRev = undefined;
        throw err;
      },
    );
    return queued;
  };
}

const stateRefreshByClient = new WeakMap<QueryClient, (minRev?: number) => Promise<void>>();

function getSharedStateRefresh(client: QueryClient): (minRev?: number) => Promise<void> {
  let fn = stateRefreshByClient.get(client);
  if (!fn) {
    fn = createStateRefresh(client);
    stateRefreshByClient.set(client, fn);
  }
  return fn;
}

export function invalidateDeskState(client: QueryClient, minRev?: number): Promise<void> {
  const targetRev = normalizeMinRev(minRev);
  const dayKey = getGetDaySummaryQueryKey();
  const dayRev = readQueryRev(client.getQueryData(dayKey));
  if (targetRev === undefined || dayRev === null || dayRev < targetRev) {
    void client.invalidateQueries({ queryKey: dayKey });
  }
  void client.invalidateQueries({
    predicate: (query) => {
      if (!isDeskDetailQueryKey(query.queryKey)) return false;
      if (targetRev === undefined) return true;
      const rev = readQueryRev(query.state.data);
      return rev === null || rev < targetRev;
    },
    refetchType: "active",
  });
  return getSharedStateRefresh(client)(targetRev);
}

export function useDeskSync(mode: DataMode) {
  const queryClient = useQueryClient();
  const [sseConnected, setSseConnected] = React.useState(false);
  const { authRequired } = useAuthRequired();

  const invalidateState = React.useCallback(
    (minRev?: number) => invalidateDeskState(queryClient, minRev),
    [queryClient],
  );
  const invalidateKnowledge = React.useCallback(() => {
    queryClient.invalidateQueries({ queryKey: getGetKnowledgeQueryKey() });
  }, [queryClient]);
  const invalidateClaims = React.useCallback(() => {
    queryClient.invalidateQueries({ queryKey: getGetClaimsQueryKey() });
  }, [queryClient]);
  const invalidateAll = React.useCallback(
    (minRev?: number) => {
      const refreshed = invalidateState(normalizeMinRev(minRev));
      invalidateKnowledge();
      invalidateClaims();
      return refreshed;
    },
    [invalidateState, invalidateKnowledge, invalidateClaims],
  );

  const { online, visible } = useOnlineAndVisibility(
    mode === "live" && !authRequired,
    React.useCallback(() => {
      void invalidateAll();
    }, [invalidateAll]),
  );

  React.useEffect(() => {
    if (mode === "live") {
      if (authRequired || !online) {
        setSseConnected(false);
        return;
      }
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
  }, [mode, authRequired, online, invalidateState, invalidateKnowledge, invalidateClaims]);

  return { sseConnected, invalidateAll, online, visible, authRequired };
}
