import { toast } from "sonner";
import {
  type BoundActionabilityCommand,
  getActionabilityCommand,
  isActionabilityMergeBlocked,
  isOperatorActionability,
  type TaskActionability,
} from "@/api/desk/actionability";
import {
  type NextStepView,
  resolveNextStepView,
  shouldDisplayPartKey,
  stripGateCodesFromLabel,
} from "@/api/desk/card-status";
import type { DeskInboxItem } from "@/api/use-desk-data";
import { canApprove } from "@/features/task-timeline/decision";
import { needsQuarantine } from "@/features/task-timeline/timeline";
import { t } from "@/lib/i18n";
import { isPlanReviewEntity, type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskPaneActionProps, DeskPaneProps } from "./pane-props";
import type { SlidingDeskState } from "./use-sliding-desk";

export type TaskFooterProps = {
  props: SlidingDeskProps;
  state: SlidingDeskState;
  pane: DeskPaneProps;
  actions: DeskPaneActionProps;
  actionability?: TaskActionability;
  actionabilityRev?: number;
};

export interface FooterActionabilityState {
  view: NextStepView;
  command: BoundActionabilityCommand | null;
  blockedByActionability: boolean;
}

export type TaskActionProps = TaskFooterProps & { sheetEntity: StreamEntity };

export const PRIMARY_CTA_CLASS =
  "border-primary bg-primary text-primary-foreground shadow-[0_1px_0_oklch(0_0_0/8%)] hover:border-primary-hover hover:bg-primary-hover dark:border-primary dark:bg-primary dark:text-primary-foreground dark:hover:border-primary-hover dark:hover:bg-primary-hover";

export const PRIMARY_KBD_CLASS =
  "ml-0.5 border-primary-foreground/25 bg-primary-foreground/15 text-primary-foreground dark:border-primary-foreground/25 dark:bg-primary-foreground/15 dark:text-primary-foreground";

export function primaryBtnProps(disabled?: boolean) {
  return {
    variant: (disabled ? "outline" : "primary") as "outline" | "primary",
    className: disabled ? undefined : PRIMARY_CTA_CLASS,
  };
}

export function mergeSplitBtnProps(disabled: boolean, isMerging: boolean) {
  if (isMerging) {
    return {
      variant: "primary" as const,
      className: `${PRIMARY_CTA_CLASS} disabled:opacity-70`,
    };
  }
  return primaryBtnProps(disabled);
}

export function notifyOobDriftOutcome(
  reflexionOk: boolean | null | undefined,
  notifier: Pick<typeof toast, "success" | "warning"> = toast,
): "verified" | "drift" | "unverified" {
  if (reflexionOk === false) {
    notifier.warning(t("footer.oobDriftFound"));
    return "drift";
  }
  if (reflexionOk === true) {
    notifier.success(t("footer.oobDriftVerified"));
    return "verified";
  }
  notifier.warning(t("footer.oobDriftUnverified"));
  return "unverified";
}

export function canUseStandardDecisionFooter(
  entity: StreamEntity | undefined,
  actionability?: TaskActionability,
): boolean {
  if (!entity?.isPending || !entity.inboxItem || entity.closedStatus)
    return false;
  if (actionability && !isOperatorActionability(actionability)) return false;
  if (entity.kind === "group") return false;
  const isPendingMerge = entity.inboxItem.kind === "merge" && entity.isPending;
  if (entity.oobCommit && !isPendingMerge) return false;
  const isExternal =
    entity.origin === "external_human" || entity.origin === "external_ai";
  return !isExternal || isPendingMerge;
}

export function resolveFooterActionabilityState(
  entity: StreamEntity,
  actionability?: TaskActionability,
  rev?: number,
): FooterActionabilityState {
  const view = resolveNextStepView(entity, actionability, rev);
  const command =
    actionability && rev ? getActionabilityCommand(actionability, rev) : null;
  const hasCommandContract = Boolean(
    actionability && rev && actionability.primary_action,
  );
  const blockedByActionability = Boolean(
    isActionabilityMergeBlocked(actionability) ||
      (hasCommandContract && !command),
  );
  return { view, command, blockedByActionability };
}

export function criticalApproveButtonLabel(): string {
  return stripGateCodesFromLabel(t("footer.allowL3"));
}

