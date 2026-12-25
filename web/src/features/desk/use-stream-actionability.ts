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
}

export interface StreamActionabilityState {
  byKey?: ActionabilityByKey;
  page?: ActionabilityPage;
  rev?: number;
  isServerDriven: boolean;
  isUnavailable: boolean;
  refetch: () => Promise<unknown>;
}

export function useStreamActionability({
  isLive,
  includeClosed = true,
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
  const queryKey = React.useMemo(
    () => [deskUrl, "stream", { includeClosed }] as const,
    [deskUrl, includeClosed],
  );

  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) =>
      fetchStreamActionabilitySnapshot(includeClosed, signal),
    enabled: isLive && !authRequired,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: fallbackPollInterval,
  });

  React.useEffect(() => {
    if (!isLive || authRequired || !online) return;
    return acquireStandaloneDeskSSE(queryClient);
  }, [isLive, authRequired, online, queryClient]);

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
    refetch: query.refetch,
  };
}
