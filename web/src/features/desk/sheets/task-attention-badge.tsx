import { useEffect, useState } from "react";
import { fetchTaskAttention, type TaskAttention } from "@/api/desk/attention";
import { acquireSharedDeskEventSource } from "@/api/desk/sse-hub";
import { attachDeskSSE } from "@/api/desk/sse-state-sync";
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

const FALLBACK_REFRESH_INTERVAL_MS = 15_000;

function useTaskAttentionStatus(taskId: string): BadgeStatus | null {
  const [result, setResult] = useState<{
    taskId: string;
    status: BadgeStatus | null;
  }>();

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number | undefined;
    let inFlight = false;

    async function refresh() {
      if (inFlight || signal.aborted) return;
      inFlight = true;
      window.clearTimeout(timer);
      try {
        if (!document.hidden) {
          const { summary } = await fetchTaskAttention(taskId, signal);
          if (!signal.aborted)
            setResult({ taskId, status: badgeStatus(summary) });
        }
      } catch {
        if (!signal.aborted) setResult({ taskId, status: null });
      } finally {
        inFlight = false;
        if (!signal.aborted)
          timer = window.setTimeout(refresh, FALLBACK_REFRESH_INTERVAL_MS);
      }
    }

    const detachSSE =
      typeof EventSource !== "undefined"
        ? attachDeskSSE(acquireSharedDeskEventSource(), {
            invalidateState: () => {
              void refresh();
            },
            invalidateKnowledge: () => {},
          })
        : undefined;

    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
      detachSSE?.();
    };
  }, [taskId]);

  return result?.taskId === taskId ? result.status : null;
}

export function TaskAttentionBadge({ taskId }: { taskId: string }) {
  const status = useTaskAttentionStatus(taskId);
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
