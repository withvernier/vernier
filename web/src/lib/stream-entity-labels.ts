import { t } from "@/lib/i18n";
import { taskKeyRegex } from "./task-prefix";

export function dedupeUnblocks(
  entries: string[],
  taskPrefix?: string,
): string[] {
  const pattern = taskKeyRegex(taskPrefix);
  const byKey = new Map<string, string>();
  for (const raw of entries) {
    const entry = raw.trim();
    if (!entry) continue;
    const key = entry.match(pattern)?.[0]?.toUpperCase() ?? entry;
    const prev = byKey.get(key);
    if (!prev || entry.length > prev.length) {
      byKey.set(key, entry);
    }
  }
  return Array.from(byKey.values());
}

export function humanStateLabel(
  raw?: string | null,
  fallback?: string,
): string {
  const fb = fallback ?? t("state.inProgress");
  const s = (raw || "").trim().toLowerCase();
  if (!s) return fb;
  switch (s) {
    case "evidence_complete":
    case "done":
    case "completed":
    case "merged":
      return t("state.done");
    case "needs_plan":
      return t("state.needsPlan");
    case "plan_pending":
    case "plan_review":
    case "awaiting_plan":
      return t("state.planReview");
    case "in_progress":
    case "running":
    case "active":
    case "working":
    case "results_due":
    case "result_due":
    case "awaiting_results":
    case "awaiting_result":
    case "ready":
      return t("state.inProgress");
    case "plan_approved":
      return t("state.planApproved");
    case "awaiting_merge":
    case "merge_ready":
    case "merge_pending":
    case "merge_due":
    case "ready_to_merge":
      return t("state.awaitingMerge");
    case "checks_due":
    case "awaiting_checks":
      return t("state.awaitingChecks");
    case "review":
    case "review_pending":
    case "result_pending":
    case "pending":
      return t("state.waitingDecision");
    case "approved":
    case "accepted":
      return t("state.accepted");
    case "returned":
    case "changes_requested":
      return t("state.changesRequested");
    case "cancelled":
    case "canceled":
      return t("state.cancelled");
    case "dismissed":
      return t("state.dismissed");
    case "superseded":
      return t("state.superseded");
    case "closed":
      return t("state.closed");
    case "open":
    case "new":
    case "draft":
    case "queued":
      return t("state.open");
    case "blocked":
      return t("state.blocked");
    case "failed":
    case "error":
      return t("state.error");
    default:
      if (s.includes("result")) return t("state.inProgress");
      if (s.includes("review")) return t("state.inReview");
      if (s.includes("merge")) return t("state.awaitingMerge");
      if (s.includes("plan")) return t("state.needsPlan");
      return raw || fb;
  }
}

export function inferSystemArea(
  paths: string[],
  change?: string | null,
): string | undefined {
  if (change) {
    const clean = change.replace(/^openspec\/changes\//, "").split("/")[0];
    if (clean) return clean;
  }
  for (const p of paths) {
    const m = p.match(/(?:internal|openspec\/specs)\/([^/]+)/);
    if (m?.[1]) return m[1];
    if (p.startsWith("web/src/features/coordinator/")) return "ui-hq";
    if (p.startsWith("web/src/api/") || p.startsWith("web/src/data/")) return "ui-api";
    if (
      p.startsWith("web/src/components/") ||
      p.startsWith("web/src/styles/") ||
      p.startsWith("web/src/types/") ||
      p.startsWith("web/src/lib/i18n/")
    ) {
      return "ui-kit";
    }
    if (p.startsWith("web/")) return "ui-desk";
  }
  return undefined;
}

export function isKnowledgeMaintenanceTitle(title: string): boolean {
  return /обновить знания проекта/i.test(title);
}
