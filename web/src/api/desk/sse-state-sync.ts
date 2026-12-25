import type { QueryClient, QueryKey } from "@tanstack/react-query";
import * as React from "react";
import {
  getGetDaySummaryQueryKey,
  getGetStateQueryKey,
} from "@/api/generated/desk";
import { parseDeskSSEEvent } from "@/lib/runtime-schemas";
import { isAuthRequired } from "./auth-session";
import {
  acquireSharedDeskEventSource,
  bindEventSourceHandlers,
  type DeskEventSourceLike,
} from "./sse-hub";
import {
  createDeskSSEDetailScopeAccumulator,
  fallbackPollMs,
  isBrowserOnline,
  isDeskActionabilityQueryKey,
  isDeskDetailQueryKey,
  isDocumentVisible,
  matchesDeskDetailQueryScope,
  resolveDeskDetailInvalidationScope,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
  type DeskDetailInvalidationScope,
} from "./sse-resilience";
import type { DataMode } from "./types";

export interface DeskStateInvalidationOptions {
  taskKeys?: readonly string[];
  letterIds?: readonly string[];
  requestIds?: readonly string[];
}

export interface DeskSSEInvalidationCallbacks {
  invalidateState: (minRev?: number, options?: DeskStateInvalidationOptions) => void;
  invalidateKnowledge: () => void;
  invalidateClaims?: () => void;
  onConnectionChange?: (connected: boolean) => void;
}

let activeSSEInvalidationScope: DeskDetailInvalidationScope | undefined;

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

export function registerDemoModeToken(): () => void {
  const token = Symbol("demo");
  demoModeTokens.add(token);
  return () => {
    demoModeTokens.delete(token);
  };
}

export function isDeskLiveMode(): boolean {
  return demoModeTokens.size === 0;
}

export function normalizeMinRev(minRev: unknown): number | undefined {
  return typeof minRev === "number" && Number.isSafeInteger(minRev) && minRev > 0
    ? minRev
    : undefined;
}

function readQueryRev(data: unknown): number | null {
  if (!data || typeof data !== "object") return null;
  const raw = data as { rev?: unknown; data?: { rev?: unknown } };
  return normalizeMinRev(raw.rev ?? raw.data?.rev) ?? null;
}

const primaryDeskSSETokens = new Set<symbol>();
const connectedDeskSSETokens = new Set<symbol>();
const deskSSEStateListeners = new Set<() => void>();

function notifyDeskSSEStateListeners(): void {
  for (const listener of Array.from(deskSSEStateListeners)) {
    listener();
  }
}

export function isDeskSSEConnected(): boolean {
  return connectedDeskSSETokens.size > 0;
}

export function subscribeDeskSSEConnected(listener: () => void): () => void {
  deskSSEStateListeners.add(listener);
  return () => {
    deskSSEStateListeners.delete(listener);
  };
}

export function useDeskSSEConnected(): boolean {
  return React.useSyncExternalStore(
    subscribeDeskSSEConnected,
    isDeskSSEConnected,
    isDeskSSEConnected,
  );
}

interface StandaloneSSEEntry {
  refs: number;
  detach: (() => void) | null;
}

const standaloneSSEByClient = new Map<QueryClient, StandaloneSSEEntry>();

function attachStandaloneSSE(client: QueryClient, entry: StandaloneSSEEntry): void {
  if (entry.detach || primaryDeskSSETokens.size > 0 || entry.refs <= 0) return;
  entry.detach = attachDeskSSEInternal(
    acquireSharedDeskEventSource(),
    {
      invalidateState: (minRev, options) => {
        void invalidateDeskState(client, minRev, options);
      },
      invalidateKnowledge: () => {},
    },
    200,
    false,
  );
}

function detachAllStandaloneSSE(): void {
  for (const entry of standaloneSSEByClient.values()) {
    if (!entry.detach) continue;
    const cleanup = entry.detach;
    entry.detach = null;
    cleanup();
  }
}

function resumeStandaloneSSE(): void {
  if (primaryDeskSSETokens.size > 0) return;
  for (const [client, entry] of standaloneSSEByClient) {
    attachStandaloneSSE(client, entry);
  }
}

// Standalone fallback SSE for isolated components mounted without useDeskSync.
// Automatically yields whenever a primary desk SSE attachment is active.
export function acquireStandaloneDeskSSE(client: QueryClient): () => void {
  let entry = standaloneSSEByClient.get(client);
  if (!entry) {
    entry = { refs: 0, detach: null };
    standaloneSSEByClient.set(client, entry);
  }
  entry.refs += 1;
  attachStandaloneSSE(client, entry);

  let active = true;
  return () => {
    if (!active) return;
    active = false;
    entry.refs -= 1;
    if (entry.refs <= 0) {
      const cleanup = entry.detach;
      entry.detach = null;
      standaloneSSEByClient.delete(client);
      cleanup?.();
    }
  };
}