function scrollToSheetSlot(el: HTMLElement | null, slot: string): boolean {
  if (!el) return false;
  const sel = `[data-slot="${slot}"]`;
  let target =
    el.closest?.("[data-sheet-id]")?.querySelector<HTMLElement>(sel) ?? null;
  for (let p = el.parentElement; !target && p; p = p.parentElement) {
    target = p.querySelector<HTMLElement>(sel);
  }
  if (!target) return false;
  target.scrollIntoView?.({ behavior: "smooth", block: "center" });
  const btn =
    target.querySelector<HTMLButtonElement>("button:not(:disabled)") ??
    target.querySelector<HTMLButtonElement>("button");
  btn?.focus?.({ preventScroll: true });
  return true;
}

export const scrollToQuestionOptions = (el: HTMLElement | null) =>
  scrollToSheetSlot(el, "question-options");

export const scrollToCriticalGate = (el: HTMLElement | null) =>
  scrollToSheetSlot(el, "critical-gate");

export function isEntityMergeInFlight(
  entity: StreamEntity,
  props: Pick<SlidingDeskProps, "isMutating" | "isTaskMerging" | "mergingTaskKeys">,
): boolean {
  const isMerge = entity.level === "L4" || entity.kind === "merge";
  if (!isMerge || entity.liveRef?.merge?.mergeBlocked || !canApprove(entity)) {
    return false;
  }
  if (typeof props.isTaskMerging === "boolean") {
    return props.isTaskMerging;
  }
  if (props.mergingTaskKeys) {
    if (props.mergingTaskKeys.has(entity.code)) return true;
    const taskId = entity.liveRef?.taskId?.trim();
    if (taskId && props.mergingTaskKeys.has(taskId)) return true;
    const inboxTask = entity.inboxItem?.task?.trim();
    if (inboxTask && props.mergingTaskKeys.has(inboxTask)) return true;
    if (entity.inboxItem?.id && props.mergingTaskKeys.has(entity.inboxItem.id)) return true;
    if (entity.id && props.mergingTaskKeys.has(entity.id)) return true;
    return false;
  }
  return Boolean(props.isMutating);
}

export function resolveEntityMergeTargets(entity: StreamEntity): DeskInboxItem[] {
  if (
    (entity.kind === "merge" || entity.level === "L4") &&
    entity.pendingMergeItems &&
    entity.pendingMergeItems.length >= 2
  ) {
    return entity.pendingMergeItems;
  }
  return entity.inboxItem ? [entity.inboxItem] : [];
}

export function approveButtonLabel(
  entity: StreamEntity,
  proposal: boolean,
  blockedMerge: boolean,
  isMerging: boolean,
  actionability?: TaskActionability,
  rev?: number,
): string {
  const effectiveBlockedMerge =
    blockedMerge || isActionabilityMergeBlocked(actionability);
  if (entity.kind === "merge" || entity.level === "L4") {
    if (effectiveBlockedMerge) return t("footer.mergeBlocked");
    if (isMerging) return t("footer.merging");
    const mergeCount = entity.pendingMergeItems?.length ?? 0;
    return mergeCount > 1
      ? `${t("footer.merge")} (${mergeCount})`
      : t("footer.merge");
  }
  if (proposal) return t("footer.acceptProposal");
  if (actionability) {
    const view = resolveNextStepView(entity, actionability, rev);
    if (view.primaryCta?.label) return view.primaryCta.label;
  }
  if (entity.level !== "L2") return t("sheet.approve");
  if (isPlanReviewEntity(entity)) return t("sheet.approvePlan");
  const part = entity.liveRef?.partKey || entity.part;
  if (part && shouldDisplayPartKey(entity, part, actionability)) {
    return t("footer.acceptPart", { part });
  }
  return t("coordinator.cardAccept");
}

export function disabledApproveTitle(
  entity: StreamEntity,
  actionability?: TaskActionability,
  rev?: number,
): string | undefined {
  if (isActionabilityMergeBlocked(actionability)) {
    return (
      actionability?.explanation?.trim() ||
      entity.liveRef?.merge?.mergeBlocked ||
      t("footer.mergeUnavailable")
    );
  }
  if (
    actionability &&
    rev &&
    actionability.primary_action &&
    !getActionabilityCommand(actionability, rev)
  ) {
    return actionability.explanation?.trim() || t("footer.approveUnavailable");
  }
  if (canApprove(entity)) return undefined;
  const merge = entity.liveRef?.merge;
  if (
    entity.kind === "merge" &&
    (merge?.canMerge === false || merge?.mergeBlocked)
  ) {
    return merge?.mergeBlocked || t("footer.mergeUnavailable");
  }
  if (needsQuarantine(entity)) return t("footer.quarantineRequired");
  if (entity.liveRef?.critical) return t("footer.criticalDecisionAbove");
  return merge?.mergeBlocked || t("footer.approveUnavailable");
}
