import type { QueryClient } from "@tanstack/react-query";
import {
  getGetDaySummaryQueryKey,
  getGetStateQueryKey,
} from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { parseDeskSSEEvent } from "@/lib/runtime-schemas";
import { isAuthRequired } from "./auth-session";
import { bindEventSourceHandlers, type DeskEventSourceLike } from "./sse-hub";
import {
  fallbackPollMs,
  isBrowserOnline,
  isDeskDetailQueryKey,
  isDocumentVisible,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
} from "./sse-resilience";
import type { DataMode } from "./types";

export interface DeskSSEInvalidationCallbacks {
  invalidateState: (minRev?: number) => void;
  invalidateKnowledge: () => void;
  invalidateClaims?: () => void;
  onConnectionChange?: (connected: boolean) => void;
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

function readLoadedStateRev(client: QueryClient): number | null {
  return readQueryRev(client.getQueryData<StateSnapshot>(getGetStateQueryKey()));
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

  const unbind = bindEventSourceHandlers(source, {
    events: [["update", handleEvent]],
    onMessage: handleEvent,
    onOpen: () => {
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
    },
    onError: () => {
      needsResync = true;
      callbacks.onConnectionChange?.(false);
    },
  });

  return () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    unbind();
    callbacks.onConnectionChange?.(false);
  };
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
      else {
        queuedTargetRev =
          queuedTargetRev === undefined ? targetRev : Math.max(queuedTargetRev, targetRev);
      }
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
