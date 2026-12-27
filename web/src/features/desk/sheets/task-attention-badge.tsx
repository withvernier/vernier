import { type QueryClient, QueryClientContext, useQuery } from "@tanstack/react-query";
import { useContext, useEffect } from "react";
import { fetchTaskAttention, type TaskAttention } from "@/api/desk/attention";
import { acquireStandaloneDeskSSE } from "@/api/desk/sse-state-sync";
import { getGetTaskAttentionQueryKey } from "@/api/generated/desk";
import { Badge } from "@/components/ui/badge";
import { type MessageKey, useT } from "@/lib/i18n";

const statusVariants = {
  pending: "neutral",
  processing: "info",
  delivered: "info",
  replied: "success",
  processed: "success",
  paused: "warning",
} as const;

type BadgeStatus = keyof typeof statusVariants;

const statusLabelKeys: Record<BadgeStatus, MessageKey> = {
  pending: "attention.pending",
  processing: "attention.processing",
  delivered: "attention.delivered",
  replied: "attention.replied",
  processed: "attention.processed",
  paused: "attention.paused",
};

function badgeStatus({
  status,
  total,
  by_status,
}: TaskAttention["summary"]): BadgeStatus | null {
  if (total === 0) return null;

  switch (status) {
    case "empty":
      return null;
    case "needs_operator":
      return "paused";
    case "processing":
      return by_status.waiting_worker > 0 &&
        !by_status.claimed &&
        !by_status.routing
        ? "delivered"
        : "processing";
    case "pending":
      return by_status.deferred > 0 && !by_status.pending
        ? "paused"
        : "pending";
    case "processed":
      return by_status.replied > 0 ? "replied" : "processed";
  }
}

export const ATTENTION_REFRESH_INTERVAL_MS = 15_000;

function useTaskAttentionStatus(
  taskId: string,
  queryClient: QueryClient,
): BadgeStatus | null {
  useEffect(() => {
    if (typeof EventSource === "undefined") return;
    return acquireStandaloneDeskSSE(queryClient);
  }, [queryClient]);

  const query = useQuery<TaskAttention>(
    {
      queryKey: getGetTaskAttentionQueryKey(taskId),
      queryFn: ({ signal }) => fetchTaskAttention(taskId, signal),
      retry: false,
      refetchOnWindowFocus: false,
      refetchInterval: ATTENTION_REFRESH_INTERVAL_MS,
    },
    queryClient,
  );

  if (query.isError || !query.data) return null;
  return badgeStatus(query.data.summary);
}

function TaskAttentionBadgeConnected({
  taskId,
  queryClient,
}: {
  taskId: string;
  queryClient: QueryClient;
}) {
  const status = useTaskAttentionStatus(taskId, queryClient);
  const t = useT();

  return (
    <div role="status" aria-label={t("attention.announcement")}>
      {status && (
        <Badge className="mb-2" dot variant={statusVariants[status]}>
          {t(statusLabelKeys[status])}
        </Badge>
      )}
    </div>
  );
}

export function TaskAttentionBadge({ taskId }: { taskId: string }) {
  const queryClient = useContext(QueryClientContext);
  const t = useT();

  if (!queryClient) {
    return <div role="status" aria-label={t("attention.announcement")} />;
  }

  return <TaskAttentionBadgeConnected taskId={taskId} queryClient={queryClient} />;
}
