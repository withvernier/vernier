import type { Integration } from "@/api/generated/model";
import type { StreamEntity } from "@/lib/stream-items";
import { needsQuarantine } from "./timeline";

type ApprovalTargetItem = NonNullable<StreamEntity["inboxItem"]>;

// Match the integration pins checked by Desk without binding decisions to unrelated revisions.
export function integrationKey(m: Integration): string {
  return JSON.stringify([
    m.repo,
    m.target,
    m.targetHead ?? "",
    m.source ?? "",
    m.sha,
    m.syncHead ?? "",
    Boolean(m.updateCheckout),
    m.commits ?? [],
    m.tasks ?? [],
  ]);
}

function approvalTargetKey(
  item: ApprovalTargetItem,
  mergeOverride?: Integration,
): string {
  const merge = mergeOverride ?? item.liveRef?.merge;
  if (merge) {
    return JSON.stringify([item.kind, item.id, integrationKey(merge)]);
  }
  const ref = item.liveRef;
  const version =
    (ref?.requestId && `review-${ref.requestId}`) ||
    (ref?.letterId && `mail-${ref.letterId}`) ||
    item.commitSha ||
    "";
  return JSON.stringify([item.kind, item.id, version]);
}

export function approvalTargetsKey(
  targets: readonly ApprovalTargetItem[],
): string {
  return JSON.stringify(targets.map((item) => approvalTargetKey(item)));
}

function resolveDecisionMergeTargets(
  entity: StreamEntity,
): ApprovalTargetItem[] {
  if (
    (entity.kind === "merge" || entity.level === "L4") &&
    entity.pendingMergeItems &&
    entity.pendingMergeItems.length >= 2
  ) {
    return entity.pendingMergeItems;
  }
  return entity.inboxItem ? [entity.inboxItem] : [];
}

export function decisionKey(entity: StreamEntity) {
  const ref = entity.liveRef;
  const isMergeBatch =
    (entity.kind === "merge" || entity.level === "L4") &&
    Boolean(entity.pendingMergeItems && entity.pendingMergeItems.length >= 2);
  if (isMergeBatch || ref?.merge) {
    const targets = resolveDecisionMergeTargets(entity);
    if (targets.length > 0) {
      const keys = targets.map((item, idx) =>
        approvalTargetKey(
          item,
          idx === 0 && item === entity.inboxItem ? ref?.merge : undefined,
        ),
      );
      return `${entity.code}@merge-${JSON.stringify(keys)}`;
    }
    return `${entity.code}@merge-${JSON.stringify([
      JSON.stringify([
        entity.kind,
        "",
        ref?.merge ? integrationKey(ref.merge) : "",
      ]),
    ])}`;
  }
  const version =
    (ref?.requestId && `review-${ref.requestId}`) ||
    (ref?.letterId && `mail-${ref.letterId}`) ||
    entity.sha ||
    entity.inboxItem?.id;
  return version ? `${entity.code}@${version}` : entity.code;
}

export function canApprove(entity: StreamEntity) {
  const ref = entity.liveRef;
  const batchMergeBlocked =
    (entity.kind === "merge" || entity.level === "L4") &&
    Boolean(
      entity.pendingMergeItems &&
        entity.pendingMergeItems.length >= 2 &&
        entity.pendingMergeItems.some(
          (item) =>
            Boolean(item.liveRef?.merge?.mergeBlocked) ||
            item.liveRef?.merge?.canMerge === false,
        ),
    );
  return (
    entity.isPending &&
    !entity.closedStatus &&
    !needsQuarantine(entity) &&
    !ref?.options?.length &&
    !ref?.critical &&
    !ref?.merge?.mergeBlocked &&
    ref?.merge?.canMerge !== false &&
    !batchMergeBlocked
  );
}
