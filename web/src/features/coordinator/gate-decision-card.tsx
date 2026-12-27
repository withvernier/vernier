import { Ban, CheckCircle2, RotateCcw, Undo2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { type MessageKey, t, useT } from "@/lib/i18n";
import type {
  AutonomyAuditEntry,
  CoordinatorAutonomyOverrideRequest,
  CoordinatorAutonomyStatus,
} from "./autonomy-api";
import type { CoordinatorActionCardView } from "./types";

export type DelegableGateCode = "A1" | "A2" | "A3" | "A4";

export interface GateDecisionPayloadView {
  gate: DelegableGateCode;
  action: string;
  letterId?: number;
  requestId?: number;
  taskKey?: string;
  partKey?: string;
  answer?: string;
  followedRecommendation?: boolean;
  sha?: string;
  reason?: string;
}

const GATE_PILL_CLASS: Record<DelegableGateCode, string> = {
  A1: "border-l1-border bg-l1-bg text-l1-fg",
  A2: "border-l2-border bg-l2-bg text-l2-fg",
  A3: "border-l3-border bg-l3-bg text-l3-fg",
  A4: "border-l4-border bg-l4-bg text-l4-fg",
};

const ACTION_KEYS: Record<string, MessageKey> = {
  answer_question: "coordinator.gateAction.answer_question",
  accept_proposal: "coordinator.gateAction.accept_proposal",
  approve_plan: "coordinator.gateAction.approve_plan",
  approve_submit: "coordinator.gateAction.approve_submit",
  merge_result: "coordinator.gateAction.merge_result",
};

function normalizeDelegableGate(raw: unknown): DelegableGateCode | null {
  const s = typeof raw === "string" ? raw.trim().toUpperCase() : "";
  if (s === "A1" || s === "L1") return "A1";
  if (s === "A2" || s === "L2") return "A2";
  if (s === "A3" || s === "L3") return "A3";
  if (s === "A4" || s === "L4") return "A4";
  return null;
}

export function parseGateDecisionPayload(raw: unknown): GateDecisionPayloadView | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  const gate = normalizeDelegableGate(r.gate);
  const action = typeof r.action === "string" ? r.action.trim().toLowerCase() : "";
  if (!gate && !action) return null;
  const inferredGate: DelegableGateCode =
    gate ??
    (action === "answer_question" || action === "accept_proposal"
      ? "A1"
      : action === "merge_result"
        ? "A4"
        : "A2");
  return {
    gate: inferredGate,
    action,
    letterId: typeof r.letter_id === "number" && r.letter_id > 0 ? r.letter_id : undefined,
    requestId: typeof r.request_id === "number" && r.request_id > 0 ? r.request_id : undefined,
    taskKey: typeof r.task_key === "string" ? r.task_key.trim() || undefined : undefined,
    partKey: typeof r.part_key === "string" ? r.part_key.trim() || undefined : undefined,
    answer: typeof r.answer === "string" ? r.answer.trim() || undefined : undefined,
    followedRecommendation:
      typeof r.followed_recommendation === "boolean" ? r.followed_recommendation : undefined,
    sha: typeof r.sha === "string" ? r.sha.trim() || undefined : undefined,
    reason: typeof r.reason === "string" ? r.reason.trim() || undefined : undefined,
  };
}

export function isGateDecisionCard(card: CoordinatorActionCardView): boolean {
  return (card.kind || "").trim().toLowerCase() === "gate_decision";
}

export function formatGateActionLabel(action: string): string {
  const key = ACTION_KEYS[action];
  return key ? t(key) : action;
}

export function findMatchingAutonomyEntries(
  card: CoordinatorActionCardView,
  autonomy?: CoordinatorAutonomyStatus | null,
): { pendingMerge?: AutonomyAuditEntry; undoableMerge?: AutonomyAuditEntry } {
  if (!autonomy) return {};
  const payload = parseGateDecisionPayload(card.proposed_action);
  const matches = (entry: AutonomyAuditEntry) =>
    (entry.card_id !== undefined && entry.card_id === card.id) ||
    (payload?.requestId !== undefined && entry.request_id === payload.requestId);
  const pendingMerge = (autonomy.pending_merges ?? []).find(matches);
  const undoableMerge = (autonomy.recent_merges ?? []).find(
    (e) =>
      matches(e) &&
      e.status !== "reverted" &&
      e.status !== "vetoed" &&
      !e.reverted_sha,
  );
  return { pendingMerge, undoableMerge };
}

export function GateDecisionHeaderBadges({
  card,
}: {
  card: CoordinatorActionCardView;
}) {
  useT();
  if (!isGateDecisionCard(card)) return null;
  const payload = parseGateDecisionPayload(card.proposed_action);
  if (!payload) return null;
  const actionLabel = payload.action ? formatGateActionLabel(payload.action) : "";
  return (
    <>
      <span
        data-gate-decision-gate={payload.gate}
        className={cn(
          "inline-flex h-4 items-center rounded border px-1.5 font-mono text-[10px] font-semibold leading-none",
          GATE_PILL_CLASS[payload.gate],
        )}
      >
        {payload.gate}
      </span>
      {actionLabel && (
        <span
          data-gate-decision-action={payload.action}
          className="font-mono text-[10.5px] text-foreground-secondary"
        >
          {actionLabel}
        </span>
      )}
    </>
  );
}