function invokeStateInvalidationWithScope(
  invalidateState: DeskSSEInvalidationCallbacks["invalidateState"],
  minRev: number | undefined,
  scope: DeskDetailInvalidationScope | undefined,
): void {
  const prevScope = activeSSEInvalidationScope;
  activeSSEInvalidationScope = scope;
  try {
    invalidateState(minRev, scope);
  } finally {
    activeSSEInvalidationScope = prevScope;
  }
}

function attachDeskSSEInternal(
  source: DeskEventSourceLike,
  callbacks: DeskSSEInvalidationCallbacks,
  debounceMs: number,
  isPrimary: boolean,
): () => void {
  const token = Symbol("desk-sse");
  if (isPrimary) {
    primaryDeskSSETokens.add(token);
    detachAllStandaloneSSE();
  }
  let timer: ReturnType<typeof setTimeout> | null = null;
  let pendingState = false;
  let pendingStateMinRev: number | undefined;
  let pendingStateForce = false;
  let pendingKnowledge = false;
  let pendingClaims = false;
  let hasOpened = false;
  let needsResync = false;
  let detached = false;
  const detailScope = createDeskSSEDetailScopeAccumulator();

  const flush = () => {
    timer = null;
    const doState = pendingState;
    const minRev = pendingStateForce ? undefined : pendingStateMinRev;
    const scope = detailScope.consume();
    const doKnowledge = pendingKnowledge;
    const doClaims = pendingClaims;
    pendingState = pendingStateForce = pendingKnowledge = pendingClaims = false;
    pendingStateMinRev = undefined;
    if (doState) invokeStateInvalidationWithScope(callbacks.invalidateState, minRev, scope);
    if (doKnowledge) callbacks.invalidateKnowledge();
    if (doClaims) callbacks.invalidateClaims?.();
  };

  const handleEvent = (ev: Event) => {
    const parsed = parseDeskSSEEvent((ev as MessageEvent).data);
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
      if (hitConnectedRev) detailScope.markAll();
      else detailScope.recordEvent(parsed.data);
      if (evRev !== undefined) {
        pendingStateMinRev =
          pendingStateMinRev === undefined ? evRev : Math.max(pendingStateMinRev, evRev);
      } else {
        pendingStateForce = true;
      }
    }
    if (hitKnowledge) pendingKnowledge = true;
    if (hitClaims) pendingClaims = true;
    if (timer === null) timer = setTimeout(flush, debounceMs);
  };

  const unbind = bindEventSourceHandlers(source, {
    events: [["update", handleEvent]],
    onMessage: handleEvent,
    onOpen: () => {
      const isReconnect = hasOpened || needsResync;
      hasOpened = true;
      needsResync = false;
      if (!connectedDeskSSETokens.has(token)) {
        connectedDeskSSETokens.add(token);
        notifyDeskSSEStateListeners();
      }
      callbacks.onConnectionChange?.(true);
      if (isReconnect) {
        if (timer !== null) clearTimeout(timer);
        pendingState = pendingKnowledge = pendingClaims = pendingStateForce = true;
        detailScope.markAll();
        flush();
      }
    },
    onError: () => {
      needsResync = true;
      if (connectedDeskSSETokens.delete(token)) notifyDeskSSEStateListeners();
      callbacks.onConnectionChange?.(false);
    },
  });

  return () => {
    if (detached) return;
    detached = true;
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    detailScope.reset();
    unbind();
    const wasConnected = connectedDeskSSETokens.delete(token);
    if (isPrimary) {
      primaryDeskSSETokens.delete(token);
      queueMicrotask(resumeStandaloneSSE);
    }
    if (wasConnected) notifyDeskSSEStateListeners();
    callbacks.onConnectionChange?.(false);
  };
}

export function attachDeskSSE(
  source: DeskEventSourceLike,
  callbacks: DeskSSEInvalidationCallbacks,
  debounceMs = 200,
): () => void {
  return attachDeskSSEInternal(source, callbacks, debounceMs, true);
}

type QueryRefreshFn = (minRev?: number) => Promise<void>;

interface QueryRefreshOptions {
  refetchType?: "active" | "inactive" | "all" | "none";
  onIdle?: () => void;
}

