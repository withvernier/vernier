import type { TaskActionability } from "@/api/desk/actionability";
import type { Integration } from "@/api/generated/model";
import { t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

export type CardStatusTone = "success" | "warning" | "danger" | "info" | "neutral";
export type PartStatusTone = CardStatusTone | "l2";

export interface CardStatusSpec {
  code: string;
  label: string;
  variant: CardStatusTone;
  isBlocked: boolean;
  ping?: boolean;
}

export interface PartStatusStyle {
  tone: PartStatusTone;
  iconClass: string;
  dotClass: string;
  badgeClass: string;
  isAccepted: boolean;
  isRunning: boolean;
  isAttention: boolean;
}

/**
 * Single source of truth for merge-blocked detection (ADR-0025: no false-green A4 states).
 * Any of `mergeBlocked`, `canMerge === false`, or non-empty `conflicts` blocks merge.
 */
export function isMergeBlocked(
  merge?: Pick<Integration, "canMerge" | "mergeBlocked" | "conflicts"> | null,
): boolean {
  if (!merge) return false;
  return (
    merge.canMerge === false ||
    Boolean(merge.mergeBlocked?.trim()) ||
    Boolean(merge.conflicts?.length)
  );
}

/** Human-readable reason for a blocked merge, falling back cleanly when only `canMerge: false` or `conflicts` is set. */
export function mergeBlockedReason(
  merge?: Pick<Integration, "canMerge" | "mergeBlocked" | "conflicts"> | null,
): string | null {
  if (!isMergeBlocked(merge)) return null;
  const explicit = merge?.mergeBlocked?.trim();
  if (explicit) return explicit;
  const conflicts = (merge?.conflicts ?? []).filter((p): p is string => Boolean(p?.trim()));
  if (conflicts.length > 0) {
    return conflicts.length > 2
      ? `${conflicts.slice(0, 2).join(", ")} (+${conflicts.length - 2})`
      : conflicts.join(", ");
  }
  return t("timeline.stepMergeBlocked");
}

/** Normalize legacy L1..L4 gate strings to canonical A1..A4 scale per ADR-0025. */
export function formatGateCode(raw?: string | null): string {
  const s = (raw ?? "").trim().toUpperCase();
  if (s === "L1" || s === "A1") return "A1";
  if (s === "L2" || s === "A2") return "A2";
  if (s === "L3" || s === "A3") return "A3";
  if (s === "L4" || s === "A4") return "A4";
  return s;
}

/**
 * Resolves honest visual status for a part row (`part_progress.state` + active run).
 * Distinct tones ensure `stale`, `resubmit`, `returned`, `blocked`, and `review` never collapse to silent neutral.
 */
export function resolvePartStatusStyle(
  rawState: string | null | undefined,
  isRunning: boolean,
  pendingIconClassName: string,
): PartStatusStyle {
  const state = (rawState ?? "").trim().toLowerCase();
  const isAccepted =
    state === "accepted" || state === "approve" || state === "approved";

  if (isAccepted) {
    return {
      tone: "success",
      iconClass: "border-success-border bg-success-bg text-success-fg",
      dotClass: "bg-success-fg",
      badgeClass: "border-success-border/70 bg-success-bg/50 text-success-fg",
      isAccepted: true,
      isRunning: false,
      isAttention: false,
    };
  }
  if (isRunning) {
    return {
      tone: "info",
      iconClass: "border-info-border bg-info-bg text-info-fg",
      dotClass: "bg-info-fg animate-pulse",
      badgeClass: "border-info-border/75 bg-info-bg/50 text-info-fg",
      isAccepted: false,
      isRunning: true,
      isAttention: false,
    };
  }
  if (state === "blocked" || state === "unauthorized") {
    return {
      tone: "danger",
      iconClass: "border-danger-border bg-danger-bg text-danger-fg",
      dotClass: "bg-danger-fg",
      badgeClass: "border-danger-border/75 bg-danger-bg/50 text-danger-fg",
      isAccepted: false,
      isRunning: false,
      isAttention: true,
    };
  }
  if (state === "review" || state === "review_pending" || state === "pending") {
    return {
      tone: "l2",
      iconClass: "border-l2-border bg-l2-bg text-l2-fg",
      dotClass: "bg-l2-bar",
      badgeClass: "border-l2-border/75 bg-l2-bg/55 text-l2-fg",
      isAccepted: false,
      isRunning: false,
      isAttention: true,
    };
  }
  if (
    state === "returned" ||
    state === "changes_requested" ||
    state === "stale" ||
    state === "stale_input" ||
    state === "resubmit" ||
    state === "renew"
  ) {
    return {
      tone: "warning",
      iconClass: "border-warning-border bg-warning-bg text-warning-fg",
      dotClass: "bg-warning-fg",
      badgeClass: "border-warning-border/75 bg-warning-bg/50 text-warning-fg",
      isAccepted: false,
      isRunning: false,
      isAttention: true,
    };
  }
  return {
    tone: "neutral",
    iconClass: `border-border bg-surface-subtle ${pendingIconClassName}`,
    dotClass: "bg-current opacity-65",
    badgeClass: "border-border-subtle bg-surface-subtle/75 text-muted-foreground",
    isAccepted: false,
    isRunning: false,
    isAttention: false,
  };
}

function resolveClosedCardStatus(closedStatus: string): CardStatusSpec {
  const s = closedStatus.trim().toLowerCase();
  if (s === "superseded") {
    return {
      code: "superseded",
      label: t("state.superseded"),
      variant: "neutral",
      isBlocked: false,
    };
  }
  if (s === "cancelled" || s === "canceled") {
    return {
      code: "cancelled",
      label: t("state.cancelled"),
      variant: "neutral",
      isBlocked: false,
    };
  }
  if (s === "done" || s === "completed" || s === "merged") {
    return {
      code: s,
      label: t("state.done"),
      variant: "success",
      isBlocked: false,
    };
  }
  return {
    code: "closed",
    label: t("state.closed"),
    variant: "neutral",
    isBlocked: false,
  };
}

function resolveActionabilityOverride(
  actionability?: TaskActionability,
): CardStatusSpec | null {
  if (!actionability) return null;
  const reason = (
    typeof actionability.reason === "string"
      ? actionability.reason
      : actionability.reason.code
  )
    .trim()
    .toLowerCase();
  if (reason === "critical_renewal_due") {
    return {
      code: "critical_renew",
      label: t("state.criticalRenew"),
      variant: "warning",
      isBlocked: true,
    };
  }
  if (reason === "critical_unavailable") {
    return {
      code: "critical_unauthorized",
      label: t("state.criticalUnauthorized"),
      variant: "danger",
      isBlocked: true,
    };
  }
  if (reason === "critical_returned") {
    return {
      code: "critical_returned",
      label: t("state.criticalReturned"),
      variant: "warning",
      isBlocked: true,
    };
  }
  return null;
}

function resolvePendingCardStatus(
  entity: StreamEntity,
  mergeBlocked: boolean,
): CardStatusSpec {
  if (entity.level === "L4") {
    return mergeBlocked
      ? {
          code: "merge_blocked",
          label: t("timeline.stepMergeBlocked"),
          variant: "danger",
          isBlocked: true,
        }
      : {
          code: "merge_ready",
          label: t("state.toMerge"),
          variant: "success",
          isBlocked: false,
        };
  }
  if (entity.level === "L3") {
    return {
      code: "critical_pending",
      label: t("state.criticalL3"),
      variant: "danger",
      isBlocked: false,
    };
  }
  if (entity.level === "L1") {
    return {
      code: "awaiting_answer",
      label: t("state.awaitingAnswer"),
      variant: "info",
      isBlocked: false,
    };
  }
  return {
    code: "waiting_decision",
    label: t("state.waitingDecision"),
    variant: "warning",
    isBlocked: false,
  };
}

function resolveKnownStateStatus(state: string): CardStatusSpec | null {
  if (
    state === "evidence_complete" ||
    state === "done" ||
    state === "completed" ||
    state === "merged"
  ) {
    return { code: state, label: t("state.done"), variant: "success", isBlocked: false };
  }
  if (state === "plan_return" || state === "plan_returned") {
    return { code: "plan_return", label: t("state.planReturned"), variant: "warning", isBlocked: true };
  }
  if (state === "needs_plan") {
    return { code: "needs_plan", label: t("state.needsPlan"), variant: "warning", isBlocked: false };
  }
  if (state === "checks_due" || state === "awaiting_checks") {
    return { code: "checks_due", label: t("state.awaitingChecks"), variant: "warning", isBlocked: true };
  }
  if (
    state === "merge_due" ||
    state === "awaiting_merge" ||
    state === "merge_ready" ||
    state === "merge_pending" ||
    state === "ready_to_merge"
  ) {
    return { code: "merge_due", label: t("state.awaitingMerge"), variant: "success", isBlocked: false };
  }
  if (state === "returned" || state === "changes_requested") {
    return { code: "returned", label: t("state.changesRequested"), variant: "warning", isBlocked: true };
  }
  if (state === "critical_renew" || state === "renew") {
    return { code: "critical_renew", label: t("state.criticalRenew"), variant: "warning", isBlocked: true };
  }
  if (state === "critical_unauthorized" || state === "unauthorized") {
    return { code: "critical_unauthorized", label: t("state.criticalUnauthorized"), variant: "danger", isBlocked: true };
  }
  if (state === "critical_returned") {
    return { code: "critical_returned", label: t("state.criticalReturned"), variant: "warning", isBlocked: true };
  }
  if (state === "blocked" || state === "failed" || state === "error") {
    return {
      code: state,
      label: state === "blocked" ? t("state.blocked") : t("state.error"),
      variant: "danger",
      isBlocked: true,
    };
  }
  if (state === "cancelled" || state === "canceled") {
    return { code: "cancelled", label: t("state.cancelled"), variant: "neutral", isBlocked: false };
  }
  if (state === "superseded") {
    return { code: "superseded", label: t("state.superseded"), variant: "neutral", isBlocked: false };
  }
  if (state === "closed" || state === "dismissed") {
    return {
      code: state,
      label: state === "dismissed" ? t("state.dismissed") : t("state.closed"),
      variant: "neutral",
      isBlocked: false,
    };
  }
  return null;
}

/**
 * Unified, honest status resolver for every task/inbox card across Stream, SheetHeader, and Timeline.
 * Eliminates silent `info` fallbacks on `plan_return`, `checks_due`, `blocked`, `failed`, and blocked merges.
 */
export function resolveCardStatus(
  entity: StreamEntity,
  humanFallback: (raw?: string | null, fallback?: string) => string,
  actionability?: TaskActionability,
): CardStatusSpec {
  if (entity.closedStatus) return resolveClosedCardStatus(entity.closedStatus);
  if (entity.kind === "group") {
    return { code: "group", label: t("state.group"), variant: "neutral", isBlocked: false };
  }

  const mergeBlocked = isMergeBlocked(entity.liveRef?.merge);
  if (entity.isPending) return resolvePendingCardStatus(entity, mergeBlocked);
  if (entity.kind === "merge" && mergeBlocked) {
    return {
      code: "merge_blocked",
      label: t("timeline.stepMergeBlocked"),
      variant: "danger",
      isBlocked: true,
    };
  }

  const actionOverride = resolveActionabilityOverride(actionability);
  if (actionOverride) return actionOverride;

  const state = entity.state.trim().toLowerCase();
  const known = resolveKnownStateStatus(state);
  if (known) return known;
  if (state.includes("review")) {
    return { code: state, label: t("state.inReview"), variant: "info", isBlocked: false };
  }
  if (state === "results_due" && entity.runs.length === 0) {
    return { code: "results_due_idle", label: t("stream.statusIdle"), variant: "neutral", isBlocked: false };
  }
  return {
    code: state || "in_progress",
    label: humanFallback(entity.state, t("state.inProgress")),
    variant: "info",
    isBlocked: false,
    ping: entity.runs.length > 0,
  };
}
