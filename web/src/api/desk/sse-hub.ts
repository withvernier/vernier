import {
  createEventSource,
  type EventSourceClient,
  type EventSourceMessage,
  type FetchLike,
} from "eventsource-client";
import {
  getSessionAuthToken,
  isAuthRequired,
  probeAuthSession,
  resolveDeskUrl,
  subscribeAuthRequired,
} from "./auth-session";
import { computeReconnectDelayMs, isBrowserOnline } from "./sse-resilience";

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

export interface DeskEventSubscriptionHandlers {
  events?: readonly string[];
  onEvent?: (type: string, ev: MessageEvent) => void;
  onMessage?: (ev: MessageEvent) => void;
  onOpen?: (ev: Event) => void;
  onError?: (ev: Event) => void;
}

export interface BoundEventSourceHandlers {
  events?: ReadonlyArray<readonly [string, EventListener]>;
  onMessage?: ((ev: MessageEvent) => unknown) | null;
  onOpen?: ((ev: Event) => unknown) | null;
  onError?: ((ev: Event) => unknown) | null;
  closeOnDetach?: boolean;
}

export function bindEventSourceHandlers(
  source: DeskEventSourceLike,
  handlers: BoundEventSourceHandlers,
): () => void {
  const events = handlers.events ?? [];
  for (const [type, listener] of events) {
    source.addEventListener(type, listener);
  }
  source.onmessage = handlers.onMessage ?? null;
  source.onopen = handlers.onOpen ?? null;
  source.onerror = handlers.onError ?? null;

  let active = true;
  return () => {
    if (!active) return;
    active = false;
    for (const [type, listener] of events) {
      source.removeEventListener(type, listener);
    }
    source.onmessage = null;
    source.onopen = null;
    source.onerror = null;
    if (handlers.closeOnDetach !== false) {
      source.close();
    }
  };
}

const EVENT_SOURCE_CONNECTING = 0;
const EVENT_SOURCE_OPEN = 1;
const EVENT_SOURCE_CLOSED = 2;

function isCustomMockEventSource(): boolean {
  if (typeof EventSource !== "function") return false;
  try {
    return !/\[native code\]/.test(Function.prototype.toString.call(EventSource));
  } catch {
    return false;
  }
}

export function buildDeskSSEHeaders(
  extraHeaders?: Record<string, string>,
): Record<string, string> | undefined {
  const token = getSessionAuthToken();
  if (!token && !extraHeaders) return undefined;
  return {
    ...(extraHeaders ?? {}),
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
  };
}

export interface DeskFetchEventSourceOptions {
  fetch?: FetchLike;
  headers?: Record<string, string>;
  initialLastEventId?: string;
}

function makeMessageEvent(type: string, msg: EventSourceMessage): MessageEvent {
  if (typeof MessageEvent === "function") {
    return new MessageEvent(type, { data: msg.data, lastEventId: msg.id ?? "" });
  }
  return { type, data: msg.data, lastEventId: msg.id ?? "" } as unknown as MessageEvent;
}

function makeSimpleEvent(type: string): Event {
  if (typeof Event === "function") return new Event(type);
  return { type } as unknown as Event;
}

/**
 * Creates a DeskEventSourceLike backed by `eventsource-client` (fetch streaming),
 * supporting `Authorization` headers, `Last-Event-ID`, and automatic reconnection.
 */
export function createFetchEventSource(
  url: string,
  options?: DeskFetchEventSourceOptions,
): DeskEventSourceLike {
  const listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  let onopen: ((ev: Event) => unknown) | null = null;
  let onerror: ((ev: Event) => unknown) | null = null;
  let onmessage: ((ev: MessageEvent) => unknown) | null = null;
  let closed = false;
  let client: EventSourceClient | null = null;

  const headers = buildDeskSSEHeaders(options?.headers);
  client = createEventSource({
    url,
    credentials: "include",
    ...(headers ? { headers } : {}),
    ...(options?.fetch ? { fetch: options.fetch } : {}),
    ...(options?.initialLastEventId
      ? { initialLastEventId: options.initialLastEventId }
      : {}),
    onConnect: () => {
      if (closed) return;
      onopen?.(makeSimpleEvent("open"));
    },
    onDisconnect: () => {
      if (closed) return;
      onerror?.(makeSimpleEvent("error"));
    },
    onMessage: (msg) => {
      if (closed) return;
      const eventType = msg.event?.trim() || "message";
      const ev = makeMessageEvent(eventType, msg);
      if (eventType === "message") {
        onmessage?.(ev);
      }
      const set = listeners.get(eventType);
      if (set) {
        for (const listener of Array.from(set)) {
          invokeEventListener(listener, ev);
        }
      }
    },
  });

  return {
    get readyState() {
      if (closed || !client) return EVENT_SOURCE_CLOSED;
      if (client.readyState === "open") return EVENT_SOURCE_OPEN;
      if (client.readyState === "connecting") return EVENT_SOURCE_CONNECTING;
      return EVENT_SOURCE_CLOSED;
    },
    get onopen() {
      return onopen;
    },
    set onopen(fn) {
      onopen = fn;
    },
    get onerror() {
      return onerror;
    },
    set onerror(fn) {
      onerror = fn;
    },
    get onmessage() {
      return onmessage;
    },
    set onmessage(fn) {
      onmessage = fn;
    },
    addEventListener(type, listener) {
      if (closed) return;
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(listener);
    },
    removeEventListener(type, listener) {
      const set = listeners.get(type);
      if (!set) return;
      set.delete(listener);
      if (set.size === 0) listeners.delete(type);
    },
    close() {
      if (closed) return;
      closed = true;
      listeners.clear();
      onopen = null;
      onerror = null;
      onmessage = null;
      client?.close();
      client = null;
    },
  };
}