// An update during a GET may be newer than that GET's snapshot. Join the
// in-flight request without cancelling it, then fetch once only if the loaded
// snapshot is still older than targetRev (or an unconditional refresh arrived).
function createQueryRefresh(
  client: QueryClient,
  queryKey: QueryKey,
  options?: QueryRefreshOptions,
): QueryRefreshFn {
  const refetchType = options?.refetchType;
  const filter = {
    queryKey,
    exact: true,
    ...(refetchType ? { refetchType } : {}),
  };
  const fetchFilter =
    refetchType === "active"
      ? { queryKey, exact: true, type: "active" as const }
      : { queryKey, exact: true };
  const refresh = () => client.invalidateQueries(filter, { cancelRefetch: false });
  let queued: Promise<void> | undefined;
  let queuedForce = false;
  let queuedTargetRev: number | undefined;

  return (minRev?: number): Promise<void> => {
    const targetRev = normalizeMinRev(minRev);
    if (targetRev !== undefined) {
      const loadedRev = readQueryRev(client.getQueryData(queryKey));
      if (loadedRev !== null && loadedRev >= targetRev) {
        if (!queued) options?.onIdle?.();
        return Promise.resolve();
      }
    }
    if (queued) {
      if (targetRev === undefined) queuedForce = true;
      else {
        queuedTargetRev =
          queuedTargetRev === undefined ? targetRev : Math.max(queuedTargetRev, targetRev);
      }
      return queued;
    }
    if (!client.isFetching(fetchFilter)) {
      options?.onIdle?.();
      return refresh();
    }

    queuedForce = targetRev === undefined;
    queuedTargetRev = targetRev;
    queued = refresh().then(
      () => {
        const needForce = queuedForce;
        const needRev = queuedTargetRev;
        queued = undefined;
        queuedForce = false;
        queuedTargetRev = undefined;
        options?.onIdle?.();
        if (!needForce && needRev !== undefined) {
          const loadedRev = readQueryRev(client.getQueryData(queryKey));
          if (loadedRev !== null && loadedRev >= needRev) return;
        }
        return refresh();
      },
      (err) => {
        queued = undefined;
        queuedForce = false;
        queuedTargetRev = undefined;
        options?.onIdle?.();
        throw err;
      },
    );
    return queued;
  };
}

export function createStateRefresh(client: QueryClient): QueryRefreshFn {
  return createQueryRefresh(client, getGetStateQueryKey());
}

const stateRefreshByClient = new WeakMap<QueryClient, QueryRefreshFn>();
const queryRefreshByClient = new WeakMap<QueryClient, Map<string, QueryRefreshFn>>();

function getSharedStateRefresh(client: QueryClient): QueryRefreshFn {
  let fn = stateRefreshByClient.get(client);
  if (!fn) {
    fn = createStateRefresh(client);
    stateRefreshByClient.set(client, fn);
  }
  return fn;
}

function getQueryRefreshMap(client: QueryClient): Map<string, QueryRefreshFn> {
  let map = queryRefreshByClient.get(client);
  if (!map) {
    map = new Map();
    queryRefreshByClient.set(client, map);
  }
  return map;
}

function refreshTrackedQuery(
  client: QueryClient,
  queryHash: string,
  queryKey: QueryKey,
  targetRev: number | undefined,
): Promise<void> {
  const map = getQueryRefreshMap(client);
  let fn = map.get(queryHash);
  if (!fn) {
    if (targetRev !== undefined) {
      const loadedRev = readQueryRev(client.getQueryData(queryKey));
      if (loadedRev !== null && loadedRev >= targetRev) return Promise.resolve();
    }
    const filter = { queryKey, exact: true, refetchType: "active" as const };
    if (!client.isFetching({ queryKey, exact: true, type: "active" })) {
      return client.invalidateQueries(filter, { cancelRefetch: false });
    }
    fn = createQueryRefresh(client, queryKey, {
      refetchType: "active",
      onIdle: () => {
        if (map.get(queryHash) === fn) map.delete(queryHash);
      },
    });
    map.set(queryHash, fn);
  }
  return fn(targetRev);
}

export function invalidateDeskState(
  client: QueryClient,
  minRev?: number,
  options?: DeskStateInvalidationOptions,
): Promise<void> {
  const targetRev = normalizeMinRev(minRev);
  const dayKey = getGetDaySummaryQueryKey();
  const stateKey = getGetStateQueryKey();
  const stateQueries = client.getQueryCache().findAll({ queryKey: stateKey });
  const detailScope = resolveDeskDetailInvalidationScope(
    options === undefined ? activeSSEInvalidationScope : options,
    stateQueries.map((query) => query.state.data),
  );
  const pending: Promise<void>[] = [];

  for (const query of stateQueries) {
    // The base state uses its shared refresh below. Variants have their own revisions.
    if (query.queryKey.length === stateKey.length) continue;
    pending.push(refreshTrackedQuery(client, query.queryHash, query.queryKey, targetRev));
  }
  for (const query of client.getQueryCache().findAll({ queryKey: dayKey })) {
    pending.push(refreshTrackedQuery(client, query.queryHash, query.queryKey, targetRev));
  }
  for (const query of client.getQueryCache().findAll({
    predicate: (candidate) =>
      isDeskActionabilityQueryKey(candidate.queryKey) ||
      (isDeskDetailQueryKey(candidate.queryKey) &&
        (detailScope === null ||
          matchesDeskDetailQueryScope(candidate.queryKey, candidate.state.data, detailScope))),
  })) {
    pending.push(refreshTrackedQuery(client, query.queryHash, query.queryKey, targetRev));
  }
  pending.push(getSharedStateRefresh(client)(targetRev));

  return Promise.all(pending).then(() => undefined);
}