export function GateDecisionDetails({
  card,
}: {
  card: CoordinatorActionCardView;
}) {
  const tr = useT();
  if (!isGateDecisionCard(card)) return null;
  const payload = parseGateDecisionPayload(card.proposed_action);
  if (!payload) return null;
  const isPending = (card.status || "").trim().toLowerCase() === "pending";
  const hasAnswer = Boolean(payload.answer);
  const hasRec = !isPending && payload.followedRecommendation !== undefined;
  const hasReason = Boolean(payload.reason && payload.reason !== card.summary);
  if (!hasAnswer && !hasRec && !hasReason) return null;

  return (
    <div
      data-gate-decision-details={card.id}
      className="flex flex-wrap items-center gap-2 rounded-xl border border-border-subtle/80 bg-surface-subtle/40 px-3 py-1.5 text-[11.5px] text-foreground-secondary"
    >
      {payload.answer && (
        <span data-gate-decision-answer={card.id} className="font-medium text-foreground">
          {tr("coordinator.gateChosenAnswer", { answer: payload.answer })}
        </span>
      )}
      {hasRec && (
        <Badge
          variant={payload.followedRecommendation ? "success" : "warning"}
          data-gate-decision-followed={String(payload.followedRecommendation)}
          className="h-4 px-1.5 py-0 text-[10px]"
        >
          {payload.followedRecommendation && <CheckCircle2 className="size-2.5" />}
          {payload.followedRecommendation
            ? tr("coordinator.gateFollowedRec")
            : tr("coordinator.gateOverrodeRec")}
        </Badge>
      )}
      {hasReason && payload.reason && (
        <span className="text-[11px] text-muted-foreground">{payload.reason}</span>
      )}
    </div>
  );
}

export interface GateDecisionActionBarProps {
  card: CoordinatorActionCardView;
  enabled: boolean;
  busyAction: string | null;
  autonomy?: CoordinatorAutonomyStatus | null;
  onOverride?: (req: CoordinatorAutonomyOverrideRequest) => Promise<unknown> | void;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
}

export function GateDecisionActionBar({
  card,
  enabled,
  busyAction,
  autonomy,
  onOverride,
  onVetoMerge,
  onUndoMerge,
}: GateDecisionActionBarProps) {
  if (!isGateDecisionCard(card)) return null;
  const status = (card.status || "").toLowerCase();
  if (status === "pending" || status === "overridden" || status === "rejected" || status === "expired") {
    return null;
  }

  const payload = parseGateDecisionPayload(card.proposed_action);
  const { pendingMerge, undoableMerge } = findMatchingAutonomyEntries(card, autonomy);
  const disabled = !enabled || Boolean(busyAction);
  const isOverriding = busyAction === `override:card:${card.id}`;

  const showVeto = status === "veto_pending" && Boolean(pendingMerge && onVetoMerge);
  const showUndo =
    payload?.gate === "A4" &&
    status === "auto_executed" &&
    Boolean(undoableMerge && onUndoMerge);
  const showOverride =
    (status === "auto_executed" || (status === "veto_pending" && !showVeto)) &&
    Boolean(onOverride);

  if (!showVeto && !showUndo && !showOverride) return null;

  return (
    <div
      data-gate-decision-actions={card.id}
      className="flex flex-wrap items-center gap-2 border-t border-border-subtle/70 pt-2"
    >
      {showVeto && pendingMerge && onVetoMerge && (
        <Button
          type="button"
          variant="destructive-outline"
          size="xs"
          disabled={disabled}
          data-gate-decision-veto={card.id}
          onClick={() => void onVetoMerge(pendingMerge.id)}
        >
          <Ban className="size-3" />
          {busyAction === `veto:${pendingMerge.id}`
            ? t("coordinator.cancelling")
            : t("coordinator.gateVetoBtn")}
        </Button>
      )}
      {showUndo && undoableMerge && onUndoMerge && (
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={disabled}
          data-gate-decision-undo={card.id}
          onClick={() => void onUndoMerge(undoableMerge.id)}
        >
          <RotateCcw className="size-3" />
          {busyAction === `undo:${undoableMerge.id}`
            ? t("coordinator.rollingBack")
            : t("coordinator.gateUndoBtn")}
        </Button>
      )}
      {showOverride && onOverride && (
        <Button
          type="button"
          variant="destructive-outline"
          size="xs"
          disabled={disabled}
          data-gate-decision-override={card.id}
          onClick={() => void onOverride({ card_id: card.id })}
        >
          <Undo2 className="size-3" />
          {isOverriding ? t("coordinator.gateOverriding") : t("coordinator.gateOverrideBtn")}
        </Button>
      )}
    </div>
  );
}