export function canOpenDeskEventSource(): boolean {
  return typeof EventSource === "function" || typeof fetch === "function";
}

export function openDeskEventSource(
  url: string,
  options?: DeskFetchEventSourceOptions,
): DeskEventSourceLike | null {
  if (!options?.fetch && isCustomMockEventSource()) {
    return new EventSource(url) as DeskEventSourceLike;
  }
  if (typeof options?.fetch === "function" || typeof fetch === "function") {
    return createFetchEventSource(url, options);
  }
  if (typeof EventSource === "function") {
    return new EventSource(url) as DeskEventSourceLike;
  }
  return null;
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
let authResetSubscribed = false;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let reconnectAttempt = 0;

function clearReconnectTimer(): void {
  if (reconnectTimer === null) return;
  globalThis.clearTimeout(reconnectTimer);
  reconnectTimer = null;
}

function scheduleSharedReconnect(): void {
  if (reconnectTimer !== null || hubEntries.size === 0 || isAuthRequired() || !isBrowserOnline()) {
    return;
  }
  const delay = computeReconnectDelayMs(reconnectAttempt);
  reconnectAttempt += 1;
  reconnectTimer = globalThis.setTimeout(() => {
    reconnectTimer = null;
    if (hubEntries.size === 0 || isAuthRequired() || !isBrowserOnline()) return;
    ensureSharedEventSource();
  }, delay);
}

function ensureAuthResetSubscription(): void {
  if (authResetSubscribed) return;
  authResetSubscribed = true;
  subscribeAuthRequired(() => {
    if (isAuthRequired()) {
      reconnectAttempt = 0;
      teardownSharedEventSource();
    } else if (hubEntries.size > 0) {
      reconnectAttempt = 0;
      ensureSharedEventSource();
    }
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

function hasHubListenerForType(type: string): boolean {
  for (const entry of hubEntries) {
    const set = entry.listeners.get(type);
    if (set && set.size > 0) return true;
  }
  return false;
}

function detachUnusedSharedEventType(type: string): void {
  const dispatch = attachedEventTypes.get(type);
  if (!dispatch || hasHubListenerForType(type)) return;
  sharedEventSource?.removeEventListener(type, dispatch);
  attachedEventTypes.delete(type);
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
  if (!canOpenDeskEventSource()) return null;
  clearReconnectTimer();
  const source = openDeskEventSource(resolveDeskUrl("/api/events"));
  if (!source) return null;
  sharedEventSource = source;
  sharedConnected = false;
  source.onopen = (ev) => {
    reconnectAttempt = 0;
    clearReconnectTimer();
    sharedConnected = true;
    for (const entry of Array.from(hubEntries)) entry.onOpen?.(ev);
  };
  source.onerror = (ev) => {
    sharedConnected = false;
    if (isBrowserOnline() && !isAuthRequired()) {
      void probeAuthSession();
    }
    for (const entry of Array.from(hubEntries)) entry.onError?.(ev);
    if (source.readyState === EVENT_SOURCE_CLOSED && !isAuthRequired()) {
      teardownSharedEventSource();
      scheduleSharedReconnect();
    }
  };
  source.onmessage = (ev) => {
    for (const entry of Array.from(hubEntries)) entry.onMessage?.(ev);
  };
  attachAllHubEventTypes(source);
  return source;
}

function teardownSharedEventSource(): void {
  clearReconnectTimer();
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
      if (set.size === 0) {
        entry.listeners.delete(type);
        detachUnusedSharedEventType(type);
      }
    },
    close() {
      if (closed) return;
      closed = true;
      const removedTypes = Array.from(entry.listeners.keys());
      entry.listeners.clear();
      entry.onMessage = null;
      entry.onOpen = null;
      entry.onError = null;
      hubEntries.delete(entry);
      if (hubEntries.size === 0) {
        reconnectAttempt = 0;
        teardownSharedEventSource();
      } else {
        for (const type of removedTypes) {
          detachUnusedSharedEventType(type);
        }
      }
    },
  };
}

export function subscribeDeskEvents(handlers: DeskEventSubscriptionHandlers): () => void {
  const source = acquireSharedDeskEventSource();
  const eventNames = handlers.events ?? ["update"];
  const events: Array<readonly [string, EventListener]> = handlers.onEvent
    ? eventNames.map((type) => [
        type,
        (ev: Event) => handlers.onEvent?.(type, ev as MessageEvent),
      ])
    : [];

  return bindEventSourceHandlers(source, {
    events,
    onMessage: handlers.onMessage
      ? (ev) => handlers.onMessage?.(ev)
      : handlers.onEvent
        ? (ev) => handlers.onEvent?.("message", ev)
        : null,
    onOpen: handlers.onOpen ? (ev) => handlers.onOpen?.(ev) : null,
    onError: handlers.onError ? (ev) => handlers.onError?.(ev) : null,
  });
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
