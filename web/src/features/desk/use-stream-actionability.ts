import { useQuery, useQueryClient } from "@tanstack/react-query";
import * as React from "react";
import {
  ACTIONABILITY_PATH,
  type ActionabilityPage,
  fetchActionability,
  isActionabilityUnavailable,
  type TaskActionability,
} from "@/api/desk/actionability";
import { resolveDeskUrl, useAuthRequired } from "@/api/desk/auth-session";
import { useOnlineAndVisibility } from "@/api/desk/sse-resilience";
import {
  acquireStandaloneDeskSSE,
  getLiveFallbackPollMs,
  useDeskSSEConnected,
} from "@/api/desk/sse-state-sync";
import type { StreamEntity } from "@/lib/stream-items";

const STREAM_ACTIONABILITY_PAGE_SIZE = 200;

export type ActionabilityByKey = ReadonlyMap<string, TaskActionability>;

export function buildActionabilityLookup(
  items: readonly TaskActionability[],
): Map<string, TaskActionability> {
  const map = new Map<string, TaskActionability>();
  for (const item of items) {
    map.set(item.task_id, item);
    if (item.code) map.set(item.code, item);
  }
  return map;
}

export function lookupEntityActionability(
  entity: StreamEntity,
  byKey?: ActionabilityByKey,
): TaskActionability | undefined {
  if (!byKey || byKey.size === 0) return undefined;
  if (entity.taskItem?.id) {
    const byTaskId = byKey.get(entity.taskItem.id);
    if (byTaskId) return byTaskId;
  }
  return byKey.get(entity.code) ?? byKey.get(entity.id);
}

async function fetchStreamActionabilitySnapshot(
  includeClosed: boolean,
  signal?: AbortSignal,
): Promise<ActionabilityPage> {
  const first = await fetchActionability(
    {
      include_closed: includeClosed,
      limit: STREAM_ACTIONABILITY_PAGE_SIZE,
    },
    signal,
  );
  const expectedTotal = includeClosed
    ? first.counts.total
    : first.counts.mine + first.counts.other;
  if (
    first.items.length < STREAM_ACTIONABILITY_PAGE_SIZE ||
    first.items.length >= expectedTotal
  ) {
    return first;
  }

  const items = [...first.items];
  while (items.length < expectedTotal) {
    const next = await fetchActionability(
      {
        include_closed: includeClosed,
        limit: STREAM_ACTIONABILITY_PAGE_SIZE,
        offset: items.length,
      },
      signal,
    );
    if (next.items.length === 0) break;
    if (next.rev !== first.rev) {
      return fetchActionability(
        {
          include_closed: includeClosed,
          limit: Math.max(STREAM_ACTIONABILITY_PAGE_SIZE, expectedTotal),
        },
        signal,
      );
    }
    items.push(...next.items);
    if (next.items.length < STREAM_ACTIONABILITY_PAGE_SIZE) break;
  }
  return { ...first, items };
}

export interface StreamActionabilityOptions {
  isLive: boolean;
  includeClosed?: boolean;
  rev?: number;
}

export interface StreamActionabilityState {
  byKey?: ActionabilityByKey;
  page?: ActionabilityPage;
  rev?: number;
  isServerDriven: boolean;
  isUnavailable: boolean;
  refetch: () => Promise<unknown>;
}

interface SharedInFlightRequest {
  promise: Promise<ActionabilityPage>;
  controller: AbortController;
  waiters: number;
  revKey: string;
}

interface SharedScopeState {
  subscribers: number;
  inFlight: SharedInFlightRequest | null;
  cachedByRev: Map<string, ActionabilityPage>;
  latestPage: ActionabilityPage | null;
}

const sharedActionabilityByScope = new Map<string, SharedScopeState>();

function getSharedScopeState(scopeKey: string): SharedScopeState {
  let state = sharedActionabilityByScope.get(scopeKey);
  if (!state) {
    state = {
      subscribers: 0,
      inFlight: null,
      cachedByRev: new Map(),
      latestPage: null,
    };
    sharedActionabilityByScope.set(scopeKey, state);
  }
  return state;
}

function retainSharedScope(scopeKey: string): () => void {
  const state = getSharedScopeState(scopeKey);
  state.subscribers += 1;
  let released = false;
  return () => {
    if (released) return;
    released = true;
    state.subscribers = Math.max(0, state.subscribers - 1);
    if (state.subscribers === 0 && !state.inFlight) {
      sharedActionabilityByScope.delete(scopeKey);
    }
  };
}

