import { useEffect, useState } from "react";
import { fetchTaskAttention, type TaskAttention } from "@/api/desk/attention";
import { Badge } from "@/components/ui/badge";
import { type Locale, useLocale } from "@/lib/i18n";

const statusVariants = {
  pending: "neutral",
  processing: "info",
  delivered: "info",
  replied: "success",
  processed: "success",
  paused: "warning",
} as const;

type BadgeStatus = keyof typeof statusVariants;
type BadgeLabels = Record<BadgeStatus | "announcement", string>;

const englishLabels: BadgeLabels = {
  announcement: "Message processing",
  pending: "Waiting",
  processing: "Processing",
  delivered: "Sent to worker",
  replied: "Replied",
  processed: "Processed",
  paused: "Paused",
};

const localizedLabels: Partial<Record<Locale, BadgeLabels>> = {
  ru: {
    announcement: "Обработка сообщений",
    pending: "Ожидает",
    processing: "В обработке",
    delivered: "Передано воркеру",
    replied: "Отвечено",
    processed: "Обработано",
    paused: "На паузе",
  },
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

const REFRESH_INTERVAL_MS = 5_000;

function useTaskAttentionStatus(taskId: string): BadgeStatus | null {
  const [result, setResult] = useState<{
    taskId: string;
    status: BadgeStatus | null;
  }>();

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number | undefined;

    async function refresh() {
      try {
        if (!document.hidden) {
          const { summary } = await fetchTaskAttention(taskId, signal);
          if (!signal.aborted)
            setResult({ taskId, status: badgeStatus(summary) });
        }
      } catch {
        if (!signal.aborted) setResult({ taskId, status: null });
      } finally {
        if (!signal.aborted)
          timer = window.setTimeout(refresh, REFRESH_INTERVAL_MS);
      }
    }

    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [taskId]);

  return result?.taskId === taskId ? result.status : null;
}

export function TaskAttentionBadge({ taskId }: { taskId: string }) {
  const status = useTaskAttentionStatus(taskId);
  const [locale] = useLocale();
  const labels = localizedLabels[locale] ?? englishLabels;

  return (
    <div role="status" aria-label={labels.announcement}>
      {status && (
        <Badge className="mb-2" dot variant={statusVariants[status]}>
          {labels[status]}
        </Badge>
      )}
    </div>
  );
}
