import { useQueryClient } from "@tanstack/react-query";
import * as React from "react";
import {
  getGetClaimsQueryKey,
  getGetKnowledgeQueryKey,
} from "@/api/generated/desk";
import { useAuthRequired } from "./auth-session";
import {
  acquireSharedDeskEventSource,
  bindEventSourceHandlers,
  createSharedSSEFanout,
  getSharedDeskEventSubscriberCount,
  subscribeDeskEvent,
  subscribeDeskEvents,
  type BoundEventSourceHandlers,
  type DeskEventSourceLike,
  type DeskEventSubscriptionHandlers,
} from "./sse-hub";
import {
  fallbackPollMs,
  isDeskDetailQueryKey,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
  useOnlineAndVisibility,
} from "./sse-resilience";
import {
  attachDeskSSE,
  createStateRefresh,
  getLiveFallbackPollMs,
  invalidateDeskState,
  isDeskLiveMode,
  normalizeMinRev,
  registerDemoModeToken,
  type DeskSSEInvalidationCallbacks,
  type LiveFallbackPollOptions,
} from "./sse-state-sync";
import type { DataMode } from "./types";

export {
  acquireSharedDeskEventSource,
  attachDeskSSE,
  bindEventSourceHandlers,
  createSharedSSEFanout,
  createStateRefresh,
  fallbackPollMs,
  getLiveFallbackPollMs,
  getSharedDeskEventSubscriberCount,
  invalidateDeskState,
  isDeskDetailQueryKey,
  isDeskLiveMode,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
  subscribeDeskEvent,
  subscribeDeskEvents,
  type BoundEventSourceHandlers,
  type DeskEventSourceLike,
  type DeskEventSubscriptionHandlers,
  type DeskSSEInvalidationCallbacks,
  type LiveFallbackPollOptions,
};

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
    setSseConnected(false);
    return registerDemoModeToken();
  }, [mode, authRequired, online, invalidateState, invalidateKnowledge, invalidateClaims]);

  return { sseConnected, invalidateAll, online, visible, authRequired };
}