function awaitSharedInFlight(
  inFlight: SharedInFlightRequest,
  signal?: AbortSignal,
): Promise<ActionabilityPage> {
  if (!signal) return inFlight.promise;
  if (signal.aborted) {
    return Promise.reject(
      signal.reason ?? new DOMException("Aborted", "AbortError"),
    );
  }
  inFlight.waiters += 1;
  return new Promise<ActionabilityPage>((resolve, reject) => {
    const onAbort = () => {
      inFlight.waiters = Math.max(0, inFlight.waiters - 1);
      if (inFlight.waiters === 0) {
        inFlight.controller.abort(signal.reason);
      }
      reject(signal.reason ?? new DOMException("Aborted", "AbortError"));
    };
    signal.addEventListener("abort", onAbort, { once: true });
    inFlight.promise.then(
      (page) => {
        signal.removeEventListener("abort", onAbort);
        resolve(page);
      },
      (err) => {
        signal.removeEventListener("abort", onAbort);
        reject(err);
      },
    );
  });
}

function fetchSharedStreamActionability(
  scopeKey: string,
  includeClosed: boolean,
  requestedRev: number | undefined,
  force: boolean,
  signal?: AbortSignal,
): Promise<ActionabilityPage> {
  const state = getSharedScopeState(scopeKey);
  const revKey = requestedRev != null ? String(requestedRev) : "latest";

  if (!force) {
    if (requestedRev != null) {
      const exact = state.cachedByRev.get(revKey);
      if (exact) return Promise.resolve(exact);
      if (state.latestPage && state.latestPage.rev >= requestedRev) {
        return Promise.resolve(state.latestPage);
      }
    } else if (state.latestPage) {
      return Promise.resolve(state.latestPage);
    }
  }

  if (state.inFlight && state.inFlight.revKey === revKey) {
    return awaitSharedInFlight(state.inFlight, signal);
  }

  const controller = new AbortController();
  const inFlight: SharedInFlightRequest = {
    controller,
    waiters: 0,
    revKey,
    promise: fetchStreamActionabilitySnapshot(includeClosed, controller.signal)
      .then((page) => {
        state.latestPage = page;
        state.cachedByRev.set(String(page.rev), page);
        if (requestedRev != null) {
          state.cachedByRev.set(revKey, page);
        }
        return page;
      })
      .finally(() => {
        if (state.inFlight === inFlight) {
          state.inFlight = null;
        }
        if (state.subscribers === 0 && !state.inFlight) {
          sharedActionabilityByScope.delete(scopeKey);
        }
      }),
  };
  state.inFlight = inFlight;
  return awaitSharedInFlight(inFlight, signal);
}

/** Clears module-level actionability cache (primarily for isolated tests). */
export function clearStreamActionabilityCache(): void {
  for (const state of sharedActionabilityByScope.values()) {
    state.inFlight?.controller.abort();
  }
  sharedActionabilityByScope.clear();
}

export function useStreamActionability({
  isLive,
  includeClosed = true,
  rev: requestedRev,
}: StreamActionabilityOptions): StreamActionabilityState {
  const queryClient = useQueryClient();
  const { authRequired } = useAuthRequired();
  const sseConnected = useDeskSSEConnected();
  const { online, visible } = useOnlineAndVisibility(isLive && !authRequired);
  const fallbackPollInterval = getLiveFallbackPollMs(
    isLive ? "live" : "demo",
    sseConnected,
    { online, visible, authRequired },
  );
  const deskUrl = resolveDeskUrl(ACTIONABILITY_PATH);
  const scopeKey = `${deskUrl}|${includeClosed ? "1" : "0"}`;
  const queryKey = React.useMemo(
    () => [deskUrl, "stream", { includeClosed }] as const,
    [deskUrl, includeClosed],
  );
  const forceNextRef = React.useRef(false);

  React.useEffect(() => {
    if (!isLive || authRequired) return;
    return retainSharedScope(scopeKey);
  }, [isLive, authRequired, scopeKey]);

  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => {
      const hasExistingData = queryClient.getQueryData(queryKey) !== undefined;
      const force = forceNextRef.current || hasExistingData;
      forceNextRef.current = false;
      return fetchSharedStreamActionability(
        scopeKey,
        includeClosed,
        requestedRev,
        force,
        signal,
      );
    },
    enabled: isLive && !authRequired,
    staleTime: Number.POSITIVE_INFINITY,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: fallbackPollInterval,
  });

  React.useEffect(() => {
    if (!isLive || authRequired || !online) return;
    return acquireStandaloneDeskSSE(queryClient);
  }, [isLive, authRequired, online, queryClient]);

  const refetch = React.useCallback(() => {
    forceNextRef.current = true;
    const state = sharedActionabilityByScope.get(scopeKey);
    if (state) {
      state.latestPage = null;
      state.cachedByRev.clear();
    }
    return query.refetch();
  }, [query.refetch, scopeKey]);

  const byKey = React.useMemo(
    () =>
      isLive && query.data
        ? buildActionabilityLookup(query.data.items)
        : undefined,
    [isLive, query.data],
  );

  return {
    byKey,
    page: isLive ? query.data : undefined,
    rev: isLive ? query.data?.rev : undefined,
    isServerDriven: Boolean(isLive && query.data),
    isUnavailable: Boolean(
      isLive && query.isError && isActionabilityUnavailable(query.error),
    ),
    refetch,
  };
}
